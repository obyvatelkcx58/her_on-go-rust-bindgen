package bindgen

import (
	"fmt"
	"go/constant"
	"go/types"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type typeKind int

const (
	kindStruct    typeKind = iota // a struct: fields and methods, handle of *T
	kindOpaque                    // another value type (slice, map, ...): handle of *T, methods
	kindInterface                 // handle of the interface value, methods
	kindNewtype                   // a named number, bool or string, or a slice or array of numbers: a Rust newtype, by value
)

// The shapes of a newtype.
type shape int

const (
	shapeBasic shape = iota // a number, bool or string: basic
	shapeSlice              // a slice of numbers (elem): Vec
	shapeArray              // an array of numbers (elem, arrayLen): [T; N]
)

// typeInfo is a named Go type that has a Rust type.
type typeInfo struct {
	obj      *types.TypeName
	named    *types.Named
	args     []types.Type    // of an instance of a generic type
	home     *types.TypeName // where the Rust type lives: obj, or the public alias of obj (publicAliases)
	kind     typeKind
	bound    bool         // its members are generated: of a bound package, or an -extern
	basic    *types.Basic // of shapeBasic
	shape    shape
	elem     *types.Basic // of shapeSlice and shapeArray
	arrayLen int64
	rustName string
	rustPath string
	module   *rustModule
	goExpr   string // in the shim
	cBase    string // prefix of its exports
	err      error
	emitted  bool
}

// sym is the Go name of the type the bindings use: of its package, or of its public alias, with
// the type arguments of an instance.
func (info *typeInfo) sym() string {
	if info.args != nil {
		return info.docSym() + goTypeArgs(info.args, (*types.Package).Path)
	}
	return info.docSym()
}

// docSym is the key of the doc comment of the type: of the generic type, for an instance.
func (info *typeInfo) docSym() string {
	return info.home.Pkg().Path() + "." + info.home.Name()
}

// joinDocs joins doc comments, as paragraphs.
func joinDocs(docs ...string) string {
	var parts []string
	for _, d := range docs {
		if d != "" {
			parts = append(parts, d)
		}
	}
	return strings.Join(parts, "\n\n")
}

type rustModule struct {
	name     string
	path     string
	goPkg    string
	doc      string
	children map[string]*rustModule
	items    map[string]string // sort key -> code
	values   nameSet
	types    nameSet
}

func newModule(name, parentPath string) *rustModule {
	p := name
	if parentPath != "" {
		p = parentPath + "::" + name
	}
	return &rustModule{name: name, path: p, children: map[string]*rustModule{}, items: map[string]string{}, values: nameSet{}, types: nameSet{}}
}

func (m *rustModule) child(name string) *rustModule {
	if c, ok := m.children[name]; ok {
		return c
	}
	c := newModule(m.types.claim(name), m.path)
	m.children[name] = c
	return c
}

type generator struct {
	opts      *options
	prog      *program
	prefix    string // of the exported C symbols
	crate     *rustModule
	modules   map[string]*rustModule // Go package path -> module
	types     map[*types.TypeName]*typeInfo
	instances []*typeInfo // of generic types, found by types.Identical
	// Generic types and functions: reported as left out unless bound as an instance.
	generics     []types.Object
	instantiated map[types.Object]bool
	typesContext *types.Context    // of the -instantiate instances
	aliases      map[string]string // Go package path -> import alias in the shim
	blocked      map[string]bool
	files        map[string]*strings.Builder // Go files of the shim, by name
	cur          string
	ffi          []string
	callbacks    map[string]*callback
	cbOrder      []*callback
	rep          *report
	pending      []*typeInfo // opaque types to emit
	exports      nameSet
	// publicAliases: a type the shim cannot name (of an internal package, or unexported) -> an
	// exported alias of it the shim can, as `type FunctionCode = protocol.FunctionCode`.
	publicAliases map[*types.TypeName]*types.TypeName
	goModule      string          // the Rust module of the packages of other modules
	goMod         *rustModule     // that module, once used
	extName       string          // the Rust module of the -ext package
	chanElems     []*chanElem     // the element types of the channels of the API
	chanRust      strings.Builder // their operations: crate::__chans
	// The _async variants of the functions of the packages: emitted last, their names must not
	// take those of other items.
	asyncFuncs []func()
	changed    []string // files written or removed
}

func newGenerator(opts *options, prog *program) *generator {
	g := &generator{
		opts:         opts,
		prog:         prog,
		prefix:       "gointerop_" + strings.Trim(sanitize(opts.lib), "_"),
		crate:        newModule("crate", ""),
		modules:      map[string]*rustModule{},
		types:        map[*types.TypeName]*typeInfo{},
		aliases:      map[string]string{},
		instantiated: map[types.Object]bool{},
		typesContext: types.NewContext(),
		blocked:      map[string]bool{},
		files:        map[string]*strings.Builder{},
		callbacks:    map[string]*callback{},
		rep:          newReport(opts, prog),
		exports:      nameSet{},
	}
	g.publicAliases = g.findPublicAliases()
	for _, name := range opts.blocklist {
		g.blocked[name] = true
	}
	// Names of the crate root besides the root package: gointerop (the core crate, re-exported by
	// lib.rs), then modules, so a package of the module named go takes its name and the other
	// modules move to go_2.
	g.crate.types.claim("gointerop")
	for _, pkg := range prog.packages {
		if rel, ok := prog.relPath(pkg.Path()); ok && rel != "" {
			g.crate.child(moduleName(strings.Split(rel, "/")[0]))
		}
	}
	g.goModule = g.crate.types.claim("go")
	if prog.ext != nil {
		g.extName = g.crate.types.claim("ext")
	}
	g.crate.types.claim("__callbacks")
	g.crate.types.claim("__chans")
	g.crate.types.claim("__ffi")
	for _, name := range []string{"GO_MODULE", "GO_MODULE_VERSION", "GO_VERSION", "go_module_version"} {
		g.crate.values.claim(name)
	}
	return g
}

// module of a Go package: the module root is the crate root, its packages below it, the -ext
// package crate::ext, the packages of other modules below crate::go.
func (g *generator) module(pkgPath string) *rustModule {
	if m, ok := g.modules[pkgPath]; ok {
		return m
	}
	m := g.crate
	if g.prog.isExt(pkgPath) {
		// Claimed in newGenerator, as go.
		m = newModule(g.extName, g.crate.path)
		g.crate.children["\x00ext"] = m
	} else if rel, ok := g.prog.relPath(pkgPath); ok {
		if rel != "" {
			for _, elem := range strings.Split(rel, "/") {
				m = m.child(moduleName(elem))
			}
		}
	} else {
		if g.goMod == nil {
			// Its name is claimed already (newGenerator); the key cannot be a module name.
			g.goMod = newModule(g.goModule, g.crate.path)
			g.goMod.doc = "Go packages outside the bound module: the types the bindings use, without members but for those\nbound with `-extern`."
			g.crate.children["\x00go"] = g.goMod
		}
		m = g.goMod
		for _, elem := range strings.Split(pkgPath, "/") {
			m = m.child(moduleName(elem))
		}
	}
	m.goPkg = pkgPath
	g.modules[pkgPath] = m
	return m
}

// claimType claims a type name in m: tuple structs take the name in the type and the value
// namespace both.
func (m *rustModule) claimType(name string) string {
	unique := name
	for i := 2; m.types[unique] || m.values[unique]; i++ {
		unique = fmt.Sprintf("%s_%d", name, i)
	}
	m.types[unique], m.values[unique] = true, true
	return unique
}

// alias is the import name of a package in the shim.
func (g *generator) alias(pkgPath string) string {
	if a, ok := g.aliases[pkgPath]; ok {
		return a
	}
	a := "p_" + strings.Trim(sanitize(pkgPath), "_")
	g.aliases[pkgPath] = a
	return a
}

// importable: the shim can import the package (another module's internal packages and main
// packages it cannot).
func (g *generator) importable(pkgPath string) bool {
	return !isInternal(pkgPath) && g.prog.pkgNames[pkgPath] != "main"
}

// nameable: the shim can name the type.
func (g *generator) nameable(obj *types.TypeName) bool {
	return obj.Pkg() != nil && obj.Exported() && g.importable(obj.Pkg().Path())
}

// findPublicAliases finds the exported aliases of the types the shim cannot name, as a root package
// has for the types of its internal packages: such a type is bound where its alias is.
// The first alias wins: of the bound packages and -extern ones by path, then of the packages they
// import, breadth first.
func (g *generator) findPublicAliases() map[*types.TypeName]*types.TypeName {
	found := map[*types.TypeName]*types.TypeName{}
	queue := append([]*types.Package(nil), g.prog.bound()...)
	for _, p := range sortedKeys(g.prog.externs) {
		queue = append(queue, g.prog.externs[p])
	}
	seen := map[*types.Package]bool{}
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]
		if seen[pkg] {
			continue
		}
		seen[pkg] = true
		imports := append([]*types.Package(nil), pkg.Imports()...)
		sort.Slice(imports, func(i, j int) bool { return imports[i].Path() < imports[j].Path() })
		queue = append(queue, imports...)
		if !g.importable(pkg.Path()) {
			continue
		}
		scope := pkg.Scope()
		for _, name := range scope.Names() {
			o, ok := scope.Lookup(name).(*types.TypeName)
			if !ok || !o.Exported() || !o.IsAlias() {
				continue
			}
			named, ok := types.Unalias(o.Type()).(*types.Named)
			if !ok || named.TypeArgs().Len() > 0 || g.nameable(named.Obj()) {
				continue
			}
			if _, ok := found[named.Obj()]; !ok {
				found[named.Obj()] = o
			}
		}
	}
	return found
}

