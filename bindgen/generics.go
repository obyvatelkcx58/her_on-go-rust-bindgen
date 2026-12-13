package bindgen

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"sort"
	"strconv"
	"strings"
)

// Generic Go code is bound per instance, as Rust code of its own: the instances of generic types
// the API uses (codec.Codec[float32], the result of codec.NewFloat32Codec, is the Rust type
// codec::CodecFloat32), and the instances -instantiate names, of generic functions as well
// (codec.ReadFromClient[float32] is codec::read_from_client_float32).

// instanceSuffix is the part of the Rust names of an instance its type arguments make, e.g.
// Float32 of Codec[float32]: CodecFloat32.
func instanceSuffix(args []types.Type) string {
	var b strings.Builder
	for _, t := range args {
		b.WriteString(typeArgName(t))
	}
	return b.String()
}

// typeList is the slice of a *types.TypeList.
func typeList(l *types.TypeList) []types.Type {
	ts := make([]types.Type, l.Len())
	for i := range ts {
		ts[i] = l.At(i)
	}
	return ts
}

func typeArgName(t types.Type) string {
	switch x := types.Unalias(t).(type) {
	case *types.Basic:
		// byte and rune are uint8 and int32: one name for identical instances.
		return upperFirst(types.Typ[x.Kind()].Name())
	case *types.Named:
		name := upperFirst(x.Obj().Name())
		return name + instanceSuffix(typeList(x.TypeArgs()))
	case *types.Pointer:
		return "Ptr" + typeArgName(x.Elem())
	case *types.Slice:
		if b, ok := types.Unalias(x.Elem()).(*types.Basic); ok && b.Kind() == types.Uint8 {
			return "Bytes"
		}
		return "Slice" + typeArgName(x.Elem())
	case *types.Array:
		return fmt.Sprintf("Array%d%s", x.Len(), typeArgName(x.Elem()))
	case *types.Map:
		return "Map" + typeArgName(x.Key()) + typeArgName(x.Elem())
	case *types.Chan:
		return "Chan" + typeArgName(x.Elem())
	case *types.Interface:
		return "Any"
	case *types.Struct:
		if x.NumFields() == 0 {
			// struct{}: () in Rust.
			return "Unit"
		}
	}
	return "Type"
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// typeArgsErr: the shim can write the type arguments (it names every type in them).
func (g *generator) typeArgsErr(args []types.Type) error {
	for _, t := range args {
		if err := g.writableErr(t); err != nil {
			return err
		}
	}
	return nil
}

func (g *generator) writableErr(t types.Type) error {
	switch x := types.Unalias(t).(type) {
	case *types.TypeParam:
		return unsupportedf("type parameter %s", x)
	case *types.Named:
		if obj := x.Obj(); obj.Pkg() != nil && !g.nameable(obj) && g.publicAliases[obj] == nil {
			return unsupportedf("type argument %s the shim cannot name", x)
		}
		return g.typeArgsErr(typeList(x.TypeArgs()))
	case *types.Pointer:
		return g.writableErr(x.Elem())
	case *types.Slice:
		return g.writableErr(x.Elem())
	case *types.Array:
		return g.writableErr(x.Elem())
	case *types.Chan:
		return g.writableErr(x.Elem())
	case *types.Map:
		if err := g.writableErr(x.Key()); err != nil {
			return err
		}
		return g.writableErr(x.Elem())
	case *types.Interface:
		if !x.Empty() {
			return unsupportedf("type argument %s", x)
		}
	case *types.Struct, *types.Signature:
		return unsupportedf("type argument %s", x)
	}
	return nil
}

// instance is the typeInfo of an instance of a generic type, if there is one already: identical
// instances (Codec[byte] and Codec[uint8]) are one.
func (g *generator) instance(n *types.Named) *typeInfo {
	for _, info := range g.instances {
		if types.Identical(info.named, n) {
			return info
		}
	}
	return nil
}

// goTypeArgs are the type arguments in Go syntax, qualified by package path (for the report) or
// by package name (for docs).
func goTypeArgs(args []types.Type, qualify types.Qualifier) string {
	parts := make([]string, len(args))
	for i, t := range args {
		parts[i] = types.TypeString(t, qualify)
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// instantiation is an -instantiate value: pkg.Name[T1, T2], and the Rust name to bind it as.
type instantiation struct {
	spec   string
	pkg    string // as -package: relative to the module root ("" is the root), or an import path
	name   string
	args   []ast.Expr
	rsName string
}

func parseInstantiation(spec string) (*instantiation, error) {
	inst := &instantiation{spec: spec}
	text := spec
	if i := strings.LastIndex(text, "="); i > 0 && !strings.Contains(text[i:], "]") {
		text, inst.rsName = strings.TrimSpace(text[:i]), strings.TrimSpace(text[i+1:])
	}
	open := strings.Index(text, "[")
	if open < 0 || !strings.HasSuffix(text, "]") {
		return nil, fmt.Errorf("-instantiate %s: not <package>.<Name>[<type arguments>]", spec)
	}
	base := text[:open]
	if dot := strings.LastIndex(base, "."); dot >= 0 {
		inst.pkg, inst.name = strings.TrimPrefix(base[:dot], "./"), base[dot+1:]
	} else {
		inst.name = base
	}
	if inst.pkg == "." {
		inst.pkg = ""
	}
	expr, err := parser.ParseExpr("_" + text[open:])
	if err != nil {
		return nil, fmt.Errorf("-instantiate %s: %v", spec, err)
	}
	switch x := expr.(type) {
	case *ast.IndexExpr:
		inst.args = []ast.Expr{x.Index}
	case *ast.IndexListExpr:
		inst.args = x.Indices
	default:
		return nil, fmt.Errorf("-instantiate %s: not <package>.<Name>[<type arguments>]", spec)
	}
	if !token.IsIdentifier(inst.name) || (inst.rsName != "" && !token.IsIdentifier(inst.rsName)) {
		return nil, fmt.Errorf("-instantiate %s: not <package>.<Name>[<type arguments>][=<Rust name>]", spec)
	}
	return inst, nil
}

// instantiate binds the -instantiate instances.
func (g *generator) instantiate() error {
	for _, spec := range g.opts.instantiate {
		inst, err := parseInstantiation(spec)
		if err != nil {
			return err
		}
		pkg := g.boundPackage(inst.pkg)
		if pkg == nil {
			return fmt.Errorf("-instantiate %s: %s is no package bound (-package, -ext)", spec, inst.pkg)
		}
		obj := pkg.Scope().Lookup(inst.name)
		if obj == nil || !obj.Exported() {
			return fmt.Errorf("-instantiate %s: no exported %s in %s", spec, inst.name, pkg.Path())
		}
		targs := make([]types.Type, len(inst.args))
		for i, e := range inst.args {
			if targs[i], err = g.resolveType(e, pkg); err != nil {
				return fmt.Errorf("-instantiate %s: %v", spec, err)
			}
		}
		instance, err := types.Instantiate(g.typesContext, obj.Type(), targs, true)
		if err != nil {
			return fmt.Errorf("-instantiate %s: %v", spec, err)
		}
		g.cur = g.fileName(pkg.Path())
		switch x := instance.(type) {
		case *types.Signature:
			g.instantiated[obj] = true
			g.emitFuncInstance(obj.(*types.Func), x, targs, inst.rsName)
		case *types.Named:
			info, err := g.typeInfo(x)
			if err != nil {
				return fmt.Errorf("-instantiate %s: %v", spec, err)
			}
			if inst.rsName != "" && !info.emitted {
				g.rename(info, inst.rsName)
			}
		}
	}
	return nil
}

// boundPackage finds a bound package as -package names it, or by its import path.
func (g *generator) boundPackage(name string) *types.Package {
	for _, pkg := range g.prog.bound() {
		if rel, ok := g.prog.relPath(pkg.Path()); (ok && rel == name) || pkg.Path() == name {
			return pkg
		}
	}
	return nil
}

// rename gives an instance the Rust name -instantiate asks for.
func (g *generator) rename(info *typeInfo, name string) {
	delete(info.module.types, info.rustName)
	delete(info.module.values, info.rustName)
	info.rustName = info.module.claimType(name)
	info.rustPath = info.module.path + "::" + info.rustName
}

// resolveType is the type of a type argument of -instantiate, in the scope of the package pkg: a
// predeclared type, a type of pkg, or pkgname.Type of a package that pkg imports or that is bound.
func (g *generator) resolveType(e ast.Expr, pkg *types.Package) (types.Type, error) {
	switch x := e.(type) {
	case *ast.Ident:
		for _, scope := range []*types.Scope{pkg.Scope(), types.Universe} {
			if tn, ok := scope.Lookup(x.Name).(*types.TypeName); ok {
				return tn.Type(), nil
			}
		}
		return nil, fmt.Errorf("no type %s in %s", x.Name, pkg.Path())
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		if !ok {
			break
		}
		for _, p := range g.packagesNamed(id.Name, pkg) {
			if tn, ok := p.Scope().Lookup(x.Sel.Name).(*types.TypeName); ok {
				return tn.Type(), nil
			}
		}
		return nil, fmt.Errorf("no type %s.%s: a package %s imports, or a bound one", id.Name, x.Sel.Name, pkg.Path())
	case *ast.StarExpr:
		elem, err := g.resolveType(x.X, pkg)
		if err != nil {
			return nil, err
		}
		return types.NewPointer(elem), nil
	case *ast.ArrayType:
		elem, err := g.resolveType(x.Elt, pkg)
		if err != nil {
			return nil, err
		}
		if x.Len == nil {
			return types.NewSlice(elem), nil
		}
		if lit, ok := x.Len.(*ast.BasicLit); ok && lit.Kind == token.INT {
			if n, err := strconv.ParseInt(lit.Value, 0, 64); err == nil {
				return types.NewArray(elem, n), nil
			}
		}
	case *ast.MapType:
		key, err := g.resolveType(x.Key, pkg)
		if err != nil {
			return nil, err
		}
		elem, err := g.resolveType(x.Value, pkg)
		if err != nil {
			return nil, err
		}
		return types.NewMap(key, elem), nil
	case *ast.ChanType:
		elem, err := g.resolveType(x.Value, pkg)
		if err != nil {
			return nil, err
		}
		dir := types.SendRecv
		switch x.Dir {
		case ast.SEND:
			dir = types.SendOnly
		case ast.RECV:
			dir = types.RecvOnly
		}
		return types.NewChan(dir, elem), nil
	case *ast.InterfaceType:
		if x.Methods == nil || len(x.Methods.List) == 0 {
			return types.Universe.Lookup("any").Type(), nil
		}
	case *ast.IndexExpr, *ast.IndexListExpr:
		generic, indices := x, []ast.Expr(nil)
		if ix, ok := x.(*ast.IndexExpr); ok {
			generic, indices = ix.X, []ast.Expr{ix.Index}
		} else {
			ix := x.(*ast.IndexListExpr)
			generic, indices = ix.X, ix.Indices
		}
		origin, err := g.resolveType(generic, pkg)
		if err != nil {
			return nil, err
		}
		targs := make([]types.Type, len(indices))
		for i, index := range indices {
			if targs[i], err = g.resolveType(index, pkg); err != nil {
				return nil, err
			}
		}
		return types.Instantiate(g.typesContext, origin, targs, true)
	}
	return nil, fmt.Errorf("type argument %s: only named, pointer, slice, array, map, channel and instance types", types.ExprString(e))
}

// packagesNamed are the packages of that name the type arguments of an instance in pkg can use:
// those pkg imports, then the bound ones.
func (g *generator) packagesNamed(name string, pkg *types.Package) []*types.Package {
	var found []*types.Package
	imports := append([]*types.Package(nil), pkg.Imports()...)
	sort.Slice(imports, func(i, j int) bool { return imports[i].Path() < imports[j].Path() })
	for _, p := range append(imports, g.prog.bound()...) {
		if p.Name() == name {
			found = append(found, p)
		}
	}
	return found
}

// emitFuncInstance binds an instance of a generic function, e.g. ReadFromClient[float32] as
// read_from_client_float32.
func (g *generator) emitFuncInstance(f *types.Func, sig *types.Signature, args []types.Type, rsName string) {
	pkgPath := f.Pkg().Path()
	sym := pkgPath + "." + f.Name() + goTypeArgs(args, (*types.Package).Path)
	if err := g.typeArgsErr(args); err != nil {
		g.rep.skip(sym, err.Error())
		return
	}
	suffix := instanceSuffix(args)
	if rsName == "" {
		rsName = rustIdent(f.Name() + suffix)
	}
	goArgs := make([]string, len(args))
	for i, t := range args {
		goArgs[i] = g.goType(t)
	}
	doc := joinDocs(g.doc(pkgPath+"."+f.Name(), pkgPath), fmt.Sprintf("The instance `%s%s` of the generic Go function.", f.Name(), goTypeArgs(args, (*types.Package).Name)))
	c, err := g.signature(sig, call{
		export: g.prefix + "__" + g.cPkg(pkgPath) + f.Name() + "_" + suffix,
		goName: f.Name(),
		rsName: rsName,
		doc:    doc,
		goCall: g.alias(pkgPath) + "." + f.Name() + "[" + strings.Join(goArgs, ", ") + "]",
		free:   true,
	})
	if err != nil {
		g.rep.skip(sym, err.Error())
		return
	}
	g.emitFuncCall(g.module(pkgPath), "3:"+f.Name()+"["+suffix, c)
	g.rep.count("function instances")
}
