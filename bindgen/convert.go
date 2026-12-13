package bindgen

import (
	"errors"
	"fmt"
	"go/types"
	"strings"
)

// A Go value crosses the C ABI as one or more C values, with a conversion on each side. An
// inConv takes a Rust value to Go (a parameter of a Go function, a field to set, the result of a
// Rust callback); an outConv takes a Go value to Rust (a result, a field to get, a parameter of a
// Rust callback). Out-values are written to out-parameters (or, for a callback, C locals).

// cParam is one C value: its type in the Go shim and in the Rust declaration.
type cParam struct {
	suffix string // of the parameter name
	goC    string // e.g. C.uintptr_t, unsafe.Pointer
	rsFfi  string // e.g. usize, *const u8
}

type inConv struct {
	params []cParam
	// goValue is the Go expression of the value, from the C parameter names.
	goValue func(c []string) string
	// rsType is the Rust parameter type. For a callback (a Go func), callback is set instead: the
	// parameter is a generic closure type, passed by the generated call (rsArgs are unused).
	rsType   string
	callback *callback
	// rsArgs gives the statements before the call and the C arguments, from the Rust value v.
	rsArgs func(v string) (pre []string, args []string)
	// rsOwned is the type a Rust callback returns for it, rsBorrow the parameter from that value.
	rsOwned  string
	rsBorrow func(v string) string
}

type outConv struct {
	params []cParam
	// goStore gives the Go statements that store the Go value v into the C lvalues dst.
	goStore func(v string, dst []string) string
	rsType  string
	// rsInit are the initial values of the Rust locals of the C values.
	rsInit []string
	// rsValue is the Rust expression (in unsafe code) of the value, from the locals.
	rsValue func(o []string) string
}

// Where a value is: the conversions differ a little.
type position int

const (
	posParam    position = iota // parameter of a Go function
	posResult                   // result of a Go function
	posErrPair                  // result next to an error, or of a constructor (New...): not optional
	posField                    // field to get (addressable, by reference) or to set (optional)
	posElem                     // element of a slice
	posCallback                 // parameter of a Rust callback
)

type unsupported struct{ reason string }

func (u *unsupported) Error() string { return u.reason }

func unsupportedf(format string, args ...any) error {
	return &unsupported{fmt.Sprintf(format, args...)}
}

func isUnsupported(err error) bool {
	var u *unsupported
	return errors.As(err, &u)
}

// basic C and Rust types of the basic Go kinds; bool crosses as a byte.
type basicInfo struct{ goC, rsFfi, rsType string }

var basics = map[types.BasicKind]basicInfo{
	types.Bool:    {"C.uint8_t", "u8", "bool"},
	types.Int:     {"C.int64_t", "i64", "i64"},
	types.Int8:    {"C.int8_t", "i8", "i8"},
	types.Int16:   {"C.int16_t", "i16", "i16"},
	types.Int32:   {"C.int32_t", "i32", "i32"},
	types.Int64:   {"C.int64_t", "i64", "i64"},
	types.Uint:    {"C.uint64_t", "u64", "u64"},
	types.Uint8:   {"C.uint8_t", "u8", "u8"},
	types.Uint16:  {"C.uint16_t", "u16", "u16"},
	types.Uint32:  {"C.uint32_t", "u32", "u32"},
	types.Uint64:  {"C.uint64_t", "u64", "u64"},
	types.Uintptr: {"C.uintptr_t", "usize", "usize"},
	types.Float32: {"C.float", "f32", "f32"},
	types.Float64: {"C.double", "f64", "f64"},
}

func isNamed(t types.Type, pkg, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == pkg && n.Obj().Name() == name
}

func isError(t types.Type) bool {
	return types.Identical(types.Unalias(t), types.Universe.Lookup("error").Type())
}

func isEmptyInterface(t types.Type) bool {
	i, ok := types.Unalias(t).(*types.Interface)
	return ok && i.Empty()
}

// numberType: an unnamed number or bool type, which Go and Rust lay out alike.
func numberType(t types.Type) (*types.Basic, bool) {
	b, ok := types.Unalias(t).(*types.Basic)
	if !ok {
		return nil, false
	}
	_, known := basics[b.Kind()]
	return b, known
}

func isContext(t types.Type) bool  { return isNamed(t, "context", "Context") }
func isDuration(t types.Type) bool { return isNamed(t, "time", "Duration") }
func isTime(t types.Type) bool     { return isNamed(t, "time", "Time") }

// locker is sync.Locker.
var locker = types.NewInterfaceType([]*types.Func{
	types.NewFunc(0, nil, "Lock", types.NewSignatureType(nil, nil, nil, nil, nil, false)),
	types.NewFunc(0, nil, "Unlock", types.NewSignatureType(nil, nil, nil, nil, nil, false)),
}, nil).Complete()

// holdsLock: a value of t holds a lock (sync.Mutex, an atomic value, a noCopy, ...), which must
// not be copied once used. The rule of the copylocks check of go vet: a struct whose pointer, not
// the value, is a sync.Locker, or a struct or array of one.
func holdsLock(t types.Type) bool {
	return lockIn(t, map[types.Type]bool{})
}