// goType is t as Go source in the shim: a type the shim cannot name by its public alias.
func (g *generator) goType(t types.Type) string {
	var b strings.Builder
	g.writeGoType(&b, t)
	return b.String()
}

func (g *generator) writeGoType(b *strings.Builder, t types.Type) {
	switch x := t.(type) {
	case *types.Alias:
		g.writeGoType(b, types.Unalias(x))
	case *types.Named:
		obj := x.Obj()
		if a := g.publicAliases[obj]; a != nil {
			obj = a
		}
		if obj.Pkg() != nil {
			b.WriteString(g.alias(obj.Pkg().Path()) + ".")
		}
		b.WriteString(obj.Name())
		if args := x.TypeArgs(); args.Len() > 0 && obj == x.Obj() {
			b.WriteString("[")
			for i := 0; i < args.Len(); i++ {
				if i > 0 {
					b.WriteString(", ")
				}
				g.writeGoType(b, args.At(i))
			}
			b.WriteString("]")
		}
	case *types.Pointer:
		b.WriteString("*")
		g.writeGoType(b, x.Elem())
	case *types.Slice:
		b.WriteString("[]")
		g.writeGoType(b, x.Elem())
	case *types.Array:
		fmt.Fprintf(b, "[%d]", x.Len())
		g.writeGoType(b, x.Elem())
	case *types.Map:
		b.WriteString("map[")
		g.writeGoType(b, x.Key())
		b.WriteString("]")
		g.writeGoType(b, x.Elem())
	case *types.Interface:
		if x.Empty() {
			// As the source has it: go/types prints interface{} for an any alias Unalias-ed.
			b.WriteString("any")
		} else {
			b.WriteString(types.TypeString(t, func(p *types.Package) string { return g.alias(p.Path()) }))
		}
	case *types.Signature:
		b.WriteString("func(")
		for i := 0; i < x.Params().Len(); i++ {
			if i > 0 {
				b.WriteString(", ")
			}
			p := x.Params().At(i).Type()
			if x.Variadic() && i == x.Params().Len()-1 {
				b.WriteString("...")
				p = p.(*types.Slice).Elem()
			}
			g.writeGoType(b, p)
		}
		b.WriteString(")")
		switch n := x.Results().Len(); n {
		case 0:
		case 1:
			b.WriteString(" ")
			g.writeGoType(b, x.Results().At(0).Type())
		default:
			b.WriteString(" (")
			for i := 0; i < n; i++ {
				if i > 0 {
					b.WriteString(", ")
				}
				g.writeGoType(b, x.Results().At(i).Type())
			}
			b.WriteString(")")
		}
	default:
		b.WriteString(types.TypeString(t, func(p *types.Package) string { return g.alias(p.Path()) }))
	}
}

// cPkg is the part of the export names of a package.
func (g *generator) cPkg(pkgPath string) string {
	if g.prog.isExt(pkgPath) {
		return g.extName + "__"
	}
	if rel, ok := g.prog.relPath(pkgPath); ok {
		if rel == "" {
			return ""
		}
		return sanitize(rel) + "__"
	}
	return "go_" + strings.Trim(sanitize(pkgPath), "_") + "__"
}

func (g *generator) isBoundPkg(pkgPath string) bool {
	for _, p := range g.prog.bound() {
		if p.Path() == pkgPath {
			return true
		}
	}
	return false
}

func (g *generator) isExternSymbol(pkgPath, name string) bool {
	return g.prog.externNames[pkgPath][name]
}

func (g *generator) typeInfo(n *types.Named) (*typeInfo, error) {
	obj := n.Obj()
	instance := n.TypeArgs().Len() > 0
	if instance {
		if info := g.instance(n); info != nil {
			return info, info.err
		}
	} else if info, ok := g.types[obj]; ok {
		return info, info.err
	}
	info := &typeInfo{obj: obj, named: n, home: obj}
	if instance {
		info.args = typeList(n.TypeArgs())
		g.instances = append(g.instances, info)
	} else {
		g.types[obj] = info
	}
	if a := g.publicAliases[obj]; a != nil && !instance {
		info.home = a
	}
	switch {
	case n.TypeParams().Len() > 0 && !instance:
		info.err = unsupportedf("generic type %s", n)
	case instance && g.typeArgsErr(info.args) != nil:
		info.err = g.typeArgsErr(info.args)
	case obj.Pkg() == nil:
		info.err = unsupportedf("predeclared type %s", obj.Name())
	case !g.nameable(info.home) && !obj.Exported():
		info.err = unsupportedf("unexported type %s", n)
	case !g.nameable(info.home):
		info.err = unsupportedf("type %s of a package the shim cannot import", n)
	case g.blocked[obj.Name()] || g.blocked[info.home.Name()]:
		info.err = unsupportedf("type %s is blocklisted", n)
	}
	if info.err != nil {
		return nil, info.err
	}
	pkgPath, goName := info.home.Pkg().Path(), info.home.Name()
	info.bound = g.isBoundPkg(pkgPath) || g.isExternSymbol(pkgPath, goName)
	switch u := n.Underlying().(type) {
	case *types.Basic:
		if u.Kind() == types.UnsafePointer || u.Info()&types.IsComplex != 0 {
			info.err = unsupportedf("type %s of %s", n, u)
			return nil, info.err
		}
		info.kind, info.basic = kindNewtype, u
	case *types.Interface:
		info.kind = kindInterface
	case *types.Struct:
		info.kind = kindOpaque
		if info.bound {
			info.kind = kindStruct
		}
	case *types.Signature:
		info.err = unsupportedf("func type %s as a value", n)
		return nil, info.err
	case *types.Slice:
		info.kind = kindOpaque
		if b, ok := numberType(u.Elem()); ok {
			info.kind, info.shape, info.elem = kindNewtype, shapeSlice, b
		}
	case *types.Array:
		info.kind = kindOpaque
		if b, ok := numberType(u.Elem()); ok && u.Len() > 0 {
			info.kind, info.shape, info.elem, info.arrayLen = kindNewtype, shapeArray, b, u.Len()
		}
	default:
		info.kind = kindOpaque
	}
	info.module = g.module(pkgPath)
	info.goExpr = g.alias(pkgPath) + "." + goName
	info.cBase = g.prefix + "__" + g.cPkg(pkgPath) + goName
	rustName := rustTypeName(goName)
	if instance {
		// Not in the scope of its package: emitted with the opaque types.
		suffix := instanceSuffix(info.args)
		rustName += suffix
		info.goExpr = g.goType(n)
		info.cBase += "_" + suffix
		g.instantiated[obj] = true
	}
	info.rustName = info.module.claimType(rustName)
	info.rustPath = info.module.path + "::" + info.rustName
	if !info.bound || instance {
		g.pending = append(g.pending, info)
	}
	return info, nil
}

