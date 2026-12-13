package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"

	"github.com/obyvatelkcx58/her_on-go-rust-bindgen/bindgen"
)

// workspace is the Cargo workspace that gointerop generates into, as its gointerop.env sets it
// up. The paths are relative to its root, dir.
type workspace struct {
	dir string
	// The core crate: the runtime of the bindings, in Rust and in Go (go/).
	coreDir   string
	coreCrate string
	coreLinks string
	// The Go module of the runtime: GOINTEROP_CORE_GO_MODULE, else the one go/go.mod of the core
	// names already.
	coreGoModule string
	// The umbrella crate: a Cargo feature per binding, and the build of the one Go archive of the
	// program.
	umbrellaDir   string
	umbrellaCrate string
	// One generated crate per binding, <cratesDir>/<crateDirPrefix><lib>, named <cratePrefix><lib>.
	cratesDir      string
	cratePrefix    string
	crateDirPrefix string
	// The comment that starts the Rust, Go and C files gointerop makes from its templates, such as
	// a copyright notice: GOINTEROP_HEADER.
	header string
}

func openWorkspace(dir string) (*workspace, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(abs, "gointerop.env")
	settings, err := readSettings(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s not found: run gointerop in the root of a workspace (or with -C <workspace>), see its README", path)
	}
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"GOINTEROP_CORE_DIR", "GOINTEROP_CORE_CRATE", "GOINTEROP_UMBRELLA_DIR", "GOINTEROP_UMBRELLA_CRATE", "GOINTEROP_CRATES_DIR", "GOINTEROP_CRATE_PREFIX"} {
		if settings[key] == "" {
			return nil, fmt.Errorf("%s sets no %s", path, key)
		}
	}
	w := &workspace{
		dir:            abs,
		coreDir:        settings["GOINTEROP_CORE_DIR"],
		coreCrate:      settings["GOINTEROP_CORE_CRATE"],
		coreLinks:      settings["GOINTEROP_CORE_LINKS"],
		coreGoModule:   settings["GOINTEROP_CORE_GO_MODULE"],
		umbrellaDir:    settings["GOINTEROP_UMBRELLA_DIR"],
		umbrellaCrate:  settings["GOINTEROP_UMBRELLA_CRATE"],
		cratesDir:      settings["GOINTEROP_CRATES_DIR"],
		cratePrefix:    settings["GOINTEROP_CRATE_PREFIX"],
		crateDirPrefix: settings["GOINTEROP_CRATE_DIR_PREFIX"],
		header:         settings["GOINTEROP_HEADER"],
	}
	if w.coreLinks == "" {
		w.coreLinks = w.coreCrate
	}
	if _, err := exec.LookPath(bindgen.GoBinary()); err != nil {
		return nil, fmt.Errorf("go command %q not found: install Go 1.21+ (or set GO=<path of go>)", bindgen.GoBinary())
	}
	setGoEnv()
	return w, nil
}

// readSettings reads the KEY=value lines of a file (make reads gointerop.env as well); # starts
// a comment line.
func readSettings(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	settings := map[string]string{}
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; scanner.Scan(); n++ {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("%s:%d: not a KEY=value line", path, n)
		}
		settings[strings.TrimSpace(key)] = strings.TrimSpace(value)
	}
	return settings, nil
}

// setGoEnv sets up the go commands of gointerop (generation runs some): as in the build script of
// the umbrella crate, go.mod and go.sum change only on purpose (go get), and a go.work is ignored.
// They run the toolchain gointerop is built with, not a newer local go: the export data the
// generator reads, and so its output, must not depend on the machine. An explicit GOTOOLCHAIN wins.
func setGoEnv() {
	os.Setenv("GOWORK", "off")
	os.Setenv("GOFLAGS", "-mod=readonly")
	os.Setenv("CGO_ENABLED", "1")
	if os.Getenv("GOTOOLCHAIN") != "" {
		return
	}
	if regexp.MustCompile(`^go1\.\d+(\.\d+)?$`).MatchString(runtime.Version()) {
		os.Setenv("GOTOOLCHAIN", runtime.Version())
	} else {
		os.Setenv("GOTOOLCHAIN", "local")
	}
	if runtime.Version() != goToolchain {
		fmt.Fprintf(os.Stderr, "warning: gointerop is built with %s, not with %s (its go.mod): its output may differ from the one of other machines, build it with make build\n", runtime.Version(), goToolchain)
	}
}

// headerLine is the header of the workspace as a comment line of Rust, Go and C, if it has one.
func (w *workspace) headerLine() string {
	if w.header == "" {
		return ""
	}
	return "// " + w.header + "\n"
}

func (w *workspace) path(elem ...string) string {
	return filepath.Join(append([]string{w.dir}, elem...)...)
}

// coreGoDir is the Go module of the runtime, go/ of the core crate.
func (w *workspace) coreGoDir() string {
	return w.path(w.coreDir, "go")
}

// bindingDir is the crate of a binding, relative to the root of the workspace:
// <cratesDir>/<crateDirPrefix><lib>.
func (w *workspace) bindingDir(lib string) string {
	return path.Join(w.cratesDir, w.crateDirPrefix+lib)
}

