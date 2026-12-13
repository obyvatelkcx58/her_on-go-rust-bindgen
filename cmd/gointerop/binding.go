package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/obyvatelkcx58/her_on-go-rust-bindgen/bindgen"
)

// generate writes the core crate of the workspace, the bindings of libs (default: all of them)
// and the umbrella crate.
func generate(dir string, libs []string) error {
	w, err := openWorkspace(dir)
	if err != nil {
		return err
	}
	all, err := w.bindings()
	if err != nil {
		return err
	}
	bindings, err := w.readBindings(all)
	if err != nil {
		return err
	}
	if err := w.generateCore(); err != nil {
		return err
	}
	if len(libs) == 0 {
		libs = all
	}
	if len(libs) == 0 {
		fmt.Printf("No bindings yet (%s/*/bindgen.env): gointerop new adds one.\n", w.cratesDir)
	}
	for _, lib := range libs {
		var b *binding
		for _, candidate := range bindings {
			if candidate.lib == lib {
				b = candidate
			}
		}
		if b == nil {
			return fmt.Errorf("%s: no binding (%s/%s/bindgen.env): gointerop new adds it", lib, w.cratesDir, lib)
		}
		if err := w.generateBinding(b); err != nil {
			return fmt.Errorf("%s: %w", lib, err)
		}
	}
	w.checkSharedModules(bindings)
	return w.generateUmbrella(bindings)
}

// checkSharedModules warns when the Go sides of two bindings build with different versions of a
// Go module: the Go archive of the umbrella crate builds the newest of them (minimal version
// selection), which the shims of the others are not generated against.
func (w *workspace) checkSharedModules(bindings []*binding) {
	libsOf := map[string]map[string][]string{} // module path -> version -> libs
	for _, b := range bindings {
		out, err := goOutput(w.bindingGoDir(b.lib), "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}", "./...")
		if err != nil {
			continue
		}
		seen := map[string]bool{}
		for _, line := range strings.Split(out, "\n") {
			module, version, ok := strings.Cut(line, " ")
			if !ok || seen[line] {
				continue
			}
			seen[line] = true
			if libsOf[module] == nil {
				libsOf[module] = map[string][]string{}
			}
			libsOf[module][version] = append(libsOf[module][version], b.lib)
		}
	}
	modules := make([]string, 0, len(libsOf))
	for module := range libsOf {
		modules = append(modules, module)
	}
	sort.Strings(modules)
	for _, module := range modules {
		if len(libsOf[module]) < 2 {
			continue
		}
		var uses []string
		for version, libs := range libsOf[module] {
			uses = append(uses, fmt.Sprintf("%s %s", strings.Join(libs, ", "), version))
		}
		sort.Strings(uses)
		fmt.Fprintf(os.Stderr, "warning: the bindings build with different versions of %s (%s): the Go archive builds the newest one, which the others are not generated against. Require it in their go/go.mod (go get %s@<version> in %s/<lib>/go) and generate them again.\n",
			module, strings.Join(uses, "; "), module, w.cratesDir)
	}
}

// bindingSettings are the settings of a binding, its bindgen.env.
type bindingSettings struct {
	module  string
	version string
	// The arguments of the generator: a line `-<option> <value>` of bindgen.env is two.
	args []string
}

func readBindingSettings(file string) (*bindingSettings, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	s := &bindingSettings{}
	for n, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "-"):
			option, value, ok := strings.Cut(line, " ")
			s.args = append(s.args, option)
			if ok {
				s.args = append(s.args, strings.TrimSpace(value))
			}
		case strings.HasPrefix(line, "GO_MODULE="):
			s.module = strings.TrimPrefix(line, "GO_MODULE=")
		case strings.HasPrefix(line, "GO_MODULE_VERSION="):
			s.version = strings.TrimPrefix(line, "GO_MODULE_VERSION=")
		default:
			return nil, fmt.Errorf("%s:%d: neither a setting nor a generator argument", file, n+1)
		}
	}
	if s.module == "" || s.version == "" {
		return nil, fmt.Errorf("%s sets no GO_MODULE or GO_MODULE_VERSION", file)
	}
	return s, nil
}

// argumentLines are the generator arguments of `gointerop new` as lines of bindgen.env: an option
// and its value per line.
func argumentLines(args []string) (string, error) {
	var lines []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			return "", fmt.Errorf("generator argument %q: not an option (-<name> [<value>])", arg)
		}
		if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			i++
			arg += " " + args[i]
		}
		if strings.ContainsAny(arg, "\r\n") {
			return "", fmt.Errorf("generator argument %q: a line break", arg)
		}
		lines = append(lines, arg)
	}
	return strings.Join(lines, "\n"), nil
}