// collect walks the bound packages and the -extern symbols.
func (g *generator) collect() error {
	for _, pkg := range g.prog.bound() {
		m := g.module(pkg.Path())
		m.doc = g.prog.pkgDocs[pkg.Path()]
		g.cur = g.fileName(pkg.Path())
		scope := pkg.Scope()
		for _, name := range scope.Names() {
			if token := scope.Lookup(name); token.Exported() {
				g.object(token)
			}
		}
	}
	for _, p := range sortedKeys(g.prog.externs) {
		pkg := g.prog.externs[p]
		g.cur = g.fileName(p)
		for _, name := range sortedKeys(g.prog.externNames[p]) {
			obj := pkg.Scope().Lookup(name)
			if obj == nil || !obj.Exported() {
				return fmt.Errorf("-extern %s.%s: no such exported name", p, name)
			}
			g.module(p)
			g.object(obj)
		}
	}
	if err := g.instantiate(); err != nil {
		return err
	}
	// Opaque types and instances found on the way: emitted last, they may find more.
	for len(g.pending) > 0 {
		info := g.pending[0]
		g.pending = g.pending[1:]
		g.cur = g.fileName(info.home.Pkg().Path())
		g.emitType(info)
	}
	for _, emit := range g.asyncFuncs {
		emit()
	}
	for _, obj := range g.generics {
		sym := obj.Pkg().Path() + "." + obj.Name()
		switch {
		case g.instantiated[obj]:
		case isFunc(obj):
			g.rep.skip(sym, "generic function: bound per instance, see -instantiate")
		default:
			g.rep.skip(sym, "generic type: bound per instance, as the API uses it or -instantiate names it")
		}
	}
	return nil
}

func isFunc(obj types.Object) bool {
	_, ok := obj.(*types.Func)
	return ok
}

// fileName is the Go file of the exports of a package in the shim. It ends in _pkg.go: a name
// ending in _<GOOS> or _<GOARCH> would be a build constraint.
func (g *generator) fileName(pkgPath string) string {
	name := "go_" + strings.Trim(sanitize(pkgPath), "_")
	if g.prog.isExt(pkgPath) {
		name = g.extName
	} else if rel, ok := g.prog.relPath(pkgPath); ok {
		name = "root"
		if rel != "" {
			name = strings.Trim(sanitize(rel), "_")
		}
	}
	return name + "_pkg.go"
}

func (g *generator) goFile() *strings.Builder {
	b, ok := g.files[g.cur]
	if !ok {
		b = &strings.Builder{}
		g.files[g.cur] = b
	}
	return b
}

func (g *generator) doc(key string, pkgPath string) string {
	return g.markdown(g.prog.doc(key, pkgPath), pkgPath)
}

// markdown of a doc comment of the package pkgPath.
func (g *generator) markdown(text, pkgPath string) string {
	ctx := docContext{pkg: pkgPath}
	if g.prog.ext != nil {
		ctx.local = g.prog.ext.Path()
	}
	return markdown(text, ctx)
}

func (g *generator) object(obj types.Object) {
	pkgPath := obj.Pkg().Path()
	name := obj.Name()
	if g.blocked[name] {
		g.rep.skip(pkgPath+"."+name, "blocklisted")
		return
	}
	switch o := obj.(type) {
	case *types.TypeName:
		if o.IsAlias() {
			g.alias_(o)
			return
		}
		named, ok := o.Type().(*types.Named)
		if !ok {
			g.rep.skip(pkgPath+"."+name, "not a named type")
			return
		}
		if _, isFunc := named.Underlying().(*types.Signature); isFunc {
			g.rep.skip(pkgPath+"."+name, "func type: only as the type of a callback parameter")
			return
		}
		if named.TypeParams().Len() > 0 {
			g.generics = append(g.generics, o)
			return
		}
		info, err := g.typeInfo(named)
		if err != nil {
			g.rep.skip(pkgPath+"."+name, err.Error())
			return
		}
		g.emitType(info)
	case *types.Func:
		g.emitFunc(o)
	case *types.Const:
		g.emitConst(o)
	case *types.Var:
		g.emitVar(o)
	}
}

// alias_ of a type alias: a Rust type alias of the type it stands for.
func (g *generator) alias_(o *types.TypeName) {
	pkgPath := o.Pkg().Path()
	named, ok := types.Unalias(o.Type()).(*types.Named)
	if !ok {
		g.rep.skip(pkgPath+"."+o.Name(), "alias of an unnamed type")
		return
	}
	if _, isFunc := named.Underlying().(*types.Signature); isFunc {
		g.rep.skip(pkgPath+"."+o.Name(), "alias of a func type")
		return
	}
	info, err := g.typeInfo(named)
	if err != nil {
		g.rep.skip(pkgPath+"."+o.Name(), err.Error())
		return
	}
	if info.home == o {
		// The type itself, of a package the shim cannot import.
		g.emitType(info)
		return
	}
	m := g.module(pkgPath)
	name := m.types.claim(rustTypeName(o.Name()))
	code := docLines(g.doc(pkgPath+"."+o.Name(), pkgPath), "///", "") +
		fmt.Sprintf("pub type %s = %s;\n", name, info.rustPath)
	m.items["1:"+o.Name()] = code
	g.rep.count("aliases")
}

// emitType: the Rust type of info and, when bound, its members.
func (g *generator) emitType(info *typeInfo) {
	if info.err != nil || info.emitted {
		return
	}
	info.emitted = true
	m := info.module
	pkgPath := info.home.Pkg().Path()
	var b, impl strings.Builder
	doc := g.doc(info.docSym(), pkgPath)
	if info.args != nil {
		doc = joinDocs(doc, fmt.Sprintf("The instance `%s%s` of the generic Go type.", info.obj.Name(), goTypeArgs(info.args, (*types.Package).Name)))
	}
	if info.home != info.obj {
		declared := info.obj.Pkg().Path()
		doc = joinDocs(doc, g.doc(declared+"."+info.obj.Name(), declared))
	}
	b.WriteString(docLines(doc, "///", ""))
	if !info.bound {
		if b.Len() > 0 {
			b.WriteString("///\n")
		}
		fmt.Fprintf(&b, "/// The Go type `%s`, without its members (not bound).\n", info.sym())
	}
	names := nameSet{}
	display := ""
	switch info.kind {
	case kindNewtype:
		g.emitNewtype(&b, info)
		if info.bound {
			// By value: the methods of T, not those of *T.
			var methods []method
			methods, display = g.emitMethods(names, info, types.NewMethodSet(info.named))
			g.writeMethods(&impl, names, methods)
		}
	default:
		g.emitHandleType(&b, info)
		if info.bound {
			ms := types.NewMethodSet(types.NewPointer(info.named))
			if info.kind == kindInterface {
				ms = types.NewMethodSet(info.named)
			}
			if info.kind == kindStruct {
				g.emitNew(&b, &impl, names, info)
			}
			var methods []method
			methods, display = g.emitMethods(names, info, ms)
			var fields strings.Builder
			if info.kind == kindStruct {
				g.emitFields(&fields, names, info)
			}
			g.writeMethods(&impl, names, methods)
			impl.WriteString(fields.String())
			g.emitErrorConversions(&b, &impl, names, info)
		}
	}
	if impl.Len() > 0 {
		fmt.Fprintf(&b, "impl %s {\n%s}\n", info.rustName, impl.String())
	}
	if display != "" {
		fmt.Fprintf(&b, "impl ::core::fmt::Display for %s {\n    fn fmt(&self, f: &mut ::core::fmt::Formatter<'_>) -> ::core::fmt::Result {\n        f.write_str(&self.%s())\n    }\n}\n", info.rustName, display)
	}
	m.items["2:"+info.rustName] = b.String()
	if info.bound {
		g.rep.count("types")
	} else {
		g.rep.count("types without members")
	}
}