// bindingGoDir is the Go module of a binding, go/ of its crate: its go.mod pins the version of the
// bound Go module, shim/ holds its shim and ext/ its hand-written Go code.
func (w *workspace) bindingGoDir(lib string) string {
	return w.path(w.bindingDir(lib), "go")
}

// bindings are the libs of the folders of <cratesDir> with a bindgen.env, <crateDirPrefix><lib>.
func (w *workspace) bindings() ([]string, error) {
	files, err := filepath.Glob(w.path(w.cratesDir, "*", "bindgen.env"))
	if err != nil {
		return nil, err
	}
	var libs []string
	for _, file := range files {
		folder := filepath.Base(filepath.Dir(file))
		lib, ok := strings.CutPrefix(folder, w.crateDirPrefix)
		if !ok {
			return nil, fmt.Errorf("%s/%s is a binding, but GOINTEROP_CRATE_DIR_PREFIX names its folder %s: move it there (and its %s-utils)",
				w.cratesDir, folder, w.bindingDir(folder), folder)
		}
		libs = append(libs, lib)
	}
	sort.Strings(libs)
	return libs, nil
}

// goIn runs go in a directory of the workspace, its output to the terminal; env adds variables.
func (w *workspace) goIn(dir string, env []string, args ...string) error {
	cmd := exec.Command(bindgen.GoBinary(), args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		rel, _ := filepath.Rel(w.dir, dir)
		return fmt.Errorf("go %s in %s: %w", strings.Join(args, " "), rel, err)
	}
	return nil
}

// goOutput runs go in a directory and returns its output, without its errors.
func goOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command(bindgen.GoBinary(), args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

var templateVariable = regexp.MustCompile(`\{\{([A-Z_]+)\}\}`)

// render replaces the {{VARIABLE}}s of a template.
func render(name, text string, values map[string]string) (string, error) {
	var missing []string
	text = templateVariable.ReplaceAllStringFunc(text, func(v string) string {
		value, ok := values[v[2:len(v)-2]]
		if !ok {
			missing = append(missing, v)
		}
		return value
	})
	if missing != nil {
		return "", fmt.Errorf("template %s: %s without a value", name, strings.Join(missing, ", "))
	}
	return text, nil
}

// writeFile writes a file unless it has the content already (a new mtime alone rebuilds a
// crate); it reports whether it wrote.
func writeFile(path, content string) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && string(old) == content {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	return true, os.WriteFile(path, []byte(content), 0o644)
}

// The comment of the line that marks a generated file, by file name extension.
var commentPrefix = map[string]string{".rs": "//", ".go": "//", ".c": "//", ".h": "//", ".mod": "//", ".toml": "#"}

// markGenerated starts a file made from templates/<template> with the line that marks it
// generated, after the header of the workspace in a source file. It does not name where gointerop
// is: the output must not depend on the machine.
func (w *workspace) markGenerated(template, name, text string) string {
	comment, ok := commentPrefix[path.Ext(name)]
	if !ok {
		return text
	}
	marker := comment + " Code generated by gointerop from templates/" + template + ". DO NOT EDIT.\n"
	if comment != "//" {
		return marker + text
	}
	return w.headerLine() + marker + "\n" + text
}

// writeTemplates writes the files of templates/<template> into the folder dst of the workspace,
// rendered with values and marked generated, but those skip names (by their path in dst). It
// returns the files it wrote (changed or not) and the number it changed.
func (w *workspace) writeTemplates(template, dst string, values map[string]string, skip func(rel string) bool) (map[string]bool, int, error) {
	root := "templates/" + template
	written := map[string]bool{}
	changed := 0
	err := fs.WalkDir(templates, root, func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimSuffix(strings.TrimPrefix(name, root+"/"), ".in")
		if skip != nil && skip(rel) {
			return nil
		}
		data, err := templates.ReadFile(name)
		if err != nil {
			return err
		}
		text, err := render(name, string(data), values)
		if err != nil {
			return err
		}
		text = w.markGenerated(template, rel, strings.TrimRight(text, "\n")+"\n")
		target := w.path(dst, filepath.FromSlash(rel))
		written[target] = true
		wrote, err := writeFile(target, text)
		if wrote {
			changed++
		}
		return err
	})
	return written, changed, err
}

// removeStale removes the files of the folders dirs of the crate dir that are neither written nor
// kept (keep gets their path in the crate), then the folders that are left empty; it returns the
// number of files it removed.
func (w *workspace) removeStale(dir string, dirs []string, written map[string]bool, keep func(rel string) bool) (int, error) {
	removed := 0
	for _, sub := range dirs {
		root := w.path(dir, filepath.FromSlash(sub))
		var folders []string
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(w.path(dir), p)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				folders = append(folders, p)
				return nil
			}
			if written[p] || (keep != nil && keep(rel)) {
				return nil
			}
			removed++
			return os.Remove(p)
		})
		if err != nil {
			return removed, err
		}
		// Deepest first: a folder empty once its folders are gone goes as well.
		sort.Sort(sort.Reverse(sort.StringSlice(folders)))
		for _, folder := range folders {
			if entries, err := os.ReadDir(folder); err == nil && len(entries) == 0 {
				if err := os.Remove(folder); err != nil {
					return removed, err
				}
			}
		}
	}
	return removed, nil
}