func lockIn(t types.Type, seen map[types.Type]bool) bool {
	t = types.Unalias(t)
	for {
		a, ok := t.Underlying().(*types.Array)
		if !ok {
			break
		}
		t = types.Unalias(a.Elem())
	}
	st, ok := t.Underlying().(*types.Struct)
	if !ok || seen[t] {
		return false
	}
	seen[t] = true
	if types.Implements(types.NewPointer(t), locker) && !types.Implements(t, locker) {
		return true
	}
	for i := 0; i < st.NumFields(); i++ {
		if lockIn(st.Field(i).Type(), seen) {
			return true
		}
	}
	return false
}

// in returns how a Rust value of t reaches Go at pos.
func (g *generator) in(t types.Type, pos position) (*inConv, error) {
	t = types.Unalias(t)
	switch {
	case isContext(t):
		return g.handleIn("__Context", "gi.Context(uintptr(%s))", false), nil
	case isError(t):
		return g.handleIn("__GoError", "gi.Error(uintptr(%s))", pos == posField), nil
	case isEmptyInterface(t):
		return g.dynIn("gi.Value(uintptr(%s))", pos == posField), nil
	case isDuration(t):
		return &inConv{
			params:   []cParam{{"", "C.int64_t", "i64"}},
			goValue:  func(c []string) string { return fmt.Sprintf("gi.Duration(int64(%s))", c[0]) },
			rsType:   "__Duration",
			rsArgs:   func(v string) ([]string, []string) { return nil, []string{"__rt::duration_to_go(" + v + ")"} },
			rsOwned:  "__Duration",
			rsBorrow: func(v string) string { return v },
		}, nil
	case isTime(t):
		return &inConv{
			params:  []cParam{{"_sec", "C.int64_t", "i64"}, {"_nsec", "C.int32_t", "i32"}},
			goValue: func(c []string) string { return fmt.Sprintf("gi.Time(int64(%s), int32(%s))", c[0], c[1]) },
			rsType:  "__SystemTime",
			rsArgs: func(v string) ([]string, []string) {
				tmp := tmpName("t", v)
				return []string{fmt.Sprintf("let %s = __rt::system_time_to_go(%s);", tmp, v)}, []string{tmp + ".0", tmp + ".1"}
			},
			rsOwned:  "__SystemTime",
			rsBorrow: func(v string) string { return v },
		}, nil
	}

	switch x := t.(type) {
	case *types.Basic:
		return g.basicIn(x, "")
	case *types.Named:
		if sig, ok := x.Underlying().(*types.Signature); ok {
			return g.callbackIn(sig, g.goType(x))
		}
		info, err := g.typeInfo(x)
		if err != nil {
			return nil, err
		}
		switch info.kind {
		case kindNewtype:
			switch info.shape {
			case shapeSlice:
				return g.numbersIn(info.elem, -1, info), nil
			case shapeArray:
				return g.numbersIn(info.elem, info.arrayLen, info), nil
			}
			return g.basicIn(info.basic, info.goExpr, info)
		case kindInterface:
			return g.dynIn(fmt.Sprintf("gi.Iface[%s](uintptr(%%s))", info.goExpr), pos == posField), nil
		default:
			return g.valueIn(info), nil
		}
	case *types.Pointer:
		return g.pointerIn(x, pos)
	case *types.Array:
		if b, ok := numberType(x.Elem()); ok && x.Len() > 0 {
			return g.numbersIn(b, x.Len(), nil), nil
		}
	case *types.Slice:
		return g.sliceIn(x)
	case *types.Signature:
		return g.callbackIn(x, "")
	case *types.Chan:
		return g.chanIn(x)
	case *types.Interface:
		return nil, unsupportedf("interface literal %s", x)
	}
	return nil, unsupportedf("%s", describe(t))
}