func (g *generator) emitNewtype(b *strings.Builder, info *typeInfo) {
	var rsType string
	derives := []string{"Clone"}
	number := info.basic
	switch info.shape {
	case shapeSlice:
		rsType, number = "__Vec<"+basics[info.elem.Kind()].rsType+">", info.elem
	case shapeArray:
		rsType, number = fmt.Sprintf("[%s; %d]", basics[info.elem.Kind()].rsType, info.arrayLen), info.elem
		derives = append(derives, "Copy")
	default:
		if number.Kind() == types.String {
			rsType = "__String"
		} else {
			rsType = basics[number.Kind()].rsType
			derives = append(derives, "Copy")
		}
	}
	derives = append(derives, "PartialEq")
	if number.Info()&types.IsFloat == 0 {
		derives = append(derives, "Eq", "PartialOrd", "Ord", "Hash")
	} else {
		derives = append(derives, "PartialOrd")
	}
	if info.shape != shapeArray || info.arrayLen <= 32 {
		derives = append(derives, "Default")
	}
	derives = append(derives, "Debug")
	fmt.Fprintf(b, "#[derive(%s)]\n#[repr(transparent)]\npub struct %s(pub %s);\n", strings.Join(derives, ", "), info.rustName, rsType)
}

func (g *generator) emitHandleType(b *strings.Builder, info *typeInfo) {
	goType := "*" + g.prog.pkgNames[info.obj.Pkg().Path()] + "." + info.obj.Name()
	if info.args != nil {
		goType += goTypeArgs(info.args, (*types.Package).Name)
	}
	if info.kind == kindInterface {
		goType = goType[1:]
	}
	fromAny := g.export(info.cBase+"__from_any", []string{"h C.uintptr_t"}, "C.uintptr_t", g.fromAnyBody(info), []string{"h: usize"}, "usize")
	fmt.Fprintf(b, `#[derive(Clone)]
#[repr(transparent)]
pub struct %[1]s(__Handle);
impl __GoObject for %[1]s {
    fn handle(&self) -> &__Handle {
        &self.0
    }
}
impl __FromHandle for %[1]s {
    unsafe fn from_handle(handle: __Handle) -> Self {
        Self(handle)
    }
}
impl __GoType for %[1]s {
    const GO_TYPE: &'static str = %[2]s;
    fn from_any(value: &dyn __GoObject) -> __Option<Self> {
        unsafe { __rt::wrap_opt(crate::__ffi::%[3]s(value.handle().raw())) }
    }
}
impl ::core::fmt::Debug for %[1]s {
    fn fmt(&self, f: &mut ::core::fmt::Formatter<'_>) -> ::core::fmt::Result {
        f.write_str(&self.0.go_debug())
    }
}
`, info.rustName, rustString(goType), fromAny)
}

func (g *generator) fromAnyBody(info *typeInfo) string {
	if info.kind == kindInterface {
		return fmt.Sprintf("\tif v, ok := gi.Value(uintptr(h)).(%s); ok {\n\t\treturn C.uintptr_t(gi.NewHandle(v))\n\t}\n\treturn 0\n", info.goExpr)
	}
	return fmt.Sprintf("\tswitch v := gi.Value(uintptr(h)).(type) {\n\tcase *%[1]s:\n\t\treturn C.uintptr_t(gi.PtrHandle(v))\n\tcase %[1]s:\n\t\treturn C.uintptr_t(gi.MustHandle(&v))\n\t}\n\treturn 0\n", info.goExpr)
}

// exportName is a unique C symbol for name.
func (g *generator) exportName(name string) string {
	return g.exports.claim(sanitize(name))
}

// export adds a Go export (with a plain body) and its Rust declaration; it returns its name.
func (g *generator) export(name string, goParams []string, goResult, body string, rsParams []string, rsResult string) string {
	name = g.exportName(name)
	f := g.goFile()
	fmt.Fprintf(f, "\n//export %s\nfunc %s(%s)", name, name, strings.Join(goParams, ", "))
	if goResult != "" {
		f.WriteString(" " + goResult)
	}
	f.WriteString(" {\n" + body + "}\n")
	decl := fmt.Sprintf("    pub fn %s(%s)", name, strings.Join(rsParams, ", "))
	if rsResult != "" {
		decl += " -> " + rsResult
	}
	g.ffi = append(g.ffi, decl+";")
	return name
}

// emitNew: `new(T)`, and Default, for a struct with exported fields to set: a struct of
// unexported fields only is made by the functions of its package.
func (g *generator) emitNew(b, impl *strings.Builder, names nameSet, info *typeInfo) {
	settable := false
	for _, f := range g.structFields(info.named) {
		settable = settable || !g.blocked[f.name]
	}
	if !settable {
		return
	}
	name := g.export(info.cBase+"__new", nil, "C.uintptr_t", fmt.Sprintf("\treturn C.uintptr_t(gi.MustHandle(new(%s)))\n", info.goExpr), nil, "usize")
	rsName := names.claim("new")
	fmt.Fprintf(impl, "    /// A new zero value: `new(%s)` in Go.\n    pub fn %s() -> Self {\n        unsafe { __rt::wrap(crate::__ffi::%s()) }\n    }\n", info.home.Name(), rsName, name)
	fmt.Fprintf(b, "impl ::core::default::Default for %s {\n    fn default() -> Self {\n        Self::%s()\n    }\n}\n", info.rustName, rsName)
}

