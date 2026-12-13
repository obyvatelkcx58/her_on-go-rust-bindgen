package gointerop

/*
#include "callback.h"
*/
import "C"

import "runtime"

// Callback is a Rust closure behind a Go func: Fn is the trampoline of its signature (a C
// function of the Rust bindings), Data the closure. Once no Go func refers to the Callback any
// more, a cleanup drops the closure in Rust.
type Callback struct {
	Fn   uintptr
	Data uintptr
}

type callbackDrop struct{ drop, data uintptr }

// NewCallback returns the Callback of a closure Rust handed over with its drop function.
func NewCallback(fn, data, drop uintptr) *Callback {
	cb := &Callback{Fn: fn, Data: data}
	runtime.AddCleanup(cb, func(d callbackDrop) {
		C.gointerop_call_drop(C.uintptr_t(d.drop), C.uintptr_t(d.data))
	}, callbackDrop{drop, data})
	return cb
}