// out returns how a Go value of t reaches Rust at pos.
func (g *generator) out(t types.Type, pos position) (*outConv, error) {
	t = types.Unalias(t)
	switch {
	case isContext(t):
		return g.handleOut("__Context", "gi.ContextHandle(%s)", false), nil
	case isError(t):
		return g.handleOut("__GoError", "gi.NewHandle(%s)", pos != posElem), nil
	case isEmptyInterface(t):
		if pos == posElem || pos == posErrPair {
			return g.handleOut("__GoAny", "gi.MustHandle(%s)", false), nil
		}
		return g.handleOut("__GoAny", "gi.NewHandle(%s)", true), nil
	case isDuration(t):
		return &outConv{
			params:  []cParam{{"", "C.int64_t", "i64"}},
			goStore: func(v string, dst []string) string { return fmt.Sprintf("%s = C.int64_t(%s)", dst[0], v) },
			rsType:  "__Duration",
			rsInit:  []string{"0"},
			rsValue: func(o []string) string { return "__rt::duration_from_go(" + o[0] + ")" },
		}, nil
	case isTime(t):
		return &outConv{
			params: []cParam{{"_sec", "C.int64_t", "i64"}, {"_nsec", "C.int32_t", "i32"}},
			goStore: func(v string, dst []string) string {
				return fmt.Sprintf("{\n\t\ts, ns := gi.TimeParts(%s)\n\t\t%s, %s = C.int64_t(s), C.int32_t(ns)\n\t}", v, dst[0], dst[1])
			},
			rsType:  "__SystemTime",
			rsInit:  []string{"0", "0"},
			rsValue: func(o []string) string { return fmt.Sprintf("__rt::system_time_from_go(%s, %s)", o[0], o[1]) },
		}, nil
	}

	switch x := t.(type) {
	case *types.Basic:
		return g.basicOut(x, nil)
	case *types.Named:
		info, err := g.typeInfo(x)
		if err != nil {
			return nil, err
		}
		switch info.kind {
		case kindNewtype:
			switch info.shape {
			case shapeSlice:
				return g.numbersOut(info.elem, -1, info), nil
			case shapeArray:
				return g.numbersOut(info.elem, info.arrayLen, info), nil
			}
			return g.basicOut(info.basic, info)
		case kindInterface:
			if pos == posElem || pos == posCallback || pos == posErrPair {
				return g.handleOut(info.rustPath, "gi.MustHandle(%s)", false), nil
			}
			return g.handleOut(info.rustPath, "gi.NewHandle(%s)", true), nil
		default:
			return g.valueOut(info, pos == posField || pos == posElem), nil
		}
	case *types.Pointer:
		return g.pointerOut(x, pos)
	case *types.Array:
		if b, ok := numberType(x.Elem()); ok && x.Len() > 0 {
			return g.numbersOut(b, x.Len(), nil), nil
		}
	case *types.Slice:
		return g.sliceOut(x)
	case *types.Signature:
		return nil, unsupportedf("func value returned to Rust")
	case *types.Chan:
		return g.chanOut(x)
	}
	return nil, unsupportedf("%s", describe(t))
}

func describe(t types.Type) string {
	switch t.(type) {
	case *types.Map:
		return "map " + t.String()
	case *types.Chan:
		return "channel " + t.String()
	case *types.Array:
		return "array " + t.String()
	case *types.Struct:
		return "struct literal " + t.String()
	case *types.TypeParam:
		return "type parameter " + t.String()
	}
	return t.String()
}

// handleIn: a value Rust holds as a handle (&T), read by goExpr (with %s for the handle).
func (g *generator) handleIn(rsType, goExpr string, optional bool) *inConv {
	c := &inConv{
		params:  []cParam{{"", "C.uintptr_t", "usize"}},
		goValue: func(c []string) string { return fmt.Sprintf(goExpr, c[0]) },
		rsType:  "&" + rsType,
		rsArgs: func(v string) ([]string, []string) {
			return nil, []string{fmt.Sprintf("__GoObject::handle(%s).raw()", v)}
		},
		rsOwned:  rsType,
		rsBorrow: func(v string) string { return "&" + v },
	}
	if optional {
		c.rsType = "__Option<&" + rsType + ">"
		c.rsArgs = func(v string) ([]string, []string) { return nil, []string{"__rt::opt_raw(" + v + ")"} }
		c.rsOwned = "__Option<" + rsType + ">"
		c.rsBorrow = func(v string) string { return v + ".as_ref()" }
	}
	return c
}

// dynIn: an interface value, from any Go value Rust holds (&dyn GoObject).
func (g *generator) dynIn(goExpr string, optional bool) *inConv {
	c := g.handleIn("dyn __GoObject", goExpr, optional)
	c.rsOwned = "__GoAny"
	c.rsBorrow = func(v string) string { return "&" + v }
	if optional {
		c.rsOwned = "__Option<__GoAny>"
		c.rsBorrow = func(v string) string { return v + ".as_ref().map(|v| v as &dyn __GoObject)" }
	}
	return c
}

// handleOut: a handle for Rust, made by goExpr (with %s for the value).
func (g *generator) handleOut(rsType, goExpr string, optional bool) *outConv {
	c := &outConv{
		params: []cParam{{"", "C.uintptr_t", "usize"}},
		goStore: func(v string, dst []string) string {
			return fmt.Sprintf("%s = C.uintptr_t(%s)", dst[0], fmt.Sprintf(goExpr, v))
		},
		rsType:  rsType,
		rsInit:  []string{"0"},
		rsValue: func(o []string) string { return fmt.Sprintf("__rt::wrap::<%s>(%s)", rsType, o[0]) },
	}
	if optional {
		c.rsType = "__Option<" + rsType + ">"
		c.rsValue = func(o []string) string { return fmt.Sprintf("__rt::wrap_opt::<%s>(%s)", rsType, o[0]) }
	}
	return c
}

// valueIn: a struct (or other value type) Go copies from the *T of the handle.
func (g *generator) valueIn(info *typeInfo) *inConv {
	return g.handleIn(info.rustPath, "*gi.Ptr["+info.goExpr+"](uintptr(%s))", false)
}