// emitErrorConversions: a Go error type converts into GoError, and back with errors.As.
func (g *generator) emitErrorConversions(b, impl *strings.Builder, names nameSet, info *typeInfo) {
	errType := types.Universe.Lookup("error").Type().Underlying().(*types.Interface)
	ptrErr := info.kind != kindInterface && types.Implements(types.NewPointer(info.named), errType)
	valErr := types.Implements(info.named, errType)
	if !ptrErr && !valErr {
		return
	}
	var body strings.Builder
	body.WriteString("\terr := gi.Error(uintptr(h))\n")
	if info.kind == kindInterface {
		fmt.Fprintf(&body, "\tif p := new(%s); errors.As(err, p) {\n\t\treturn C.uintptr_t(gi.NewHandle(*p))\n\t}\n", info.goExpr)
	} else {
		if ptrErr {
			fmt.Fprintf(&body, "\tif p := new(*%s); errors.As(err, p) {\n\t\treturn C.uintptr_t(gi.PtrHandle(*p))\n\t}\n", info.goExpr)
		}
		if valErr {
			fmt.Fprintf(&body, "\tif p := new(%s); errors.As(err, p) {\n\t\treturn C.uintptr_t(gi.MustHandle(p))\n\t}\n", info.goExpr)
		}
	}
	body.WriteString("\treturn 0\n")
	name := g.export(info.cBase+"__from_error", []string{"h C.uintptr_t"}, "C.uintptr_t", body.String(), []string{"h: usize"}, "usize")
	rsName := names.claim("from_error")
	fmt.Fprintf(impl, "    /// The `%s` in the chain of `err`, if any: `errors.As` in Go.\n    pub fn %s(err: &__GoError) -> __Option<Self> {\n        unsafe { __rt::wrap_opt(crate::__ffi::%s(__GoObject::handle(err).raw())) }\n    }\n", info.home.Name(), rsName, name)
	fmt.Fprintf(b, "impl ::core::convert::From<%s> for __GoError {\n    fn from(value: %s) -> Self {\n        unsafe { __rt::wrap(value.0.into_raw()) }\n    }\n}\n", info.rustName, info.rustName)
}

// field is an exported field of a struct, promoted ones included.
type field struct {
	name  string
	typ   types.Type
	owner *types.Named // the struct that declares it, for its doc
}

func (g *generator) structFields(n *types.Named) []field {
	type candidate struct {
		depth int
		owner *types.Named
	}
	candidates := map[string]candidate{}
	visited := map[*types.Named]bool{}
	var walk func(owner *types.Named, st *types.Struct, depth int)
	walk = func(owner *types.Named, st *types.Struct, depth int) {
		for i := 0; i < st.NumFields(); i++ {
			f := st.Field(i)
			if f.Exported() {
				if c, ok := candidates[f.Name()]; !ok || depth < c.depth {
					candidates[f.Name()] = candidate{depth, owner}
				}
			}
			if !f.Embedded() {
				continue
			}
			t := types.Unalias(f.Type())
			if p, ok := t.(*types.Pointer); ok {
				t = types.Unalias(p.Elem())
			}
			if named, ok := t.(*types.Named); ok && !visited[named] {
				visited[named] = true
				if s, ok := named.Underlying().(*types.Struct); ok {
					walk(named, s, depth+1)
				}
			}
		}
	}
	visited[n] = true
	walk(n, n.Underlying().(*types.Struct), 0)

	var fields []field
	for name, c := range candidates {
		obj, _, _ := types.LookupFieldOrMethod(types.NewPointer(n), true, n.Obj().Pkg(), name)
		if v, ok := obj.(*types.Var); ok && v.IsField() {
			fields = append(fields, field{name, v.Type(), c.owner})
		}
	}
	sort.Slice(fields, func(i, j int) bool { return fields[i].name < fields[j].name })
	return fields
}

func (g *generator) emitFields(impl *strings.Builder, names nameSet, info *typeInfo) {
	for _, f := range g.structFields(info.named) {
		sym := info.sym() + "." + f.name
		if g.blocked[f.name] {
			g.rep.skip(sym, "blocklisted")
			continue
		}
		doc := g.doc(f.owner.Obj().Pkg().Path()+"."+f.owner.Obj().Name()+"."+f.name, f.owner.Obj().Pkg().Path())
		self := fmt.Sprintf("x := gi.Ptr[%s](uintptr(self))", info.goExpr)
		getter, setter := rustIdent(f.name), "set_"+snakeCase(f.name)
		var getErr, setErr error
		if _, isFunc := types.Unalias(f.typ).Underlying().(*types.Signature); isFunc {
			getErr = unsupportedf("func value returned to Rust")
		} else if out, err := g.out(f.typ, posField); err != nil {
			getErr = err
		} else {
			g.emitCall(impl, names, call{
				export:  info.cBase + "__get_" + f.name,
				rsName:  getter,
				doc:     doc,
				recv:    info,
				recvGo:  self,
				goCall:  "x." + f.name,
				results: []*outConv{out},
				addr:    true,
			})
		}
		if holdsLock(f.typ) {
			setErr = unsupportedf("type %s holds a lock: a copy of it is a bug", f.typ)
		} else if in, err := g.in(f.typ, posField); err != nil {
			setErr = err
		} else {
			setDoc := fmt.Sprintf("Sets `%s`", f.name)
			if doc != "" {
				setDoc += ":\n\n" + doc
			} else {
				setDoc += "."
			}
			g.emitCall(impl, names, call{
				export:    info.cBase + "__set_" + f.name,
				rsName:    setter,
				doc:       setDoc,
				recv:      info,
				recvGo:    self,
				goAssign:  "x." + f.name,
				params:    []*inConv{in},
				paramName: []string{"value"},
			})
		}
		switch {
		case getErr != nil && setErr != nil:
			g.rep.skip(sym, getErr.Error())
		case getErr != nil:
			g.rep.skip(sym+" (get)", getErr.Error())
		case setErr != nil:
			g.rep.skip(sym+" (set)", setErr.Error())
		}
		if getErr == nil || setErr == nil {
			g.rep.count("fields")
		}
	}
}

// method is a bound method: its Rust code, and the call of its _async variant if it takes a
// context.Context.
type method struct {
	code   string
	rsName string
	async  *call
}

// emitMethods emits the exported methods of ms; it returns them, and the Rust name of
// `String() string`, if bound, for Display.
func (g *generator) emitMethods(names nameSet, info *typeInfo, ms *types.MethodSet) (methods []method, display string) {
	var sels []*types.Selection
	for i := 0; i < ms.Len(); i++ {
		if sel := ms.At(i); sel.Obj().Exported() {
			sels = append(sels, sel)
		}
	}
	sort.Slice(sels, func(i, j int) bool { return sels[i].Obj().Name() < sels[j].Obj().Name() })
	for _, sel := range sels {
		m := sel.Obj().(*types.Func)
		sym := info.sym() + "." + m.Name()
		if g.blocked[m.Name()] {
			g.rep.skip(sym, "blocklisted")
			continue
		}
		sig := sel.Type().(*types.Signature)
		docKey := ""
		if recv := m.Type().(*types.Signature).Recv(); recv != nil {
			t := types.Unalias(recv.Type())
			if p, ok := t.(*types.Pointer); ok {
				t = types.Unalias(p.Elem())
			}
			if named, ok := t.(*types.Named); ok && named.Obj().Pkg() != nil {
				docKey = named.Obj().Pkg().Path() + "." + named.Obj().Name() + "." + m.Name()
			}
		}
		if docKey == "" {
			docKey = sym
		}
		var recvGo string
		switch info.kind {
		case kindInterface:
			recvGo = fmt.Sprintf("x := gi.Iface[%s](uintptr(self))", info.goExpr)
		case kindNewtype:
			// emitCall converts the value.
		default:
			recvGo = fmt.Sprintf("x := gi.Ptr[%s](uintptr(self))", info.goExpr)
		}
		rsName := rustIdent(m.Name())
		if traitMethods[rsName] {
			rsName = "go_" + rsName
		}
		c, err := g.signature(sig, call{
			export: info.cBase + "__" + m.Name(),
			goName: m.Name(),
			rsName: rsName,
			doc:    g.doc(docKey, m.Pkg().Path()),
			recv:   info,
			recvGo: recvGo,
			goCall: "x." + m.Name(),
		})
		if err != nil {
			g.rep.skip(sym, err.Error())
			continue
		}
		var b strings.Builder
		name := g.emitCall(&b, names, c)
		meth := method{code: b.String(), rsName: name}
		if c.ctx >= 0 {
			meth.async = &c
		}
		methods = append(methods, meth)
		if m.Name() == "String" && sig.Params().Len() == 0 && sig.Results().Len() == 1 &&
			types.Identical(sig.Results().At(0).Type(), types.Typ[types.String]) {
			display = name
		}
		g.rep.count("methods")
	}
	return methods, display
}

