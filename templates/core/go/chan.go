package gointerop

/*
#include "callback.h"
*/
import "C"

import (
	"fmt"
	"sync"
	"time"
)

// The states of a channel operation for Rust.
const (
	// ChanNone: nothing received or sent, in the time given (none for a try).
	ChanNone = 0
	// ChanDone: a value received, or sent.
	ChanDone = 1
	// ChanClosed: the channel is closed (and, for a receive, drained).
	ChanClosed = 2
)

// RecvChan is the channel of the handle h to receive from: a chan T or a <-chan T.
func RecvChan[T any](h uintptr) <-chan T {
	switch c := Value(h).(type) {
	case chan T:
		return c
	case <-chan T:
		return c
	default:
		panic(fmt.Sprintf("gointerop: %T is no channel of %T to receive from", c, *new(T)))
	}
}

// SendChan is the channel of the handle h to send on: a chan T or a chan<- T.
func SendChan[T any](h uintptr) chan<- T {
	switch c := Value(h).(type) {
	case chan T:
		return c
	case chan<- T:
		return c
	default:
		panic(fmt.Sprintf("gointerop: %T is no channel of %T to send on", c, *new(T)))
	}
}

// BothChan is the chan T of the handle h.
func BothChan[T any](h uintptr) chan T {
	c, ok := Value(h).(chan T)
	if !ok {
		panic(fmt.Sprintf("gointerop: %T is no %T", Value(h), c))
	}
	return c
}

// ChanRecv receives from c: it waits for timeout nanoseconds, for ever if negative, not at all if
// 0.
func ChanRecv[T any](c <-chan T, timeout int64) (T, int32) {
	var zero T
	if timeout < 0 {
		v, ok := <-c
		return v, recvState(ok)
	}
	if timeout == 0 {
		select {
		case v, ok := <-c:
			return v, recvState(ok)
		default:
			return zero, ChanNone
		}
	}
	t := time.NewTimer(time.Duration(timeout))
	defer t.Stop()
	select {
	case v, ok := <-c:
		return v, recvState(ok)
	case <-t.C:
		return zero, ChanNone
	}
}

func recvState(ok bool) int32 {
	if ok {
		return ChanDone
	}
	return ChanClosed
}

// ChanSend sends v on c, waiting as ChanRecv does. A closed c is ChanClosed, not the panic of Go.
func ChanSend[T any](c chan<- T, v T, timeout int64) (state int32) {
	defer func() {
		if r := recover(); r != nil {
			state = ChanClosed
		}
	}()
	if timeout < 0 {
		c <- v
		return ChanDone
	}
	if timeout == 0 {
		select {
		case c <- v:
			return ChanDone
		default:
			return ChanNone
		}
	}
	t := time.NewTimer(time.Duration(timeout))
	defer t.Stop()
	select {
	case c <- v:
		return ChanDone
	case <-t.C:
		return ChanNone
	}
}

// ChanClose closes c; false if it was closed already (a panic in Go).
func ChanClose[T any](c chan<- T) (closed bool) {
	defer func() {
		if r := recover(); r != nil {
			closed = false
		}
	}()
	close(c)
	return true
}

// RecvOp is a receive Rust awaits (a Future): a goroutine receives, then calls the C function
// wake with data, once, also when the receive is cancelled.
type RecvOp[T any] struct {
	done   chan struct{}
	cancel chan struct{}
	once   sync.Once
	value  T
	state  int32
}

// StartRecv starts a receive from c.
func StartRecv[T any](c <-chan T, wake, data uintptr) *RecvOp[T] {
	op := &RecvOp[T]{done: make(chan struct{}), cancel: make(chan struct{})}
	go func() {
		select {
		case v, ok := <-c:
			op.value, op.state = v, recvState(ok)
		case <-op.cancel:
			op.state = ChanNone
		}
		close(op.done)
		C.gointerop_call_wake(C.uintptr_t(wake), C.uintptr_t(data))
	}()
	return op
}

// Take returns what the receive got, ChanNone while it runs.
func (op *RecvOp[T]) Take() (T, int32) {
	select {
	case <-op.done:
		return op.value, op.state
	default:
		var zero T
		return zero, ChanNone
	}
}

// Cancel ends a receive that is still waiting.
func (op *RecvOp[T]) Cancel() {
	op.once.Do(func() { close(op.cancel) })
}

// SendOp is a send Rust awaits (a Future): a goroutine sends, then calls the C function wake with
// data, once, also when the send is cancelled.
type SendOp struct {
	done   chan struct{}
	cancel chan struct{}
	once   sync.Once
	state  int32
}

// StartSend starts sending v on c.
func StartSend[T any](c chan<- T, v T, wake, data uintptr) *SendOp {
	op := &SendOp{done: make(chan struct{}), cancel: make(chan struct{})}
	go func() {
		op.state = sendOrCancel(c, v, op.cancel)
		close(op.done)
		C.gointerop_call_wake(C.uintptr_t(wake), C.uintptr_t(data))
	}()
	return op
}

// sendOrCancel sends v on c, unless cancel is closed first. A closed c is ChanClosed, not the
// panic of Go.
func sendOrCancel[T any](c chan<- T, v T, cancel <-chan struct{}) (state int32) {
	defer func() {
		if r := recover(); r != nil {
			state = ChanClosed
		}
	}()
	select {
	case c <- v:
		return ChanDone
	case <-cancel:
		return ChanNone
	}
}

// State is what the send did: ChanNone while it runs, or once cancelled.
func (op *SendOp) State() int32 {
	select {
	case <-op.done:
		return op.state
	default:
		return ChanNone
	}
}

// Cancel ends a send that is still waiting.
func (op *SendOp) Cancel() {
	op.once.Do(func() { close(op.cancel) })
}

//export gointerop_send_state
func gointerop_send_state(op C.uintptr_t) C.int32_t {
	return C.int32_t(Value(uintptr(op)).(*SendOp).State())
}