// valueOut: the handle of a *T: of the value itself when addressable (a field, an element),
// of a copy otherwise.
func (g *generator) valueOut(info *typeInfo, addressable bool) *outConv {
	c := g.handleOut(info.rustPath, "", false)
	c.goStore = func(v string, dst []string) string {
		if addressable {
			return fmt.Sprintf("%s = C.uintptr_t(gi.MustHandle(&%s))", dst[0], v)
		}
		return fmt.Sprintf("{\n\t\tx := %s\n\t\t%s = C.uintptr_t(gi.MustHandle(&x))\n\t}", v, dst[0])
	}
	return c
}

func (g *generator) basicIn(b *types.Basic, goType string, newtype ...*typeInfo) (*inConv, error) {
	var nt *typeInfo
	if len(newtype) > 0 {
		nt = newtype[0]
	}
	wrapGo := func(expr string) string {
		if goType != "" {
			return goType + "(" + expr + ")"
		}
		return expr
	}
	if b.Kind() == types.String {
		c := &inConv{
			params:  []cParam{{"_ptr", "unsafe.Pointer", "*const u8"}, {"_len", "C.size_t", "usize"}},
			goValue: func(c []string) string { return wrapGo(fmt.Sprintf("gi.GoString(%s, uintptr(%s))", c[0], c[1])) },
			rsType:  "&str",
			rsArgs: func(v string) ([]string, []string) {
				return nil, []string{v + ".as_ptr()", v + ".len()"}
			},
			rsOwned:  "__String",
			rsBorrow: func(v string) string { return v + ".as_str()" },
		}
		if nt != nil {
			c.rsType = "&" + nt.rustPath
			c.rsArgs = func(v string) ([]string, []string) {
				return nil, []string{v + ".0.as_ptr()", v + ".0.len()"}
			}
			c.rsOwned = nt.rustPath
			c.rsBorrow = func(v string) string { return "&" + v }
		}
		return c, nil
	}
	info, ok := basics[b.Kind()]
	if !ok {
		return nil, unsupportedf("basic type %s", b)
	}
	c := &inConv{
		params:   []cParam{{"", info.goC, info.rsFfi}},
		rsType:   info.rsType,
		rsOwned:  info.rsType,
		rsBorrow: func(v string) string { return v },
	}
	if b.Kind() == types.Bool {
		c.goValue = func(c []string) string { return wrapGo(c[0] + " != 0") }
		c.rsArgs = func(v string) ([]string, []string) { return nil, []string{"u8::from(" + v + ")"} }
	} else {
		goBasic := b.Name()
		if goBasic == "byte" {
			goBasic = "uint8"
		}
		c.goValue = func(c []string) string {
			if goType != "" {
				return goType + "(" + c[0] + ")"
			}
			return goBasic + "(" + c[0] + ")"
		}
		c.rsArgs = func(v string) ([]string, []string) { return nil, []string{v} }
	}
	if nt != nil {
		inner := c.rsArgs
		c.rsType, c.rsOwned = nt.rustPath, nt.rustPath
		c.rsArgs = func(v string) ([]string, []string) { return inner(v + ".0") }
	}
	return c, nil
}

func (g *generator) basicOut(b *types.Basic, nt *typeInfo) (*outConv, error) {
	wrapRs := func(expr string) string {
		if nt != nil {
			return nt.rustPath + "(" + expr + ")"
		}
		return expr
	}
	if b.Kind() == types.String {
		return &outConv{
			params: []cParam{{"_ptr", "unsafe.Pointer", "*mut u8"}, {"_len", "C.size_t", "usize"}},
			goStore: func(v string, dst []string) string {
				return fmt.Sprintf("{\n\t\tp, n := gi.CString(string(%s))\n\t\t%s, %s = p, C.size_t(n)\n\t}", v, dst[0], dst[1])
			},
			rsType:  rsTypeOr(nt, "__String"),
			rsInit:  []string{"::core::ptr::null_mut()", "0"},
			rsValue: func(o []string) string { return wrapRs(fmt.Sprintf("__rt::take_string(%s, %s)", o[0], o[1])) },
		}, nil
	}
	info, ok := basics[b.Kind()]
	if !ok {
		return nil, unsupportedf("basic type %s", b)
	}
	c := &outConv{
		params: []cParam{{"", info.goC, info.rsFfi}},
		rsType: rsTypeOr(nt, info.rsType),
		rsInit: []string{"0"},
	}
	if info.rsFfi == "f32" || info.rsFfi == "f64" {
		c.rsInit = []string{"0.0"}
	}
	if b.Kind() == types.Bool {
		c.goStore = func(v string, dst []string) string {
			return fmt.Sprintf("%s = C.uint8_t(gi.Bool(bool(%s)))", dst[0], v)
		}
		c.rsValue = func(o []string) string { return wrapRs(o[0] + " != 0") }
	} else {
		c.goStore = func(v string, dst []string) string { return fmt.Sprintf("%s = %s(%s)", dst[0], info.goC, v) }
		c.rsValue = func(o []string) string { return wrapRs(o[0]) }
	}
	return c, nil
}

func rsTypeOr(nt *typeInfo, rsType string) string {
	if nt != nil {
		return nt.rustPath
	}
	return rsType
}