// writeMethods writes the methods into the impl of their type, each followed by its _async
// variant: named once the other members of the type are, so they keep their names.
func (g *generator) writeMethods(impl *strings.Builder, names nameSet, methods []method) {
	for _, m := range methods {
		impl.WriteString(m.code)
		if m.async != nil {
			g.emitAsync(impl, names, *m.async, m.rsName)
		}
	}
}

func (g *generator) emitFunc(f *types.Func) {
	pkgPath := f.Pkg().Path()
	sym := pkgPath + "." + f.Name()
	sig := f.Type().(*types.Signature)
	if sig.TypeParams().Len() > 0 {
		g.generics = append(g.generics, f)
		return
	}
	c, err := g.signature(sig, call{
		export: g.prefix + "__" + g.cPkg(pkgPath) + f.Name(),
		goName: f.Name(),
		rsName: rustIdent(f.Name()),
		doc:    g.doc(sym, pkgPath),
		goCall: g.alias(pkgPath) + "." + f.Name(),
		free:   true,
	})
	if err != nil {
		g.rep.skip(sym, err.Error())
		return
	}
	g.emitFuncCall(g.module(pkgPath), "3:"+f.Name(), c)
	g.rep.count("functions")
}

// emitFuncCall emits a function of a package as the item key of its module, and later its _async
// variant if it takes a context.Context.
func (g *generator) emitFuncCall(m *rustModule, key string, c call) {
	var b strings.Builder
	name := g.emitCall(&b, m.values, c)
	m.items[key] = b.String()
	if c.ctx < 0 {
		return
	}
	file := g.cur
	g.asyncFuncs = append(g.asyncFuncs, func() {
		g.cur = file
		var b strings.Builder
		g.emitAsync(&b, m.values, c, name)
		m.items[key] += b.String()
	})
}

// signature converts the parameters and results of sig into the call c.
func (g *generator) signature(sig *types.Signature, c call) (call, error) {
	if sig.TypeParams().Len() > 0 {
		return c, unsupportedf("generic function")
	}
	params := sig.Params()
	usedNames := nameSet{"self": true}
	c.ctx = -1
	for i := 0; i < params.Len(); i++ {
		p := params.At(i)
		t := p.Type()
		if sig.Variadic() && i == params.Len()-1 {
			c.variadic = true
		}
		if holdsLock(t) {
			return c, fmt.Errorf("parameter %s: %w", p.Name(), unsupportedf("type %s holds a lock: passed by value, a copy", t))
		}
		in, err := g.in(t, posParam)
		if err != nil {
			return c, fmt.Errorf("parameter %s: %w", p.Name(), err)
		}
		if c.ctx < 0 && isContext(t) {
			c.ctx = i
		}
		name := rustIdent(p.Name())
		if p.Name() == "" || p.Name() == "_" {
			name = fmt.Sprintf("arg%d", i)
		}
		c.params = append(c.params, in)
		c.paramName = append(c.paramName, usedNames.claim(name))
	}
	results := sig.Results()
	n := results.Len()
	if n > 0 && isError(results.At(n-1).Type()) {
		c.hasErr = true
		n--
	}
	for i := 0; i < n; i++ {
		// Next to an error, results are values (Go returns a nil pointer with an error only), as
		// is the result of a constructor (New...); a nil pointer still gets a handle, which panics
		// in Go once used.
		pos := posResult
		if c.hasErr || (n == 1 && strings.HasPrefix(c.goName, "New")) {
			pos = posErrPair
		}
		out, err := g.out(results.At(i).Type(), pos)
		if err != nil {
			return c, fmt.Errorf("result %d: %w", i, err)
		}
		c.results = append(c.results, out)
	}
	return c, nil
}

// call is one exported function and the Rust function that calls it.
type call struct {
	export    string
	goName    string // of the Go function or method
	rsName    string
	doc       string
	recv      *typeInfo // nil for a function of a package
	recvGo    string    // Go statement binding the receiver to x
	goCall    string    // the Go function, called with the parameters
	goAssign  string    // instead of goCall: the lvalue to assign the parameter to (a field)
	params    []*inConv
	paramName []string
	variadic  bool
	results   []*outConv
	hasErr    bool
	addr      bool // the result of goCall is addressable (a field)
	free      bool // a function of a package, not a method
	ctx       int  // the index of the first context.Context parameter, -1 for none
}

// callIns are the receiver and the parameters of a call: the C parameters of its export, the Go
// statements that convert them (to x and v<i>), and the Rust parameters and C arguments.
type callIns struct {
	goParams, rsFfiParams []string
	goBody                string
	goArgs                []string // of the Go call: v<i>
	selfArg               string   // self or &self, of a method
	rsParams, generics    []string
	rsPre, rsArgs         []string
}

func (g *generator) callIns(c *call) callIns {
	var ins callIns
	var body strings.Builder
	if c.recv != nil {
		recvGo := c.recvGo
		if c.recv.kind == kindNewtype {
			in, _ := g.in(c.recv.named, posParam)
			cnames := make([]string, len(in.params))
			for i, p := range in.params {
				cnames[i] = "self" + p.suffix
				ins.goParams = append(ins.goParams, cnames[i]+" "+p.goC)
				ins.rsFfiParams = append(ins.rsFfiParams, "self_"+p.suffix+": "+p.rsFfi)
			}
			recvGo = "x := " + in.goValue(cnames)
			_, args := in.rsArgs("self")
			ins.rsArgs = append(ins.rsArgs, args...)
			ins.selfArg = "self"
			if c.recv.shape != shapeBasic || c.recv.basic.Kind() == types.String {
				ins.selfArg = "&self"
			}
		} else {
			ins.goParams = append(ins.goParams, "self C.uintptr_t")
			ins.rsFfiParams = append(ins.rsFfiParams, "self_: usize")
			ins.rsArgs = append(ins.rsArgs, "self.0.raw()")
			ins.selfArg = "&self"
		}
		fmt.Fprintf(&body, "\t%s\n", recvGo)
	}

	for i, in := range c.params {
		pname := c.paramName[i]
		cnames := make([]string, len(in.params))
		for j, p := range in.params {
			cnames[j] = fmt.Sprintf("a%d%s", i, p.suffix)
			ins.goParams = append(ins.goParams, cnames[j]+" "+p.goC)
			ins.rsFfiParams = append(ins.rsFfiParams, fmt.Sprintf("a%d%s: %s", i, p.suffix, p.rsFfi))
		}
		fmt.Fprintf(&body, "\tv%d := %s\n", i, in.goValue(cnames))
		arg := fmt.Sprintf("v%d", i)
		if c.variadic && i == len(c.params)-1 {
			arg += "..."
		}
		ins.goArgs = append(ins.goArgs, arg)
		rsType := in.rsType
		if in.callback != nil {
			gname := fmt.Sprintf("F%d", len(ins.generics))
			ins.generics = append(ins.generics, gname+": "+in.callback.rsBound())
			rsType = gname
			ins.rsArgs = append(ins.rsArgs,
				fmt.Sprintf("crate::__callbacks::%s::<%s> as *const () as usize", in.callback.rsName, gname),
				fmt.Sprintf("__rt::callback_data(%s)", pname),
				fmt.Sprintf("__rt::drop_callback::<%s> as *const () as usize", gname))
		} else {
			p, args := in.rsArgs(pname)
			ins.rsPre = append(ins.rsPre, p...)
			ins.rsArgs = append(ins.rsArgs, args...)
		}
		ins.rsParams = append(ins.rsParams, pname+": "+rsType)
	}
	ins.goBody = body.String()
	return ins
}

