package bindgen

import (
	"fmt"
	"go/types"
	"strings"
)

// A Go channel is a Receiver<T>, Sender<T> or Chan<T> of the core crate (by its direction), T the
// Rust type of its elements. The operations on the channels of one element type are generated
// once: Go exports (chans.go of the shim), the ChanOps of the core that calls them
// (crate::__chans::CHAN<n>) and make_chan_<elem> at the root of the crate.

// chanElem is an element type of the channels of the API.
type chanElem struct {
	elem   types.Type
	rsType string
	ops    string // the Rust path of its ChanOps
}

func isEmptyStruct(t types.Type) bool {
	s, ok := types.Unalias(t).(*types.Struct)
	return ok && s.NumFields() == 0
}

// The conversions of struct{}, the element of the channels that only signal: () in Rust.
var (
	emptyOut = &outConv{
		goStore: func(v string, dst []string) string { return "_ = " + v },
		rsType:  "()",
		rsValue: func(o []string) string { return "()" },
	}
	emptyIn = &inConv{
		goValue:  func(c []string) string { return "struct{}{}" },
		rsType:   "()",
		rsArgs:   func(v string) ([]string, []string) { return nil, nil },
		rsOwned:  "()",
		rsBorrow: func(v string) string { return v },
	}
)

// chanType is the Rust type of a channel: Receiver, Sender or Chan of its elements.
func (g *generator) chanType(c *types.Chan) (kind string, ce *chanElem, err error) {
	if ce, err = g.chanElem(c.Elem()); err != nil {
		return "", nil, err
	}
	switch c.Dir() {
	case types.RecvOnly:
		return "__Receiver", ce, nil
	case types.SendOnly:
		return "__Sender", ce, nil
	}
	return "__Chan", ce, nil
}

func (g *generator) chanOut(c *types.Chan) (*outConv, error) {
	kind, ce, err := g.chanType(c)
	if err != nil {
		return nil, err
	}
	return &outConv{
		params: []cParam{{"", "C.uintptr_t", "usize"}},
		goStore: func(v string, dst []string) string {
			return fmt.Sprintf("%s = C.uintptr_t(gi.MustHandle(%s))", dst[0], v)
		},
		rsType:  kind + "<" + ce.rsType + ">",
		rsInit:  []string{"0"},
		rsValue: func(o []string) string { return fmt.Sprintf("%s::__from_raw(%s, &%s)", kind, o[0], ce.ops) },
	}, nil
}

// chanIn: a Receiver or Chan where Go receives (<-chan T), a Sender or Chan where it sends
// (chan<- T), a Chan for a chan T.
func (g *generator) chanIn(c *types.Chan) (*inConv, error) {
	kind, ce, err := g.chanType(c)
	if err != nil {
		return nil, err
	}
	rsType := kind + "<" + ce.rsType + ">"
	goElem := g.goType(c.Elem())
	in := g.handleIn(rsType, "gi.BothChan["+goElem+"](uintptr(%s))", false)
	switch c.Dir() {
	case types.RecvOnly:
		in = g.handleIn("dyn __RecvChan<"+ce.rsType+">", "gi.RecvChan["+goElem+"](uintptr(%s))", false)
	case types.SendOnly:
		in = g.handleIn("dyn __SendChan<"+ce.rsType+">", "gi.SendChan["+goElem+"](uintptr(%s))", false)
	}
	in.rsOwned = rsType
	return in, nil
}

// chanElem returns the element type elem of channels, generating its operations the first time.
func (g *generator) chanElem(elem types.Type) (*chanElem, error) {
	for _, ce := range g.chanElems {
		if types.Identical(ce.elem, elem) {
			return ce, nil
		}
	}
	out, in := emptyOut, emptyIn
	if !isEmptyStruct(elem) {
		var err error
		if out, err = g.out(elem, posResult); err != nil {
			return nil, fmt.Errorf("channel of %s: %w", elem, err)
		}
		// Sending needs a Rust value that converts to the element as receiving gives it.
		if in, err = g.in(elem, posParam); err != nil || in.callback != nil || in.rsOwned != out.rsType {
			in = nil
		}
	}
	n := len(g.chanElems)
	ce := &chanElem{elem: elem, rsType: out.rsType, ops: fmt.Sprintf("crate::__chans::CHAN%d", n)}
	g.chanElems = append(g.chanElems, ce)
	g.emitChanOps(ce, n, out, in)
	return ce, nil
}