// pointerIn: *T. A struct (or other value type) is the *T of a handle; a basic value is an
// Option of Rust, allocated anew by Go.
func (g *generator) pointerIn(p *types.Pointer, pos position) (*inConv, error) {
	elem := types.Unalias(p.Elem())
	if named, ok := elem.(*types.Named); ok && !isDuration(elem) && !isTime(elem) {
		info, err := g.typeInfo(named)
		if err != nil {
			return nil, err
		}
		switch info.kind {
		case kindNewtype:
		case kindInterface:
			return nil, unsupportedf("pointer to interface %s", elem)
		default:
			return g.handleIn(info.rustPath, "gi.Ptr["+info.goExpr+"](uintptr(%s))", pos == posField), nil
		}
	}
	if !byValue(elem) {
		return nil, unsupportedf("pointer to %s", elem)
	}
	inner, err := g.in(elem, posElem)
	if err != nil {
		return nil, err
	}
	goElem := g.goType(elem)
	params := append([]cParam{{"_some", "C.uint8_t", "u8"}}, inner.params...)
	return &inConv{
		params: params,
		goValue: func(c []string) string {
			return fmt.Sprintf("gi.Opt[%s](%s != 0, func() %s { return %s })", goElem, c[0], goElem, inner.goValue(c[1:]))
		},
		rsType: "__Option<" + inner.rsType + ">",
		rsArgs: func(v string) ([]string, []string) {
			// The C values of None are never read: zeros of their types.
			name := tmpName("o", v)
			pre, args := inner.rsArgs(name + "_v")
			zeros := make([]string, len(inner.params))
			for i, p := range inner.params {
				zeros[i] = rsZero(p.rsFfi)
			}
			names := make([]string, len(args))
			for i := range names {
				names[i] = fmt.Sprintf("%s_%d", name, i)
			}
			stmt := fmt.Sprintf("let (%s_some, %s) = match %s { __Some(%s_v) => { %s (1u8, %s) } __None => (0u8, %s) };",
				name, strings.Join(names, ", "), v, name, strings.Join(pre, " "), strings.Join(args, ", "), strings.Join(zeros, ", "))
			return []string{stmt}, append([]string{name + "_some"}, names...)
		},
		rsOwned:  "__Option<" + inner.rsOwned + ">",
		rsBorrow: func(v string) string { return optBorrow(v, inner.rsBorrow) },
	}, nil
}

// byValue: the pointer targets Rust gets as Option<value>: basic types, their newtypes (named
// slices and arrays of numbers too), times and durations.
func byValue(elem types.Type) bool {
	if isTime(elem) || isDuration(elem) {
		return true
	}
	switch e := types.Unalias(elem).(type) {
	case *types.Basic:
		return true
	case *types.Named:
		_, basic := e.Underlying().(*types.Basic)
		_, slice := e.Underlying().(*types.Slice)
		_, array := e.Underlying().(*types.Array)
		return basic || slice || array // newtypes, checked by in and out
	}
	return false
}

// numbersIn: a slice (n < 0) or array of numbers, of the newtype nt if any, copied by Go.
func (g *generator) numbersIn(elem *types.Basic, n int64, nt *typeInfo) *inConv {
	rsElem := basics[elem.Kind()].rsType
	goElem := elem.Name()
	rsType := "[" + rsElem + "]"
	if n >= 0 {
		rsType = fmt.Sprintf("[%s; %d]", rsElem, n)
	}
	inner := ""
	if nt != nil {
		rsType, inner = nt.rustPath, ".0"
	}
	c := &inConv{
		params: []cParam{{"_ptr", "unsafe.Pointer", "*const u8"}, {"_len", "C.size_t", "usize"}},
		goValue: func(c []string) string {
			v := fmt.Sprintf("gi.GoSlice[%s](%s, uintptr(%s))", goElem, c[0], c[1])
			if n >= 0 {
				v = fmt.Sprintf("gi.GoArray[[%d]%s](%s, uintptr(%s))", n, goElem, c[0], c[1])
			}
			if nt != nil {
				v = nt.goExpr + "(" + v + ")"
			}
			return v
		},
		rsType: "&" + rsType,
		rsArgs: func(v string) ([]string, []string) {
			return nil, []string{v + inner + ".as_ptr().cast()", v + inner + ".len()"}
		},
		rsOwned:  rsType,
		rsBorrow: func(v string) string { return "&" + v },
	}
	if nt == nil && n < 0 {
		c.rsOwned = "__Vec<" + rsElem + ">"
		c.rsBorrow = func(v string) string { return v + ".as_slice()" }
	}
	return c
}