// callOuts are the results of a call: the C out-parameters of its export (e, of the error, last),
// the Go statements that store the results (r<i>, and err) into them, and the Rust locals they
// are read from, and the Rust result.
type callOuts struct {
	goParams, goNames, rsFfiParams []string
	goStore                        string
	rsLocals, rsArgs               []string
	rsResult, rsValue              string
}

func (g *generator) callOuts(c *call) callOuts {
	var outs callOuts
	var store strings.Builder
	if c.hasErr {
		store.WriteString("\tif err != nil {\n\t\t*e = C.uintptr_t(gi.MustHandle(err))\n\t\treturn gi.StatusError\n\t}\n")
	}
	var rsValues, rsTypes []string
	for i, out := range c.results {
		dst := make([]string, len(out.params))
		locals := make([]string, len(out.params))
		for j, p := range out.params {
			name := fmt.Sprintf("o%d%s", i, p.suffix)
			outs.goParams = append(outs.goParams, name+" *"+p.goC)
			outs.goNames = append(outs.goNames, name)
			outs.rsFfiParams = append(outs.rsFfiParams, fmt.Sprintf("%s: *mut %s", name, p.rsFfi))
			outs.rsLocals = append(outs.rsLocals, fmt.Sprintf("let mut __%s: %s = %s;", name, p.rsFfi, out.rsInit[j]))
			outs.rsArgs = append(outs.rsArgs, "&mut __"+name)
			dst[j] = "*" + name
			locals[j] = "__" + name
		}
		value := fmt.Sprintf("r%d", i)
		if c.addr {
			value = c.goCall
		}
		fmt.Fprintf(&store, "\t%s\n", out.goStore(value, dst))
		rsValues = append(rsValues, "unsafe { "+out.rsValue(locals)+" }")
		rsTypes = append(rsTypes, out.rsType)
	}
	store.WriteString("\treturn gi.StatusOK\n")
	outs.goStore = store.String()
	outs.goParams = append(outs.goParams, "e *C.uintptr_t")
	outs.goNames = append(outs.goNames, "e")
	outs.rsFfiParams = append(outs.rsFfiParams, "e: *mut usize")
	outs.rsArgs = append(outs.rsArgs, "&mut __e")

	value := strings.Join(rsValues, ", ")
	switch len(rsTypes) {
	case 0:
		outs.rsResult, value = "()", "()"
	case 1:
		outs.rsResult = rsTypes[0]
	default:
		outs.rsResult, value = "("+strings.Join(rsTypes, ", ")+")", "("+value+")"
	}
	if c.hasErr {
		outs.rsResult, value = "__Result<"+outs.rsResult+", __GoError>", "__Ok("+value+")"
	}
	outs.rsValue = value
	return outs
}

// goCallStmt is the Go statement of the call of c with args: r<i> (and err) are its results.
func goCallStmt(c *call, args []string) string {
	var lhs []string
	for i := range c.results {
		lhs = append(lhs, fmt.Sprintf("r%d", i))
	}
	if c.hasErr {
		lhs = append(lhs, "err")
	}
	callExpr := fmt.Sprintf("%s(%s)", c.goCall, strings.Join(args, ", "))
	if len(lhs) == 0 {
		return "\t" + callExpr + "\n"
	}
	return fmt.Sprintf("\t%s := %s\n", strings.Join(lhs, ", "), callExpr)
}

// rsFnStart writes the doc and the signature of a Rust function, up to its opening brace; it
// returns the indentation of its body.
func rsFnStart(b *strings.Builder, c *call, ins *callIns, name, result string) string {
	indent := "    "
	if c.free {
		indent = ""
	}
	b.WriteString(docLines(c.doc, "///", indent))
	params := ins.rsParams
	if ins.selfArg != "" {
		params = append([]string{ins.selfArg}, params...)
	}
	generics := ""
	if len(ins.generics) > 0 {
		generics = "<" + strings.Join(ins.generics, ", ") + ">"
	}
	fmt.Fprintf(b, "%spub fn %s%s(%s)", indent, name, generics, strings.Join(params, ", "))
	if result != "()" {
		fmt.Fprintf(b, " -> %s", result)
	}
	b.WriteString(" {\n")
	return indent + "    "
}

// rsTake writes the Rust statements that check the status of the call of an export and convert
// its results: the value of the block they end.
func rsTake(b *strings.Builder, inner string, c *call, outs *callOuts) {
	if c.hasErr {
		fmt.Fprintf(b, "%s__rt::status(__s, __e)?;\n", inner)
	} else {
		fmt.Fprintf(b, "%s__rt::check(__s, __e);\n", inner)
	}
	if outs.rsValue != "()" || c.hasErr {
		fmt.Fprintf(b, "%s%s\n", inner, outs.rsValue)
	}
}

// emitCall emits the export of c and the Rust function that calls it; it returns the name of
// the Rust function.
func (g *generator) emitCall(b *strings.Builder, names nameSet, c call) string {
	c.export = g.exportName(c.export)
	ins, outs := g.callIns(&c), g.callOuts(&c)

	body := ins.goBody
	switch {
	case c.goAssign != "":
		body += fmt.Sprintf("\t%s = v0\n", c.goAssign)
	case c.addr:
		// A field: stored from its lvalue.
	default:
		body += goCallStmt(&c, ins.goArgs)
	}
	f := g.goFile()
	fmt.Fprintf(f, "\n//export %s\nfunc %s(%s) (status C.int32_t) {\n\tdefer recoverPanic(&status, e)\n%s%s}\n",
		c.export, c.export, strings.Join(append(ins.goParams, outs.goParams...), ", "), body, outs.goStore)
	g.ffi = append(g.ffi, fmt.Sprintf("    pub fn %s(%s) -> i32;", c.export, strings.Join(append(ins.rsFfiParams, outs.rsFfiParams...), ", ")))

	name := names.claim(c.rsName)
	inner := rsFnStart(b, &c, &ins, name, outs.rsResult)
	for _, p := range ins.rsPre {
		fmt.Fprintf(b, "%s%s\n", inner, p)
	}
	for _, l := range outs.rsLocals {
		fmt.Fprintf(b, "%s%s\n", inner, l)
	}
	fmt.Fprintf(b, "%slet mut __e: usize = 0;\n", inner)
	fmt.Fprintf(b, "%slet __s = unsafe { crate::__ffi::%s(%s) };\n", inner, c.export, strings.Join(append(ins.rsArgs, outs.rsArgs...), ", "))
	rsTake(b, inner, &c, &outs)
	fmt.Fprintf(b, "%s}\n", inner[:len(inner)-4])
	return name
}

