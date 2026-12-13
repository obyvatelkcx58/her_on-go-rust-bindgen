package bindgen

import (
	"fmt"
	"go/types"
	"strings"
)

// A Go func that Rust passes is a Rust closure (F: Fn(..) + Send + Sync + 'static), one
// trampoline per signature:
//
//   - Rust passes the address of the trampoline __cbN::<F>, the boxed closure and its drop
//     function; the shim makes a Go func of them (newCbN), whose gi.Callback drops the closure in
//     Rust once the func is garbage collected.
//   - The Go func converts its arguments as results are converted (C values Rust takes) and calls
//     the trampoline through the C helper gointerop_<lib>__cbN_call, with the handle of its result
//     (cbNResult, a gi.Sink).
//   - The trampoline calls the closure and passes its results to gointerop_<lib>__cbN_return, which
//     stores them in the cbNResult, as parameters are converted. A Rust panic is reported to the
//     sink (gointerop_sink_panic) and the Go func panics in turn.
type callback struct {
	id      int
	sig     *types.Signature
	params  []*outConv // the arguments, from Go to Rust
	results []*inConv  // the results, from Rust to Go
	hasErr  bool
	err     error
	rsName  string // the trampoline in crate::__callbacks
	export  string // prefix of the C symbols
	goNew   string // the Go function that makes the func
}

// sigKey identifies a signature: the types of its parameters and results.
func sigKey(sig *types.Signature) string {
	var b strings.Builder
	b.WriteString("func(")
	for i := 0; i < sig.Params().Len(); i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		if sig.Variadic() && i == sig.Params().Len()-1 {
			b.WriteString("...")
		}
		b.WriteString(types.TypeString(sig.Params().At(i).Type(), nil))
	}
	b.WriteString(") (")
	for i := 0; i < sig.Results().Len(); i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(types.TypeString(sig.Results().At(i).Type(), nil))
	}
	b.WriteString(")")
	return b.String()
}

func (g *generator) callback(sig *types.Signature) (*callback, error) {
	key := sigKey(sig)
	if cb, ok := g.callbacks[key]; ok {
		if cb.err != nil {
			return nil, cb.err
		}
		return cb, nil
	}
	cb := &callback{sig: sig}
	g.callbacks[key] = cb
	fail := func(err error) (*callback, error) {
		cb.err = err
		return nil, err
	}
	if sig.TypeParams().Len() > 0 {
		return fail(unsupportedf("generic func %s", sig))
	}
	for i := 0; i < sig.Params().Len(); i++ {
		out, err := g.out(sig.Params().At(i).Type(), posCallback)
		if err != nil {
			return fail(fmt.Errorf("func %s: parameter %d: %w", sig, i, err))
		}
		cb.params = append(cb.params, out)
	}
	n := sig.Results().Len()
	if n > 0 && isError(sig.Results().At(n-1).Type()) {
		cb.hasErr = true
		n--
	}
	for i := 0; i < n; i++ {
		t := sig.Results().At(i).Type()
		in, err := g.in(t, posParam)
		if isError(t) {
			// One before the last result: nil, or not.
			in = g.handleIn("__GoError", "gi.Error(uintptr(%s))", true)
		}
		if err != nil {
			return fail(fmt.Errorf("func %s: result %d: %w", sig, i, err))
		}
		if in.callback != nil {
			return fail(unsupportedf("func %s returns a func", sig))
		}
		cb.results = append(cb.results, in)
	}
	cb.id = len(g.cbOrder)
	g.cbOrder = append(g.cbOrder, cb)
	cb.rsName = fmt.Sprintf("__cb%d", cb.id)
	cb.export = fmt.Sprintf("%s__cb%d", g.prefix, cb.id)
	cb.goNew = fmt.Sprintf("newCb%d", cb.id)
	return cb, nil
}

// callbackIn: a Rust closure for a Go func of signature sig (of the named type goType, if any).
func (g *generator) callbackIn(sig *types.Signature, goType string) (*inConv, error) {
	cb, err := g.callback(sig)
	if err != nil {
		return nil, err
	}
	return &inConv{
		params: []cParam{{"_fn", "C.uintptr_t", "usize"}, {"_data", "C.uintptr_t", "usize"}, {"_drop", "C.uintptr_t", "usize"}},
		goValue: func(c []string) string {
			v := fmt.Sprintf("%s(uintptr(%s), uintptr(%s), uintptr(%s))", cb.goNew, c[0], c[1], c[2])
			if goType != "" {
				v = goType + "(" + v + ")"
			}
			return v
		},
		callback: cb,
	}, nil
}

// rsResult is the type the closure returns.
func (cb *callback) rsResult() string {
	var rs []string
	for _, r := range cb.results {
		rs = append(rs, r.rsOwned)
	}
	result := "(" + strings.Join(rs, ", ") + ")"
	if len(rs) == 1 {
		result = rs[0]
	}
	if cb.hasErr {
		result = "__Result<" + result + ", __GoError>"
	}
	return result
}