// numbersOut: a slice (n < 0) or array of numbers, of the newtype nt if any, copied for Rust.
func (g *generator) numbersOut(elem *types.Basic, n int64, nt *typeInfo) *outConv {
	rsElem := basics[elem.Kind()].rsType
	rsType := "__Vec<" + rsElem + ">"
	take := fmt.Sprintf("__rt::take_vec::<%s>", rsElem)
	if n >= 0 {
		rsType = fmt.Sprintf("[%s; %d]", rsElem, n)
		take = fmt.Sprintf("__rt::take_array::<%s, %d>", rsElem, n)
	}
	if nt != nil {
		rsType = nt.rustPath
	}
	return &outConv{
		params: []cParam{{"_ptr", "unsafe.Pointer", "*mut u8"}, {"_len", "C.size_t", "usize"}},
		goStore: func(v string, dst []string) string {
			s := v
			if n >= 0 {
				s = "a[:]"
				return fmt.Sprintf("{\n\t\ta := %s\n\t\tp, n := gi.CSlice(%s)\n\t\t%s, %s = p, C.size_t(n)\n\t}", v, s, dst[0], dst[1])
			}
			return fmt.Sprintf("{\n\t\tp, n := gi.CSlice(%s)\n\t\t%s, %s = p, C.size_t(n)\n\t}", s, dst[0], dst[1])
		},
		rsType: rsType,
		rsInit: []string{"::core::ptr::null_mut()", "0"},
		rsValue: func(o []string) string {
			v := fmt.Sprintf("%s(%s, %s)", take, o[0], o[1])
			if nt != nil {
				v = nt.rustPath + "(" + v + ")"
			}
			return v
		},
	}
}

func optBorrow(v string, borrow func(string) string) string {
	return fmt.Sprintf("%s.as_ref().map(|v| %s)", v, borrow("(*v)"))
}

// tmpName is a Rust local for the value expression v.
func tmpName(prefix, v string) string {
	return "__" + prefix + "_" + strings.Trim(sanitize(v), "_")
}

func rsZero(ffi string) string {
	switch {
	case strings.HasPrefix(ffi, "*const"):
		return "::core::ptr::null()"
	case strings.HasPrefix(ffi, "*mut"):
		return "::core::ptr::null_mut()"
	case ffi == "f32" || ffi == "f64":
		return "0.0"
	}
	return "0"
}

func (g *generator) pointerOut(p *types.Pointer, pos position) (*outConv, error) {
	elem := types.Unalias(p.Elem())
	if named, ok := elem.(*types.Named); ok && !isDuration(elem) && !isTime(elem) {
		info, err := g.typeInfo(named)
		if err != nil {
			return nil, err
		}
		switch info.kind {
		case kindNewtype:
		case kindInterface:
			return nil, unsupportedf("pointer to interface %s", elem)
		default:
			if pos == posElem || pos == posErrPair || pos == posCallback {
				return g.handleOut(info.rustPath, "gi.MustHandle(%s)", false), nil
			}
			return g.handleOut(info.rustPath, "gi.PtrHandle(%s)", true), nil
		}
	}
	if !byValue(elem) {
		return nil, unsupportedf("pointer to %s", elem)
	}
	inner, err := g.out(elem, posElem)
	if err != nil {
		return nil, err
	}
	params := append([]cParam{{"_some", "C.uint8_t", "u8"}}, inner.params...)
	return &outConv{
		params: params,
		goStore: func(v string, dst []string) string {
			return fmt.Sprintf("if p := %s; p != nil {\n\t\t%s = 1\n\t\t%s\n\t} else {\n\t\t%s = 0\n\t}", v, dst[0], inner.goStore("*p", dst[1:]), dst[0])
		},
		rsType: "__Option<" + inner.rsType + ">",
		rsInit: append([]string{"0"}, inner.rsInit...),
		rsValue: func(o []string) string {
			return fmt.Sprintf("if %s != 0 { __Some(%s) } else { __None }", o[0], inner.rsValue(o[1:]))
		},
	}, nil
}