// emitChanOps emits the operations of the channels of one element type.
func (g *generator) emitChanOps(ce *chanElem, n int, out *outConv, in *inConv) {
	saved := g.cur
	g.cur = "chans.go"
	defer func() { g.cur = saved }()

	goElem, docElem := g.goType(ce.elem), types.TypeString(ce.elem, (*types.Package).Name)
	base := fmt.Sprintf("%s__chan%d_", g.prefix, n)
	var rs strings.Builder

	// recv and take: the state, and the value received.
	var goOuts, rsOuts, rsLocals, rsRefs, dst, locals []string
	for j, p := range out.params {
		name := "o0" + p.suffix
		goOuts = append(goOuts, name+" *"+p.goC)
		rsOuts = append(rsOuts, name+": *mut "+p.rsFfi)
		rsLocals = append(rsLocals, fmt.Sprintf("    let mut __%s: %s = %s;\n", name, p.rsFfi, out.rsInit[j]))
		rsRefs = append(rsRefs, "&mut __"+name)
		dst = append(dst, "*"+name)
		locals = append(locals, "__"+name)
	}
	received := func(op string, goParams, rsParams, args []string, goRecv string) {
		name := g.chanExport(base+op, append(append(goParams, "state *C.int32_t"), goOuts...),
			append(append(rsParams, "state: *mut i32"), rsOuts...),
			fmt.Sprintf("\tr0, st := %s\n\t*state = C.int32_t(st)\n\tif st == gi.ChanDone {\n\t\t%s\n\t}\n", goRecv, out.goStore("r0", dst)))
		fmt.Fprintf(&rs, "pub(super) unsafe fn %s(%s) -> (i32, __Option<%s>) {\n    let mut __state: i32 = 0;\n%s", op, strings.Join(rsParams, ", "), out.rsType, strings.Join(rsLocals, ""))
		rs.WriteString(rsCall(name, append(append(args, "&mut __state"), rsRefs...)))
		fmt.Fprintf(&rs, "    (__state, if __state == 1 { __Some(unsafe { %s }) } else { __None })\n}\n", out.rsValue(locals))
	}
	received("recv", []string{"ch C.uintptr_t", "timeout C.int64_t"}, []string{"ch: usize", "timeout: i64"}, []string{"ch", "timeout"},
		fmt.Sprintf("gi.ChanRecv(gi.RecvChan[%s](uintptr(ch)), int64(timeout))", goElem))
	received("take", []string{"op C.uintptr_t"}, []string{"op: usize"}, []string{"op"},
		fmt.Sprintf("gi.Value(uintptr(op)).(*gi.RecvOp[%s]).Take()", goElem))

	name := g.chanExport(base+"start", []string{"ch, wake, data C.uintptr_t", "op *C.uintptr_t"}, []string{"ch: usize", "wake: usize", "data: usize", "op: *mut usize"},
		fmt.Sprintf("\t*op = C.uintptr_t(gi.MustHandle(gi.StartRecv(gi.RecvChan[%s](uintptr(ch)), uintptr(wake), uintptr(data))))\n", goElem))
	rs.WriteString("pub(super) unsafe fn start(ch: usize, wake: usize, data: usize) -> usize {\n    let mut __op: usize = 0;\n" +
		rsCall(name, []string{"ch", "wake", "data", "&mut __op"}) + "    __op\n}\n")

	send, startSend := "__None", "__None"
	if in != nil {
		send, startSend = fmt.Sprintf("__Some(chan%d::send)", n), fmt.Sprintf("__Some(chan%d::start_send)", n)
		var goIns, rsIns []string
		cnames := make([]string, len(in.params))
		for j, p := range in.params {
			cnames[j] = "a0" + p.suffix
			goIns = append(goIns, cnames[j]+" "+p.goC)
			rsIns = append(rsIns, cnames[j]+": "+p.rsFfi)
		}
		pre, args := in.rsArgs("value")
		// A send export takes the channel and the value (v0), then more parameters; its Rust
		// function returns the out-parameter local.
		emitSend := func(op string, goParams, rsParams []string, goStmt, params, local, result string, more []string) {
			name := g.chanExport(base+op, append(append([]string{"ch C.uintptr_t"}, goIns...), goParams...),
				append(append([]string{"ch: usize"}, rsIns...), rsParams...),
				fmt.Sprintf("\tv0 := %s\n%s", in.goValue(cnames), goStmt))
			fmt.Fprintf(&rs, "pub(super) unsafe fn %s(ch: usize, __value: &%s, %s) -> %s {\n    let value = %s;\n", op, out.rsType, params, result, in.rsBorrow("(*__value)"))
			for _, p := range pre {
				rs.WriteString("    " + p + "\n")
			}
			fmt.Fprintf(&rs, "    let mut __%s: %s = 0;\n", local, result)
			rs.WriteString(rsCall(name, append(append(append([]string{"ch"}, args...), more...), "&mut __"+local)) + "    __" + local + "\n}\n")
		}
		emitSend("send", []string{"timeout C.int64_t", "state *C.int32_t"}, []string{"timeout: i64", "state: *mut i32"},
			fmt.Sprintf("\t*state = C.int32_t(gi.ChanSend(gi.SendChan[%s](uintptr(ch)), v0, int64(timeout)))\n", goElem),
			"timeout: i64", "state", "i32", []string{"timeout"})
		emitSend("start_send", []string{"wake, data C.uintptr_t", "op *C.uintptr_t"}, []string{"wake: usize", "data: usize", "op: *mut usize"},
			fmt.Sprintf("\t*op = C.uintptr_t(gi.MustHandle(gi.StartSend(gi.SendChan[%s](uintptr(ch)), v0, uintptr(wake), uintptr(data))))\n", goElem),
			"wake: usize, data: usize", "op", "usize", []string{"wake", "data"})
	}

	name = g.chanExport(base+"close", []string{"ch C.uintptr_t", "closed *C.uint8_t"}, []string{"ch: usize", "closed: *mut u8"},
		fmt.Sprintf("\t*closed = C.uint8_t(gi.Bool(gi.ChanClose(gi.SendChan[%s](uintptr(ch)))))\n", goElem))
	rs.WriteString("pub(super) unsafe fn close(ch: usize) -> bool {\n    let mut __closed: u8 = 0;\n" +
		rsCall(name, []string{"ch", "&mut __closed"}) + "    __closed != 0\n}\n")

	name = g.chanExport(base+"make", []string{"capacity C.size_t", "ch *C.uintptr_t"}, []string{"capacity: usize", "ch: *mut usize"},
		fmt.Sprintf("\t*ch = C.uintptr_t(gi.MustHandle(make(chan %s, int(capacity))))\n", goElem))
	rs.WriteString("pub(super) unsafe fn make(capacity: usize) -> usize {\n    let mut __ch: usize = 0;\n" +
		rsCall(name, []string{"capacity", "&mut __ch"}) + "    __ch\n}\n")

	fmt.Fprintf(&g.chanRust, "\n/// The channels of `%[1]s`.\npub static CHAN%[2]d: __ChanOps<%[3]s> = __ChanOps {\n    elem: %[4]s,\n    recv: chan%[2]d::recv,\n    start: chan%[2]d::start,\n    take: chan%[2]d::take,\n    send: %[5]s,\n    start_send: %[6]s,\n    close: chan%[2]d::close,\n    make: chan%[2]d::make,\n};\n",
		docElem, n, out.rsType, rustString(docElem), send, startSend)
	fmt.Fprintf(&g.chanRust, "\nmod chan%d {\n    #[allow(unused_imports)]\n    use crate::gointerop::__private::prelude::*;\n\n%s}\n", n, indentLines(rs.String(), "    "))

	// make_chan_<elem> at the crate root.
	makeFn := g.crate.values.claim("make_chan_" + snakeCase(typeArgName(ce.elem)))
	g.crate.items["3:"+makeFn] = fmt.Sprintf("/// A new Go `chan %[1]s`, with room for `capacity` values: `make(chan %[1]s, capacity)`.\npub fn %[2]s(capacity: usize) -> __Chan<%[3]s> {\n    __Chan::__make(&%[4]s, capacity)\n}\n", docElem, makeFn, out.rsType, ce.ops)
	g.rep.count("channel element types")
}

// chanExport adds a Go export of the channel operations, which returns its status as the other
// exports do, and its Rust declaration; it returns the name of the export.
func (g *generator) chanExport(name string, goParams, rsParams []string, body string) string {
	name = g.exportName(name)
	goParams = append(goParams, "e *C.uintptr_t")
	rsParams = append(rsParams, "e: *mut usize")
	fmt.Fprintf(g.goFile(), "\n//export %s\nfunc %s(%s) (status C.int32_t) {\n\tdefer recoverPanic(&status, e)\n%s\treturn gi.StatusOK\n}\n", name, name, strings.Join(goParams, ", "), body)
	g.ffi = append(g.ffi, fmt.Sprintf("    pub fn %s(%s) -> i32;", name, strings.Join(rsParams, ", ")))
	return name
}

// rsCall is the Rust code that calls the export name with args and the error out-parameter, and
// checks for a panic.
func rsCall(name string, args []string) string {
	return fmt.Sprintf("    let mut __e: usize = 0;\n    let __s = unsafe { crate::__ffi::%s(%s) };\n    __rt::check(__s, __e);\n", name, strings.Join(append(args, "&mut __e"), ", "))
}
