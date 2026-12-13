package bindgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// program is what load reads: the packages to bind with their types and doc comments.
type program struct {
	module        string
	moduleVersion string
	goVersion     string
	packages      []*types.Package          // of the module, sorted by path
	externs       map[string]*types.Package // packages of -extern symbols, by path
	externNames   map[string]map[string]bool
	ext           *types.Package    // the hand-written package of -ext, if any
	docs          map[string]string // "<pkg path>.<Name>[.<Member>]" -> doc comment
	pkgDocs       map[string]string // package path -> package doc comment
	pkgNames      map[string]string // package path -> package name
	fset          *token.FileSet
	listed        map[string]*listedPackage // the packages and their dependencies, by path
	docsRead      map[string]bool
}

type listedPackage struct {
	ImportPath string
	Name       string
	Dir        string
	Export     string
	GoFiles    []string
	CgoFiles   []string
	DepOnly    bool
	Module     *struct {
		Path    string
		Version string
		Main    bool
	}
	Error *struct{ Err string }
}

// The tags of the archive build (build.rs), so the types are those Rust gets.
const buildTags = "-tags=netgo,osusergo"

// goCommand runs in the Go module of the shim, so with its toolchain (GOTOOLCHAIN).
func goCommand(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command(GoBinary(), args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=readonly", "CGO_ENABLED=1")
	return cmd
}

func goList(dir string, args ...string) ([]*listedPackage, error) {
	cmd := goCommand(dir, append([]string{"list", buildTags}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	var pkgs []*listedPackage
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p listedPackage
		if err := dec.Decode(&p); err != nil {
			return nil, err
		}
		pkgs = append(pkgs, &p)
	}
	return pkgs, nil
}

func load(opts *options) (*program, error) {
	prog := &program{
		module:      opts.module,
		externs:     map[string]*types.Package{},
		externNames: map[string]map[string]bool{},
		docs:        map[string]string{},
		pkgDocs:     map[string]string{},
		pkgNames:    map[string]string{},
		fset:        token.NewFileSet(),
		docsRead:    map[string]bool{},
	}

	var targets []string
	if len(opts.packages) == 0 {
		all, err := goList(opts.goDir, "-e", "-json=ImportPath,Name,Error", opts.module+"/...")
		if err != nil {
			return nil, err
		}
		for _, p := range all {
			if p.Error == nil && p.Name != "main" && !isInternal(p.ImportPath) {
				targets = append(targets, p.ImportPath)
			}
		}
	} else {
		for _, rel := range opts.packages {
			if rel == "." || rel == "" {
				targets = append(targets, opts.module)
			} else {
				targets = append(targets, opts.module+"/"+strings.Trim(rel, "/"))
			}
		}
	}
	sort.Strings(targets)
	if len(targets) == 0 {
		return nil, fmt.Errorf("no packages of %s to bind", opts.module)
	}

	var externPkgs []string
	for _, ext := range opts.externs {
		i := strings.LastIndex(ext, ".")
		if i <= 0 || i < strings.LastIndex(ext, "/") {
			return nil, fmt.Errorf("-extern %q: want <package path>.<Name>", ext)
		}
		pkg, name := ext[:i], ext[i+1:]
		if prog.externNames[pkg] == nil {
			prog.externNames[pkg] = map[string]bool{}
			externPkgs = append(externPkgs, pkg)
		}
		prog.externNames[pkg][name] = true
	}

	extPath, err := resolveExt(opts)
	if err != nil {
		return nil, err
	}

	args := append([]string{"-e", "-export", "-deps", "-json=ImportPath,Name,Dir,Export,GoFiles,CgoFiles,DepOnly,Module,Error"}, targets...)
	args = append(args, externPkgs...)
	if extPath != "" {
		args = append(args, extPath)
	}
	listed, err := goList(opts.goDir, args...)
	if err != nil {
		return nil, err
	}
	exports := map[string]string{}
	byPath := map[string]*listedPackage{}
	for _, p := range listed {
		exports[p.ImportPath] = p.Export
		byPath[p.ImportPath] = p
		prog.pkgNames[p.ImportPath] = p.Name
	}
	prog.listed = byPath
	all := append(append([]string(nil), targets...), externPkgs...)
	if extPath != "" {
		all = append(all, extPath)
	}
	for _, path := range all {
		p := byPath[path]
		if p == nil {
			return nil, fmt.Errorf("package %s not found by go list in %s", path, opts.goDir)
		}
		if p.Error != nil {
			return nil, fmt.Errorf("package %s: %s", path, p.Error.Err)
		}
	}
	if p := byPath[extPath]; p != nil && (p.Module == nil || !p.Module.Main) {
		return nil, fmt.Errorf("-ext %s: not a package of the Go module of -go-dir %s", opts.ext, opts.goDir)
	}
	if root := byPath[targets[0]]; root.Module != nil {
		prog.moduleVersion = root.Module.Version
	}
	if prog.moduleVersion == "" {
		return nil, fmt.Errorf("%s has no version in %s/go.mod (go get %s@<version>)", opts.module, opts.goDir, opts.module)
	}

	imp := importer.ForCompiler(prog.fset, "gc", func(path string) (io.ReadCloser, error) {
		file := exports[path]
		if file == "" {
			return nil, fmt.Errorf("no export data of %s", path)
		}
		return os.Open(file)
	})
	for _, path := range targets {
		pkg, err := imp.Import(path)
		if err != nil {
			return nil, fmt.Errorf("type-checking %s: %v", path, err)
		}
		prog.packages = append(prog.packages, pkg)
		if err := prog.readDocs(path); err != nil {
			return nil, err
		}
	}
	for _, path := range externPkgs {
		pkg, err := imp.Import(path)
		if err != nil {
			return nil, fmt.Errorf("type-checking %s: %v", path, err)
		}
		prog.externs[path] = pkg
		if err := prog.readDocs(path); err != nil {
			return nil, err
		}
	}

	if extPath != "" {
		if prog.ext, err = imp.Import(extPath); err != nil {
			return nil, fmt.Errorf("type-checking %s: %v", extPath, err)
		}
		if err := prog.readDocs(extPath); err != nil {
			return nil, err
		}
	}

	version, err := goCommand(opts.goDir, "env", "GOVERSION").Output()
	if err == nil {
		prog.goVersion = strings.TrimSpace(string(version))
	}
	return prog, nil
}

// resolveExt is the import path of -ext: ./<dir> is a directory of the Go module of -go-dir.
func resolveExt(opts *options) (string, error) {
	if !strings.HasPrefix(opts.ext, "./") {
		return opts.ext, nil
	}
	module, err := GoModulePath(opts.goDir)
	if err != nil {
		return "", err
	}
	return module + "/" + path.Clean(strings.TrimPrefix(opts.ext, "./")), nil
}

// bound are the packages whose members are bound: those of the module, and the -ext one.
func (prog *program) bound() []*types.Package {
	if prog.ext == nil {
		return prog.packages
	}
	return append(append([]*types.Package(nil), prog.packages...), prog.ext)
}

// isExt: pkgPath is the -ext package.
func (prog *program) isExt(pkgPath string) bool {
	return prog.ext != nil && prog.ext.Path() == pkgPath
}

func isInternal(importPath string) bool {
	for _, part := range strings.Split(importPath, "/") {
		if part == "internal" || part == "testdata" {
			return true
		}
	}
	return false
}

// doc is the doc comment of "<pkg path>.<Name>[.<Member>]", of a declaration of pkgPath: the docs
// of the packages besides the bound ones (of the types the bindings use) are read once needed.
func (prog *program) doc(key, pkgPath string) string {
	if !prog.docsRead[pkgPath] {
		// Docs are an extra: a package that does not parse has none.
		_ = prog.readDocs(pkgPath)
	}
	return prog.docs[key]
}

// readDocs records the doc comments of the exported declarations of a package.
func (prog *program) readDocs(pkgPath string) error {
	if prog.docsRead[pkgPath] {
		return nil
	}
	prog.docsRead[pkgPath] = true
	p := prog.listed[pkgPath]
	if p == nil {
		return nil
	}
	files := append(append([]string(nil), p.GoFiles...), p.CgoFiles...)
	for _, name := range files {
		f, err := parser.ParseFile(prog.fset, filepath.Join(p.Dir, name), nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if f.Doc != nil && prog.pkgDocs[p.ImportPath] == "" {
			prog.pkgDocs[p.ImportPath] = f.Doc.Text()
		}
		for _, decl := range f.Decls {
			prog.readDeclDocs(p.ImportPath, decl)
		}
	}
	return nil
}

func (prog *program) readDeclDocs(pkg string, decl ast.Decl) {
	set := func(key string, groups ...*ast.CommentGroup) {
		for _, g := range groups {
			if g != nil && strings.TrimSpace(g.Text()) != "" {
				prog.docs[key] = g.Text()
				return
			}
		}
	}
	switch d := decl.(type) {
	case *ast.FuncDecl:
		if !d.Name.IsExported() {
			return
		}
		if d.Recv == nil || len(d.Recv.List) == 0 {
			set(pkg+"."+d.Name.Name, d.Doc)
			return
		}
		if recv := receiverName(d.Recv.List[0].Type); recv != "" {
			set(pkg+"."+recv+"."+d.Name.Name, d.Doc)
		}
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			var single *ast.CommentGroup
			if len(d.Specs) == 1 {
				single = d.Doc
			}
			switch s := spec.(type) {
			case *ast.TypeSpec:
				if !s.Name.IsExported() {
					continue
				}
				key := pkg + "." + s.Name.Name
				set(key, s.Doc, single, s.Comment)
				switch t := s.Type.(type) {
				case *ast.StructType:
					for _, field := range t.Fields.List {
						for _, name := range field.Names {
							set(key+"."+name.Name, field.Doc, field.Comment)
						}
					}
				case *ast.InterfaceType:
					for _, m := range t.Methods.List {
						for _, name := range m.Names {
							set(key+"."+name.Name, m.Doc, m.Comment)
						}
					}
				}
			case *ast.ValueSpec:
				for _, name := range s.Names {
					if name.IsExported() {
						set(pkg+"."+name.Name, s.Doc, s.Comment, single)
					}
				}
			}
		}
	}
}

func receiverName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return receiverName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return receiverName(t.X)
	case *ast.IndexListExpr:
		return receiverName(t.X)
	}
	return ""
}

// relPath is the path of a package of the module relative to its root, "" for the root.
func (prog *program) relPath(pkgPath string) (string, bool) {
	if pkgPath == prog.module {
		return "", true
	}
	if strings.HasPrefix(pkgPath, prog.module+"/") {
		return strings.TrimPrefix(pkgPath, prog.module+"/"), true
	}
	return "", false
}

// rootName is the Rust module name of the module root: its package name, else its last element.
func (prog *program) rootName() string {
	if name := prog.pkgNames[prog.module]; name != "" {
		return name
	}
	return path.Base(prog.module)
}