// sliceIn: []byte and []<number> are copied as memory, []string as their bytes, the other
// slices as the handles of their elements.
func (g *generator) sliceIn(s *types.Slice) (*inConv, error) {
	elem := types.Unalias(s.Elem())
	goSlice := g.goType(s)
	if isByteSlice(elem) {
		return &inConv{
			params: []cParam{{"_ptrs", "unsafe.Pointer", "*const u8"}, {"_lens", "unsafe.Pointer", "*const u8"}, {"_len", "C.size_t", "usize"}},
			goValue: func(c []string) string {
				return fmt.Sprintf("%s(gi.GoByteSlices(%s, %s, uintptr(%s)))", goSlice, c[0], c[1], c[2])
			},
			rsType: "&[&[u8]]",
			rsArgs: func(v string) ([]string, []string) {
				p, l := tmpName("p", v), tmpName("l", v)
				return []string{fmt.Sprintf("let (%s, %s) = __rt::str_parts(%s);", p, l, v)},
					[]string{p + ".as_ptr().cast()", l + ".as_ptr().cast()", p + ".len()"}
			},
			rsOwned: "__Vec<__Vec<u8>>",
			rsBorrow: func(v string) string {
				return fmt.Sprintf("&%s.iter().map(|b| b.as_slice()).collect::<__Vec<&[u8]>>()", v)
			},
		}, nil
	}
	if b, nt, ok := g.basicElem(elem); ok {
		if b.Kind() == types.String {
			if nt != nil {
				return nil, unsupportedf("slice of named string type %s", elem)
			}
			return &inConv{
				params: []cParam{{"_ptrs", "unsafe.Pointer", "*const u8"}, {"_lens", "unsafe.Pointer", "*const u8"}, {"_len", "C.size_t", "usize"}},
				goValue: func(c []string) string {
					return fmt.Sprintf("%s(gi.GoStrings(%s, %s, uintptr(%s)))", goSlice, c[0], c[1], c[2])
				},
				rsType: "&[&str]",
				rsArgs: func(v string) ([]string, []string) {
					p, l := tmpName("p", v), tmpName("l", v)
					return []string{fmt.Sprintf("let (%s, %s) = __rt::str_parts(%s);", p, l, v)},
						[]string{p + ".as_ptr().cast()", l + ".as_ptr().cast()", p + ".len()"}
				},
				rsOwned: "__Vec<__String>",
				rsBorrow: func(v string) string {
					return fmt.Sprintf("&%s.iter().map(|s| s.as_str()).collect::<__Vec<&str>>()", v)
				},
			}, nil
		}
		rsElem := "u8"
		if nt != nil {
			rsElem = nt.rustPath
		} else if info, ok := basics[b.Kind()]; ok {
			rsElem = info.rsType
		} else {
			return nil, unsupportedf("slice of %s", elem)
		}
		goElem := g.goType(elem)
		return &inConv{
			params: []cParam{{"_ptr", "unsafe.Pointer", "*const u8"}, {"_len", "C.size_t", "usize"}},
			goValue: func(c []string) string {
				return fmt.Sprintf("%s(gi.GoSlice[%s](%s, uintptr(%s)))", goSlice, goElem, c[0], c[1])
			},
			rsType: "&[" + rsElem + "]",
			rsArgs: func(v string) ([]string, []string) {
				return nil, []string{v + ".as_ptr().cast()", v + ".len()"}
			},
			rsOwned:  "__Vec<" + rsElem + ">",
			rsBorrow: func(v string) string { return v + ".as_slice()" },
		}, nil
	}

	// The elements are handles: a value type is copied out of its *T, a pointer or an interface
	// taken as is.
	var rsElem, goElemExpr string
	switch e := elem.(type) {
	case *types.Named:
		info, err := g.typeInfo(e)
		if err != nil {
			return nil, err
		}
		if info.kind == kindNewtype {
			return nil, unsupportedf("slice of %s", elem)
		}
		if info.kind == kindInterface {
			rsElem, goElemExpr = "__GoAny", "gi.Iface["+info.goExpr+"](h)"
		} else {
			rsElem, goElemExpr = info.rustPath, "*gi.Ptr["+info.goExpr+"](h)"
		}
	case *types.Pointer:
		named, ok := types.Unalias(e.Elem()).(*types.Named)
		if !ok {
			return nil, unsupportedf("slice of %s", elem)
		}
		info, err := g.typeInfo(named)
		if err != nil {
			return nil, err
		}
		if info.kind == kindInterface || info.kind == kindNewtype {
			return nil, unsupportedf("slice of %s", elem)
		}
		rsElem, goElemExpr = info.rustPath, "gi.Ptr["+info.goExpr+"](h)"
	case *types.Interface:
		switch {
		case isError(e):
			rsElem, goElemExpr = "__GoError", "gi.Error(h)"
		case e.Empty():
			rsElem, goElemExpr = "__GoAny", "gi.Value(h)"
		default:
			return nil, unsupportedf("slice of %s", elem)
		}
	default:
		return nil, unsupportedf("slice of %s", elem)
	}
	goElem := g.goType(elem)
	return &inConv{
		params: []cParam{{"_ptr", "unsafe.Pointer", "*const u8"}, {"_len", "C.size_t", "usize"}},
		goValue: func(c []string) string {
			return fmt.Sprintf("%s(gi.Elems(%s, uintptr(%s), func(h uintptr) %s { return %s }))", goSlice, c[0], c[1], goElem, goElemExpr)
		},
		rsType: "&[" + rsElem + "]",
		rsArgs: func(v string) ([]string, []string) {
			h := tmpName("h", v)
			return []string{fmt.Sprintf("let %s = __rt::raw_handles(%s);", h, v)},
				[]string{h + ".as_ptr().cast()", h + ".len()"}
		},
		rsOwned:  "__Vec<" + rsElem + ">",
		rsBorrow: func(v string) string { return v + ".as_slice()" },
	}, nil
}