// rsBound is the bound of the closure type.
func (cb *callback) rsBound() string {
	var params []string
	for _, p := range cb.params {
		params = append(params, p.rsType)
	}
	s := "Fn(" + strings.Join(params, ", ") + ")"
	if r := cb.rsResult(); r != "()" {
		s += " -> " + r
	}
	return s + " + Send + Sync + 'static"
}

// cType is the C type of the Go type of a C value in the shim.
func cType(goC string) string {
	if goC == "unsafe.Pointer" {
		return "void*"
	}
	return strings.TrimPrefix(goC, "C.")
}

// emitCallbacks: the Go and C side of the callbacks into the shim, the Rust side into rs.
func (g *generator) emitCallbacks(goFile, cHeader, cSource, rs *strings.Builder) {
	for _, cb := range g.cbOrder {
		g.emitCallback(cb, goFile, cHeader, cSource, rs)
	}
}

func (g *generator) emitCallback(cb *callback, goFile, cHeader, cSource, rs *strings.Builder) {
	sig := cb.sig
	returns := len(cb.results) > 0 || cb.hasErr

	// The C helper that calls the trampoline: (data, arguments..., sink).
	cParams := []string{"uintptr_t fn", "uintptr_t data"}
	cTypes := []string{"uintptr_t"}
	cArgs := []string{"data"}
	var goDecls, goStores, goCallArgs, rsParams, rsArgs []string
	for i, p := range cb.params {
		var dst []string
		var locals []string
		for _, c := range p.params {
			name := fmt.Sprintf("a%d%s", i, c.suffix)
			cParams = append(cParams, cType(c.goC)+" "+name)
			cTypes = append(cTypes, cType(c.goC))
			cArgs = append(cArgs, name)
			goDecls = append(goDecls, fmt.Sprintf("var %s %s", name, c.goC))
			goCallArgs = append(goCallArgs, name)
			dst = append(dst, name)
			locals = append(locals, name)
			rsParams = append(rsParams, fmt.Sprintf("%s: %s", name, c.rsFfi))
		}
		goStores = append(goStores, p.goStore(fmt.Sprintf("p%d", i), dst))
		rsArgs = append(rsArgs, "unsafe { "+p.rsValue(locals)+" }")
	}
	cParams = append(cParams, "uintptr_t sink")
	cTypes = append(cTypes, "uintptr_t")
	cArgs = append(cArgs, "sink")
	call := cb.export + "_call"
	fmt.Fprintf(cHeader, "void %s(%s);\n", call, strings.Join(cParams, ", "))
	fmt.Fprintf(cSource, "\nvoid %s(%s) {\n    ((void (*)(%s))fn)(%s);\n}\n", call, strings.Join(cParams, ", "), strings.Join(cTypes, ", "), strings.Join(cArgs, ", "))

	// The Go func.
	var goParams []string
	for i := 0; i < sig.Params().Len(); i++ {
		t := sig.Params().At(i).Type()
		if sig.Variadic() && i == sig.Params().Len()-1 {
			goParams = append(goParams, fmt.Sprintf("p%d ...%s", i, g.goType(t.(*types.Slice).Elem())))
		} else {
			goParams = append(goParams, fmt.Sprintf("p%d %s", i, g.goType(t)))
		}
	}
	var goResults, resFields, resValues []string
	for i := 0; i < sig.Results().Len(); i++ {
		t := sig.Results().At(i).Type()
		goResults = append(goResults, g.goType(t))
		if cb.hasErr && i == sig.Results().Len()-1 {
			resFields = append(resFields, "err error")
			resValues = append(resValues, "res.err")
		} else {
			resFields = append(resFields, fmt.Sprintf("r%d %s", i, g.goType(t)))
			resValues = append(resValues, fmt.Sprintf("res.r%d", i))
		}
	}
	funcType := "func(" + strings.Join(goParams, ", ") + ")"
	switch len(goResults) {
	case 0:
	case 1:
		funcType += " " + goResults[0]
	default:
		funcType += " (" + strings.Join(goResults, ", ") + ")"
	}
	result := fmt.Sprintf("cb%dResult", cb.id)
	fmt.Fprintf(goFile, "\n// %s is the result of a call of the Rust closure of %s.\ntype %s struct {\n\tgi.Sink\n", result, cb.goNew, result)
	for _, f := range resFields {
		fmt.Fprintf(goFile, "\t%s\n", f)
	}
	goFile.WriteString("}\n")
	fmt.Fprintf(goFile, "\n// %s returns the func of a Rust closure, nil for none.\nfunc %s(fn, data, drop uintptr) %s {\n\tif fn == 0 {\n\t\treturn nil\n\t}\n\tcb := gi.NewCallback(fn, data, drop)\n\treturn %s {\n\t\tres := new(%s)\n", cb.goNew, cb.goNew, funcType, funcType, result)
	for _, d := range goDecls {
		fmt.Fprintf(goFile, "\t\t%s\n", d)
	}
	for _, s := range goStores {
		fmt.Fprintf(goFile, "\t\t%s\n", strings.ReplaceAll(s, "\n", "\n\t"))
	}
	callArgs := append([]string{"C.uintptr_t(cb.Fn)", "C.uintptr_t(cb.Data)"}, goCallArgs...)
	callArgs = append(callArgs, "C.uintptr_t(sink)")
	fmt.Fprintf(goFile, "\t\tsink := gi.MustHandle(res)\n\t\tC.%s(%s)\n\t\tgi.Delete(sink)\n\t\truntime.KeepAlive(cb)\n\t\tres.Repanic()\n", call, strings.Join(callArgs, ", "))
	if len(resValues) > 0 {
		fmt.Fprintf(goFile, "\t\treturn %s\n", strings.Join(resValues, ", "))
	}
	goFile.WriteString("\t}\n}\n")

	// The Go export that takes the results of the closure.
	ret := cb.export + "_return"
	var retParams, retFfi, retZeros []string
	retParams = append(retParams, "sink C.uintptr_t")
	retFfi = append(retFfi, "sink: usize")
	var retBody strings.Builder
	for i, r := range cb.results {
		var names []string
		for _, c := range r.params {
			name := fmt.Sprintf("a%d%s", i, c.suffix)
			names = append(names, name)
			retParams = append(retParams, name+" "+c.goC)
			retFfi = append(retFfi, name+": "+c.rsFfi)
			retZeros = append(retZeros, rsZero(c.rsFfi))
		}
		fmt.Fprintf(&retBody, "\tres.r%d = %s\n", i, r.goValue(names))
	}
	if cb.hasErr {
		retParams = append(retParams, "e C.uintptr_t")
		retFfi = append(retFfi, "e: usize")
	}
	if returns {
		fmt.Fprintf(goFile, "\n//export %s\nfunc %s(%s) {\n\tres := gi.Value(uintptr(sink)).(*%s)\n\tdefer res.Sink.Recover()\n", ret, ret, strings.Join(retParams, ", "), result)
		if cb.hasErr {
			goFile.WriteString("\tif e != 0 {\n\t\tres.err = gi.TakeError(uintptr(e))\n\t\treturn\n\t}\n")
		}
		goFile.WriteString(retBody.String())
		goFile.WriteString("}\n")
		g.ffi = append(g.ffi, fmt.Sprintf("    pub fn %s(%s);", ret, strings.Join(retFfi, ", ")))
	}

	// The Rust trampoline.
	fmt.Fprintf(rs, "/// The trampoline of the Go func `%s`.\n///\n/// # Safety\n///\n/// Only Go calls it, with the closure of `%s` and the C values of the arguments.\n", sig, cb.goNew)
	fmt.Fprintf(rs, "pub unsafe extern \"C\" fn %s<F: %s>(%s) {\n", cb.rsName, cb.rsBound(), strings.Join(append(append([]string{"data: usize"}, rsParams...), "sink: usize"), ", "))
	rs.WriteString("    __rt::run_callback(sink, || {\n        let f = unsafe { __rt::callback_ref::<F>(data) };\n")
	callF := "f(" + strings.Join(rsArgs, ", ") + ")"
	deliver := func(indent, v string) {
		var args []string
		values := []string{v}
		if len(cb.results) > 1 {
			values = nil
			for i := range cb.results {
				values = append(values, fmt.Sprintf("__v%d", i))
			}
			fmt.Fprintf(rs, "%slet (%s) = %s;\n", indent, strings.Join(values, ", "), v)
		}
		for i, r := range cb.results {
			b := fmt.Sprintf("__b%d", i)
			fmt.Fprintf(rs, "%slet %s = %s;\n", indent, b, r.rsBorrow(values[i]))
			pre, a := r.rsArgs(b)
			for _, p := range pre {
				fmt.Fprintf(rs, "%s%s\n", indent, p)
			}
			args = append(args, a...)
		}
		if cb.hasErr {
			args = append(args, "0")
		}
		fmt.Fprintf(rs, "%sunsafe { crate::__ffi::%s(%s) };\n", indent, ret, strings.Join(append([]string{"sink"}, args...), ", "))
	}
	switch {
	case !returns:
		fmt.Fprintf(rs, "        %s;\n", callF)
	case cb.hasErr && len(cb.results) == 0:
		fmt.Fprintf(rs, "        let __r = %s;\n        unsafe { crate::__ffi::%s(sink, __rt::error_raw(__r)) };\n", callF, ret)
	case cb.hasErr:
		fmt.Fprintf(rs, "        match %s {\n            __Ok(__v) => {\n", callF)
		deliver("                ", "__v")
		fmt.Fprintf(rs, "            }\n            __Err(__e) => unsafe { crate::__ffi::%s(%s) },\n        }\n", ret, strings.Join(append(append([]string{"sink"}, retZeros...), "__e.into_raw()"), ", "))
	default:
		fmt.Fprintf(rs, "        let __v = %s;\n", callF)
		deliver("        ", "__v")
	}
	rs.WriteString("    });\n}\n")
}