// The files of a binding crate gointerop does not generate: its settings, the go.mod and go.sum of
// its Go module, and its hand-written Go code. gointerop new writes bindgen.env and a new go.mod.
var bindingOwnFiles = regexp.MustCompile(`^(bindgen\.env|go/go\.(mod|sum)|go/ext/.*)$`)

// generateBinding writes the crate <cratesDir>/<lib> of a binding from templates/binding, and its
// src/bindings.rs and go/shim with the generator.
func (w *workspace) generateBinding(b *binding) error {
	goDir := w.bindingGoDir(b.lib)
	goModule, err := bindgen.GoModulePath(goDir)
	if err != nil {
		return fmt.Errorf("%s/%s/go/go.mod: %w (gointerop new %s ... creates it)", w.cratesDir, b.lib, err, b.lib)
	}
	coreGoModule, err := w.coreGoModuleName()
	if err != nil {
		return err
	}
	values := w.bindingValues(b)
	values["BINDING_GO_MODULE"] = goModule
	libDir := path.Join(w.cratesDir, b.lib)
	written, _, err := w.writeTemplates("binding", libDir, values, func(rel string) bool { return bindingOwnFiles.MatchString(rel) })
	if err != nil {
		return err
	}

	// The go.mod of the binding pins the version: another requirement of it may still resolve a
	// newer one (minimal version selection).
	resolved, err := goOutput(goDir, "list", "-m", "-f", "{{.Version}}", b.module)
	if err != nil {
		return fmt.Errorf("%s/go/go.mod does not require %s (gointerop new adds it)", libDir, b.module)
	}
	if resolved != b.version {
		return fmt.Errorf("%s/go/go.mod resolves %s %s, %s/bindgen.env pins %s. Another requirement needs %s: bind that version (make generate-%s-bindings %s_VERSION=%s)",
			libDir, b.module, resolved, libDir, b.version, resolved, b.lib, strings.ToUpper(b.lib), resolved)
	}

	args := append([]string{"-lib", b.lib, "-module", b.module, "-go-dir", goDir, "-runtime", coreGoModule}, b.args...)
	if w.header != "" {
		args = append(args, "-header", w.header)
	}
	// The hand-written Go code of the binding, never generated (README.md).
	if goFiles, _ := filepath.Glob(filepath.Join(goDir, "ext", "*.go")); goFiles != nil {
		args = append(args, "-ext", "./ext")
	}
	workDir := w.path("target", "gointerop", b.lib)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}
	args = append(args,
		"-rust-out", filepath.Join(workDir, "bindings.raw.rs"),
		"-go-out", filepath.Join(goDir, "shim"),
		"-report", filepath.Join(workDir, "report.json"))
	fmt.Printf("Generating %s/src/bindings.rs and go/shim from %s %s ...\n", libDir, b.module, b.version)
	if err := bindgen.Main("gointerop bindgen", args); err != nil {
		return err
	}

	formatted, err := w.rustfmt(filepath.Join(workDir, "bindings.raw.rs"), filepath.Join(workDir, "bindings.rs"))
	if err != nil {
		return err
	}
	status := "unchanged"
	bindingsRs := w.path(libDir, "src", "bindings.rs")
	written[bindingsRs] = true
	wrote, err := writeFile(bindingsRs, formatted)
	if err != nil {
		return err
	}
	if wrote {
		status = "updated"
	}
	// Files of an older template: the go/shim of the generator is in sync already.
	if _, err := w.removeStale(libDir, []string{"src", "tests"}, written, nil); err != nil {
		return err
	}
	fmt.Printf("%s: %s/src/bindings.rs %s, %d lines (report: target/gointerop/%s/report.json)\n",
		b.lib, libDir, status, strings.Count(formatted, "\n"), b.lib)
	return nil
}

// bindingValues are the values of templates/binding for a binding.
func (w *workspace) bindingValues(b *binding) map[string]string {
	return map[string]string{
		"LIB":            b.lib,
		"CRATE":          b.crate,
		"CORE_CRATE":     w.coreCrate,
		"UMBRELLA_CRATE": w.umbrellaCrate,
		"CRATES_DIR":     w.cratesDir,
		"MODULE":         b.module,
		"VERSION":        b.version,
	}
}