// emitAsync emits the _async variant of the call c, which takes a context.Context, after its
// function syncName: an export that starts the call in a goroutine (gi.StartOp) with a context
// derived from that one, which Rust cancels by dropping the future, and keeps the function that
// stores its results; an export that calls that function (gi.TakeOp) once the goroutine is done;
// and the Rust function that returns the GoFuture of the results.
func (g *generator) emitAsync(b *strings.Builder, names nameSet, c call, syncName string) {
	start, take := g.exportName(c.export+"__start"), g.exportName(c.export+"__take")
	ins, outs := g.callIns(&c), g.callOuts(&c)

	args := append([]string(nil), ins.goArgs...)
	args[c.ctx] = "ctx"
	storeType := "func(" + strings.Join(outs.goParams, ", ") + ") C.int32_t"
	f := g.goFile()
	fmt.Fprintf(f, "\n//export %s\nfunc %s(%s) (status C.int32_t) {\n\tdefer recoverPanic(&status, e)\n%s",
		start, start, strings.Join(append(ins.goParams, "wake C.uintptr_t", "data C.uintptr_t", "op *C.uintptr_t", "e *C.uintptr_t"), ", "), ins.goBody)
	fmt.Fprintf(f, "\t*op = C.uintptr_t(gi.StartOp(v%d, uintptr(wake), uintptr(data), func(ctx %s.Context) %s {\n%s\treturn %s {\n%s}\n}))\n\treturn gi.StatusOK\n}\n",
		c.ctx, g.alias("context"), storeType, goCallStmt(&c, args), storeType, outs.goStore)
	fmt.Fprintf(f, "\n//export %s\nfunc %s(%s) (status C.int32_t) {\n\tdefer recoverPanic(&status, e)\n\treturn gi.TakeOp[%s](uintptr(op))(%s)\n}\n",
		take, take, strings.Join(append([]string{"op C.uintptr_t"}, outs.goParams...), ", "), storeType, strings.Join(outs.goNames, ", "))
	g.ffi = append(g.ffi,
		fmt.Sprintf("    pub fn %s(%s) -> i32;", start, strings.Join(append(ins.rsFfiParams, "wake: usize", "data: usize", "op: *mut usize", "e: *mut usize"), ", ")),
		fmt.Sprintf("    pub fn %s(%s) -> i32;", take, strings.Join(append([]string{"op: usize"}, outs.rsFfiParams...), ", ")))

	link := "Self::" + syncName
	if c.free {
		link = "fn@" + syncName
	}
	c.doc = fmt.Sprintf("Asynchronous [`%s`](%s): Go runs it in a goroutine.\n\nDropping the future cancels the context of the call, derived from `%s`.", syncName, link, c.paramName[c.ctx])
	name := names.claim(c.rsName + "_async")
	inner := rsFnStart(b, &c, &ins, name, "__GoFuture<"+outs.rsResult+">")
	for _, p := range ins.rsPre {
		fmt.Fprintf(b, "%s%s\n", inner, p)
	}
	fmt.Fprintf(b, "%slet __start = |__wake: usize, __data: usize, __op: &mut usize, __e: &mut usize| unsafe { crate::__ffi::%s(%s) };\n",
		inner, start, strings.Join(append(ins.rsArgs, "__wake", "__data", "__op", "__e"), ", "))
	takeResult := ""
	if outs.rsResult != "()" {
		takeResult = " -> " + outs.rsResult
	}
	fmt.Fprintf(b, "%slet __take = |__op: usize|%s {\n", inner, takeResult)
	body := inner + "    "
	for _, l := range outs.rsLocals {
		fmt.Fprintf(b, "%s%s\n", body, l)
	}
	fmt.Fprintf(b, "%slet mut __e: usize = 0;\n", body)
	fmt.Fprintf(b, "%slet __s = unsafe { crate::__ffi::%s(%s) };\n", body, take, strings.Join(append([]string{"__op"}, outs.rsArgs...), ", "))
	rsTake(b, body, &c, &outs)
	fmt.Fprintf(b, "%s};\n", inner)
	fmt.Fprintf(b, "%sunsafe { __GoFuture::__start(__start, __take) }\n", inner)
	fmt.Fprintf(b, "%s}\n", inner[:len(inner)-4])
	g.rep.count("async variants")
}

func (g *generator) emitConst(c *types.Const) {
	pkgPath := c.Pkg().Path()
	sym := pkgPath + "." + c.Name()
	rsType, literal, err := g.constValue(c.Type(), c.Val())
	if err != nil {
		g.rep.skip(sym, err.Error())
		return
	}
	m := g.module(pkgPath)
	name := m.values.claim(escapeKeyword(screamingCase(c.Name())))
	code := docLines(g.doc(sym, pkgPath), "///", "") + fmt.Sprintf("pub const %s: %s = %s;\n", name, rsType, literal)
	m.items["0:"+c.Name()] = code
	g.rep.count("constants")
}

func (g *generator) constValue(t types.Type, v constant.Value) (string, string, error) {
	t = types.Unalias(t)
	if isDuration(t) {
		ns, ok := constant.Int64Val(v)
		if !ok || ns < 0 {
			return "", "", unsupportedf("negative or huge duration constant")
		}
		return "__Duration", fmt.Sprintf("__Duration::from_nanos(%d)", ns), nil
	}
	var nt *typeInfo
	if named, ok := t.(*types.Named); ok {
		info, err := g.typeInfo(named)
		if err != nil {
			return "", "", err
		}
		if info.kind != kindNewtype {
			return "", "", unsupportedf("constant of type %s", t)
		}
		nt = info
	}
	b, ok := t.Underlying().(*types.Basic)
	if !ok {
		return "", "", unsupportedf("constant of type %s", t)
	}
	var rsType, literal string
	switch {
	case b.Info()&types.IsBoolean != 0:
		rsType, literal = "bool", strconv.FormatBool(constant.BoolVal(v))
	case b.Info()&types.IsString != 0:
		rsType, literal = "&str", rustString(constant.StringVal(v))
		if nt != nil {
			// A String newtype cannot be a constant: its value.
			return rsType, literal, nil
		}
	case b.Info()&types.IsInteger != 0:
		rsType = "i64"
		if info, ok := basics[b.Kind()]; ok {
			rsType = info.rsType
		}
		if i, exact := constant.Int64Val(v); exact && (rsType[0] == 'i' || i >= 0) {
			literal = strconv.FormatInt(i, 10)
		} else if u, exact := constant.Uint64Val(v); exact && rsType[0] != 'i' || exact && b.Kind() == types.UntypedInt {
			literal = strconv.FormatUint(u, 10)
			if b.Kind() == types.UntypedInt {
				rsType = "u64"
			}
		} else {
			return "", "", unsupportedf("integer constant out of range")
		}
		if b.Kind() == types.UntypedRune {
			rsType = "i32"
		}
	case b.Info()&types.IsFloat != 0:
		rsType = "f64"
		if b.Kind() == types.Float32 {
			rsType = "f32"
		}
		f, _ := constant.Float64Val(v)
		literal = strconv.FormatFloat(f, 'g', -1, 64) + "_" + rsType
	default:
		return "", "", unsupportedf("constant of type %s", t)
	}
	if nt != nil {
		return nt.rustPath, nt.rustPath + "(" + literal + ")", nil
	}
	return rsType, literal, nil
}

// emitVar: a function that returns the value of a package variable.
func (g *generator) emitVar(v *types.Var) {
	pkgPath := v.Pkg().Path()
	sym := pkgPath + "." + v.Name()
	var out *outConv
	var err error
	if isError(v.Type()) {
		out = g.handleOut("__GoError", "gi.MustHandle(%s)", false)
	} else {
		out, err = g.out(v.Type(), posResult)
	}
	if err != nil {
		g.rep.skip(sym, err.Error())
		return
	}
	m := g.module(pkgPath)
	doc := g.doc(sym, pkgPath)
	if doc != "" {
		doc += "\n\n"
	}
	doc += fmt.Sprintf("The value of the variable `%s` of Go.", v.Name())
	var b strings.Builder
	g.emitCall(&b, m.values, call{
		export:  g.prefix + "__" + g.cPkg(pkgPath) + "var_" + v.Name(),
		rsName:  rustIdent(v.Name()),
		doc:     doc,
		goCall:  g.alias(pkgPath) + "." + v.Name(),
		results: []*outConv{out},
		addr:    true,
		free:    true,
	})
	m.items["4:"+v.Name()] = b.String()
	g.rep.count("variables")
}

// goPackageName is the name of the package of the shim: the name of its directory.
func (g *generator) goPackageName() string {
	return strings.ToLower(sanitize(filepath.Base(g.opts.goOut)))
}

// sortedKeys of a map with string keys.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
