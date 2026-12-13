package gointerop

/*
#include "callback.h"
*/
import "C"

import (
	"context"
	"runtime/debug"
)

// Op is a Go call Rust awaits (a GoFuture: the _async variant of a function that takes a
// context.Context). A goroutine calls it with a context derived from the one of Rust, keeps what it
// returns until Rust takes it (R: a function of the shim that stores the results for Rust), then
// calls the C function wake with data, once, also when the call panicked or was cancelled.
type Op[R any] struct {
	done   chan struct{}
	cancel context.CancelFunc
	result R
	panic  *PanicError
}

// StartOp starts call in a goroutine and returns the handle of its Op for Rust. Nothing after the
// go statement can panic: once StartOp returns, the goroutine calls wake.
func StartOp[R any](ctx context.Context, wake, data uintptr, call func(ctx context.Context) R) uintptr {
	ctx, cancel := context.WithCancel(ctx)
	op := &Op[R]{done: make(chan struct{}), cancel: cancel}
	h := MustHandle(op)
	go op.run(ctx, wake, data, call)
	return h
}

func (op *Op[R]) run(ctx context.Context, wake, data uintptr, call func(ctx context.Context) R) {
	defer func() {
		if r := recover(); r != nil {
			op.panic = &PanicError{Value: r, Stack: string(debug.Stack())}
		}
		op.cancel()
		close(op.done)
		C.gointerop_call_wake(C.uintptr_t(wake), C.uintptr_t(data))
	}()
	op.result = call(ctx)
}

// TakeOp returns what the call of the Op of the handle h returned, once it is done (wake was
// called); it panics with the *PanicError of the call if that panicked.
func TakeOp[R any](h uintptr) R {
	op := Value(h).(*Op[R])
	<-op.done
	if op.panic != nil {
		panic(op.panic)
	}
	return op.result
}

// Cancel cancels the context of the call: Rust dropped the future.
func (op *Op[R]) Cancel() {
	op.cancel()
}

// Cancels an operation Rust awaits (an Op, a RecvOp or a SendOp): the future is dropped.
//
//export gointerop_op_cancel
func gointerop_op_cancel(op C.uintptr_t) {
	Value(uintptr(op)).(interface{ Cancel() }).Cancel()
}