// rustfmt formats the generated Rust file raw into a copy, out: with the toolchain of the
// workspace (rust-toolchain.toml) and its rustfmt.toml, whose nightly options a stable rustfmt
// skips. cargo fmt leaves bindings.rs alone, lib.rs include!s it.
func (w *workspace) rustfmt(raw, out string) (string, error) {
	data, err := os.ReadFile(raw)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(out, data, 0o644); err != nil {
		return "", err
	}
	args := []string{"--edition", "2024"}
	if _, err := os.Stat(w.path("rustfmt.toml")); err == nil {
		args = append(args, "--config-path", w.path("rustfmt.toml"))
	}
	cmd := exec.Command("rustfmt", append(args, out)...)
	cmd.Dir = w.dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var messages []string
		for _, line := range strings.Split(stderr.String(), "\n") {
			if !strings.Contains(line, "unstable features are only available in nightly channel") {
				messages = append(messages, line)
			}
		}
		return "", fmt.Errorf("rustfmt failed on the generated bindings (%s): %w\n%s", out, err, strings.Join(messages, "\n"))
	}
	formatted, err := os.ReadFile(out)
	return string(formatted), err
}

var (
	libName    = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	modulePath = regexp.MustCompile(`^[a-zA-Z0-9._~/-]+$`)
	semver     = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+`)
	// A binding is a module of the umbrella crate, next to gointerop: no Rust keyword.
	reservedLibs = map[string]bool{"gointerop": true}
)

func init() {
	for _, keyword := range strings.Fields(`as async await break const continue crate do dyn else enum
		extern false fn for gen if impl in let loop match mod move mut pub ref return self static
		struct super trait true try type unsafe use where while yield abstract become box final macro
		override priv typeof unsized virtual`) {
		reservedLibs[keyword] = true
	}
}

// newBinding adds a binding for a Go module to the workspace, or makes it bind another version or
// other packages: writes <cratesDir>/<lib>/bindgen.env, requires the module in go/go.mod of the
// crate (go get; a new go.mod comes from templates/binding) and generates the workspace. The
// go.mod, go.sum and go/ext of a binding stay.
func newBinding(dir string, args []string) error {
	flags := flag.NewFlagSet("gointerop new", flag.ContinueOnError)
	replace := flags.String("replace", "", "the Go module is the local directory `dir` (relative to the workspace): a replace of go/go.mod")
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "usage: gointerop new [-replace <dir>] <lib> <go module> <version> [<generator argument>...]")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	args = flags.Args()
	if len(args) < 3 {
		flags.Usage()
		return errors.New("gointerop new needs <lib> <go module> <version>")
	}
	lib, module, version := args[0], args[1], args[2]
	switch {
	case !libName.MatchString(lib) || reservedLibs[lib]:
		return fmt.Errorf("%q must match %s and be no Rust keyword nor gointerop: it names the folder, the crate, the Cargo feature and the module of the umbrella crate", lib, libName)
	case !modulePath.MatchString(module):
		return fmt.Errorf("%q is not a Go module path", module)
	case !semver.MatchString(version):
		return fmt.Errorf("%q is not a Go module version (vX.Y.Z)", version)
	}
	argLines, err := argumentLines(args[3:])
	if err != nil {
		return err
	}
	w, err := openWorkspace(dir)
	if err != nil {
		return err
	}
	libDir := path.Join(w.cratesDir, lib)
	if entries, _ := os.ReadDir(w.path(libDir)); len(entries) > 0 {
		if _, err := os.Stat(w.path(libDir, "bindgen.env")); err != nil {
			return fmt.Errorf("%s/ exists already and is no binding (no bindgen.env)", libDir)
		}
	}
	crate := w.cratePrefix + lib

	// The core first: go.mod of the binding replaces the runtime with its go/.
	if err := w.generateCore(); err != nil {
		return err
	}
	coreGoModule, err := w.coreGoModuleName()
	if err != nil {
		return err
	}
	goDir := w.bindingGoDir(lib)
	coreGoDir, err := filepath.Rel(goDir, w.coreGoDir())
	if err != nil {
		return err
	}
	values := w.bindingValues(&binding{lib: lib, crate: crate, bindingSettings: &bindingSettings{module: module, version: version}})
	values["BINDGEN_ARGS"] = argLines
	values["CORE_GO_MODULE"] = coreGoModule
	values["CORE_GO_DIR"] = filepath.ToSlash(coreGoDir)
	values["BINDING_GO_MODULE"] = coreGoModule + "/" + lib
	for _, file := range []string{"bindgen.env", "go/go.mod"} {
		target := w.path(libDir, filepath.FromSlash(file))
		if _, err := os.Stat(target); err == nil && file == "go/go.mod" {
			continue
		}
		data, err := templates.ReadFile("templates/binding/" + file + ".in")
		if err != nil {
			return err
		}
		text, err := render(file, string(data), values)
		if err != nil {
			return err
		}
		text = strings.TrimRight(text, "\n") + "\n"
		if file == "go/go.mod" {
			text = w.headerLine() + text
		}
		if _, err := writeFile(target, text); err != nil {
			return err
		}
	}
	if *replace != "" {
		local, err := filepath.Rel(goDir, w.path(*replace))
		if err != nil {
			return err
		}
		if err := w.goIn(goDir, nil, "mod", "edit", "-replace="+module+"="+filepath.ToSlash(local)); err != nil {
			return err
		}
	}
	fmt.Printf("Requiring %s@%s in %s/go/go.mod ...\n", module, version, libDir)
	if err := w.goIn(goDir, []string{"GOFLAGS=-mod=mod"}, "get", module+"@"+version); err != nil {
		return err
	}

	if err := w.addDependency(crate, libDir); err != nil {
		return err
	}
	if err := generate(dir, []string{lib}); err != nil {
		return err
	}
	// The shim imports the module now: go.mod marks it as a direct requirement.
	if err := w.goIn(goDir, []string{"GOFLAGS=-mod=mod"}, "mod", "tidy"); err != nil {
		return err
	}
	fmt.Printf(`
Added %[1]s/ (crate %[2]s, Go module %[3]s %[4]s), the feature %[5]s of %[6]s.
Next steps:
  - cargo test -p %[6]s --features %[5]s (builds the Go archive and runs the tests)
  - hand-written helpers, tests and examples go to %[1]s-utils/, hand-written Go code to %[1]s/go/ext/
  - a generate-%[5]s-bindings Makefile target, a README.md row and a CHANGELOG.md entry
`, libDir, crate, module, version, lib, w.umbrellaCrate)
	return nil
}

// addDependency adds the workspace dependency of a crate (of a binding, the umbrella) to the
// Cargo.toml of the workspace, if it is not there yet, with the version and registry of the
// dependency of the core crate.
func (w *workspace) addDependency(crate, cratePath string) error {
	manifest := w.path("Cargo.toml")
	data, err := os.ReadFile(manifest)
	if err != nil {
		return err
	}
	lines, err := withDependency(strings.Split(strings.TrimRight(string(data), "\n"), "\n"), w.coreCrate, crate, cratePath)
	if err != nil {
		return fmt.Errorf("%s: %w", manifest, err)
	}
	if lines == nil {
		return nil
	}
	if err := os.WriteFile(manifest, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("%s: added the workspace dependency %s\n", manifest, crate)
	return nil
}

// withDependency adds `crate = { version = ..., path = ... }` to the [workspace.dependencies] of
// the lines of a Cargo.toml, sorted by name; nil if it is there already.
func withDependency(lines []string, core, crate, cratePath string) ([]string, error) {
	start := -1
	for i, line := range lines {
		if line == "[workspace.dependencies]" {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return nil, errors.New("no [workspace.dependencies] table")
	}
	end := start
	for end < len(lines) && !strings.HasPrefix(lines[end], "[") {
		end++
	}
	for end > start && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}

	entry := func(name string) *regexp.Regexp {
		return regexp.MustCompile(`^` + regexp.QuoteMeta(name) + `\s*=`)
	}
	coreLine := ""
	for _, line := range lines[start:end] {
		if entry(crate).MatchString(line) {
			return nil, nil
		}
		if entry(core).MatchString(line) {
			coreLine = line
		}
	}
	if coreLine == "" {
		return nil, fmt.Errorf("no %s in [workspace.dependencies]", core)
	}
	fields := []string{fmt.Sprintf("path = %q", cratePath)}
	if m := regexp.MustCompile(`\bversion\s*=\s*"([^"]+)"`).FindStringSubmatch(coreLine); m != nil {
		fields = append([]string{fmt.Sprintf("version = %q", m[1])}, fields...)
	}
	if m := regexp.MustCompile(`\bregistry\s*=\s*"([^"]+)"`).FindStringSubmatch(coreLine); m != nil {
		fields = append(fields, fmt.Sprintf("registry = %q", m[1]))
	}
	newLine := fmt.Sprintf("%s = { %s }", crate, strings.Join(fields, ", "))

	at := end
	name := regexp.MustCompile(`^([A-Za-z0-9_-]+)\s*=`)
	for i := start; i < end; i++ {
		if m := name.FindStringSubmatch(lines[i]); m != nil && m[1] > crate {
			at = i
			break
		}
	}
	return append(lines[:at:at], append([]string{newLine}, lines[at:]...)...), nil
}