func (g *generator) sliceOut(s *types.Slice) (*outConv, error) {
	elem := types.Unalias(s.Elem())
	if isByteSlice(elem) {
		return &outConv{
			params: []cParam{{"_data", "unsafe.Pointer", "*mut u8"}, {"_lens", "unsafe.Pointer", "*mut u8"}, {"_len", "C.size_t", "usize"}},
			goStore: func(v string, dst []string) string {
				return fmt.Sprintf("{\n\t\td, l, n := gi.CByteSlices([][]byte(%s))\n\t\t%s, %s, %s = d, l, C.size_t(n)\n\t}", v, dst[0], dst[1], dst[2])
			},
			rsType:  "__Vec<__Vec<u8>>",
			rsInit:  []string{"::core::ptr::null_mut()", "::core::ptr::null_mut()", "0"},
			rsValue: func(o []string) string { return fmt.Sprintf("__rt::take_byte_slices(%s, %s, %s)", o[0], o[1], o[2]) },
		}, nil
	}
	if b, nt, ok := g.basicElem(elem); ok {
		if b.Kind() == types.String {
			if nt != nil {
				return nil, unsupportedf("slice of named string type %s", elem)
			}
			return &outConv{
				params: []cParam{{"_data", "unsafe.Pointer", "*mut u8"}, {"_lens", "unsafe.Pointer", "*mut u8"}, {"_len", "C.size_t", "usize"}},
				goStore: func(v string, dst []string) string {
					return fmt.Sprintf("{\n\t\td, l, n := gi.CStrings([]string(%s))\n\t\t%s, %s, %s = d, l, C.size_t(n)\n\t}", v, dst[0], dst[1], dst[2])
				},
				rsType:  "__Vec<__String>",
				rsInit:  []string{"::core::ptr::null_mut()", "::core::ptr::null_mut()", "0"},
				rsValue: func(o []string) string { return fmt.Sprintf("__rt::take_strings(%s, %s, %s)", o[0], o[1], o[2]) },
			}, nil
		}
		rsElem := ""
		if nt != nil {
			rsElem = nt.rustPath
		} else if info, ok := basics[b.Kind()]; ok {
			rsElem = info.rsType
		} else {
			return nil, unsupportedf("slice of %s", elem)
		}
		return &outConv{
			params: []cParam{{"_ptr", "unsafe.Pointer", "*mut u8"}, {"_len", "C.size_t", "usize"}},
			goStore: func(v string, dst []string) string {
				return fmt.Sprintf("{\n\t\tp, n := gi.CSlice(%s)\n\t\t%s, %s = p, C.size_t(n)\n\t}", v, dst[0], dst[1])
			},
			rsType:  "__Vec<" + rsElem + ">",
			rsInit:  []string{"::core::ptr::null_mut()", "0"},
			rsValue: func(o []string) string { return fmt.Sprintf("__rt::take_vec::<%s>(%s, %s)", rsElem, o[0], o[1]) },
		}, nil
	}

	var rsElem, handles string
	switch e := elem.(type) {
	case *types.Named:
		info, err := g.typeInfo(e)
		if err != nil {
			return nil, err
		}
		if info.kind == kindNewtype {
			return nil, unsupportedf("slice of %s", elem)
		}
		if info.kind == kindInterface {
			rsElem, handles = info.rustPath, "gi.ValueHandles"
		} else {
			rsElem, handles = info.rustPath, "gi.ElemHandles"
		}
	case *types.Pointer:
		named, ok := types.Unalias(e.Elem()).(*types.Named)
		if !ok {
			return nil, unsupportedf("slice of %s", elem)
		}
		info, err := g.typeInfo(named)
		if err != nil {
			return nil, err
		}
		if info.kind == kindInterface || info.kind == kindNewtype {
			return nil, unsupportedf("slice of %s", elem)
		}
		rsElem, handles = info.rustPath, "gi.ValueHandles"
	case *types.Interface:
		switch {
		case isError(e):
			rsElem, handles = "__GoError", "gi.ValueHandles"
		case e.Empty():
			rsElem, handles = "__GoAny", "gi.ValueHandles"
		default:
			return nil, unsupportedf("slice of %s", elem)
		}
	default:
		return nil, unsupportedf("slice of %s", elem)
	}
	return &outConv{
		params: []cParam{{"_ptr", "unsafe.Pointer", "*mut u8"}, {"_len", "C.size_t", "usize"}},
		goStore: func(v string, dst []string) string {
			return fmt.Sprintf("{\n\t\tp, n := gi.CSlice(%s(%s))\n\t\t%s, %s = p, C.size_t(n)\n\t}", handles, v, dst[0], dst[1])
		},
		rsType:  "__Vec<" + rsElem + ">",
		rsInit:  []string{"::core::ptr::null_mut()", "0"},
		rsValue: func(o []string) string { return fmt.Sprintf("__rt::take_wrapped::<%s>(%s, %s)", rsElem, o[0], o[1]) },
	}, nil
}

// isByteSlice: an unnamed []byte, the element of a [][]byte.
func isByteSlice(t types.Type) bool {
	s, ok := types.Unalias(t).(*types.Slice)
	if !ok {
		return false
	}
	b, ok := types.Unalias(s.Elem()).(*types.Basic)
	return ok && b.Kind() == types.Uint8
}

// basicElem: an element copied as memory (a number, bool or string, or a newtype of one).
func (g *generator) basicElem(elem types.Type) (*types.Basic, *typeInfo, bool) {
	if isDuration(elem) || isTime(elem) {
		return nil, nil, false
	}
	switch e := elem.(type) {
	case *types.Basic:
		return e, nil, true
	case *types.Named:
		if _, ok := e.Underlying().(*types.Basic); !ok {
			return nil, nil, false
		}
		info, err := g.typeInfo(e)
		if err != nil || info.kind != kindNewtype || info.shape != shapeBasic {
			return nil, nil, false
		}
		return info.basic, info, true
	}
	return nil, nil, false
}
