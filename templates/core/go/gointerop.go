// Package gointerop is the Go side of the runtime of the Rust bindings (the core crate): the
// handles of the Go values Rust holds, the strings and slices copied across the C ABI, errors,
// panics, contexts, channels and the calls Rust awaits. The generated shims of the bindings call
// its functions; Rust calls its gointerop_* exports.
//
// Memory crosses the boundary in one direction only: Go copies what it returns into C memory
// (malloc), which Rust copies and frees (gointerop_free); what Rust passes is copied by Go
// before the call returns. Go values stay in Go: Rust holds handles (runtime/cgo.Handle) of them,
// so Go never keeps a pointer into Rust memory and Rust none into Go memory.
package gointerop

/*
#include <stdint.h>
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"runtime/cgo"
	"runtime/debug"
	"sync/atomic"
	"time"
	"unsafe"
)

// Status codes of the exported functions of the bindings, checked by the Rust side.
const (
	// StatusOK: the function returned.
	StatusOK = 0
	// StatusError: the Go function returned a non-nil error, whose handle is in the error
	// out-parameter.
	StatusError = 1
	// StatusPanic: the Go function panicked; the handle of its *PanicError is in the error
	// out-parameter.
	StatusPanic = 2
)

var liveHandles atomic.Int64

// NewHandle returns a handle of v for Rust, or 0 for a nil interface (a typed nil pointer gets a
// handle). Rust owns it and deletes it.
func NewHandle(v any) uintptr {
	if v == nil {
		return 0
	}
	return MustHandle(v)
}

// MustHandle returns a handle of v for Rust, even for nil: for the places where Rust always
// expects a value, such as the elements of a slice.
func MustHandle(v any) uintptr {
	liveHandles.Add(1)
	return uintptr(cgo.NewHandle(v))
}

// Value returns the value of the handle h, nil for 0. h stays valid.
func Value(h uintptr) any {
	if h == 0 {
		return nil
	}
	return cgo.Handle(h).Value()
}

// Delete deletes the handle h, if not 0.
func Delete(h uintptr) {
	if h != 0 {
		cgo.Handle(h).Delete()
		liveHandles.Add(-1)
	}
}

// Take returns the value of the handle h and deletes it: for the handles Rust hands over.
func Take(h uintptr) any {
	v := Value(h)
	Delete(h)
	return v
}

// Ptr returns the *T of the handle h, nil for 0.
func Ptr[T any](h uintptr) *T {
	if v := Value(h); v != nil {
		return v.(*T)
	}
	return nil
}

// Iface returns the value of the handle h as the interface type T, its zero value (nil) for 0.
func Iface[T any](h uintptr) T {
	var zero T
	if v := Value(h); v != nil {
		return v.(T)
	}
	return zero
}

// PtrHandle returns a handle of p for Rust, 0 for nil.
func PtrHandle[T any](p *T) uintptr {
	if p == nil {
		return 0
	}
	return MustHandle(p)
}

// ElemHandles returns the handles of the elements of s, by reference (&s[i]).
func ElemHandles[T any](s []T) []uintptr {
	handles := make([]uintptr, len(s))
	for i := range s {
		handles[i] = MustHandle(&s[i])
	}
	return handles
}

// ValueHandles returns the handles of the elements of s (pointers or interfaces), nil included.
func ValueHandles[T any](s []T) []uintptr {
	handles := make([]uintptr, len(s))
	for i := range s {
		handles[i] = MustHandle(s[i])
	}
	return handles
}

// Elems converts the n handles of Rust at p into the elements of a Go slice, nil for 0.
func Elems[T any](p unsafe.Pointer, n uintptr, elem func(h uintptr) T) []T {
	if n == 0 {
		return nil
	}
	handles := unsafe.Slice((*uintptr)(p), n)
	out := make([]T, n)
	for i, h := range handles {
		out[i] = elem(h)
	}
	return out
}

// Opt returns a pointer to a new value, nil when Rust passed None.
func Opt[T any](some bool, value func() T) *T {
	if !some {
		return nil
	}
	v := value()
	return &v
}

// Bool is a Go bool for C: 1 or 0.
func Bool(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}

// Context returns the context.Context of the handle h, context.Background() for 0.
func Context(h uintptr) context.Context {
	if h == 0 {
		return context.Background()
	}
	return Value(h).(context.Context)
}

// ContextHandle returns a handle of ctx, of context.Background() when nil.
func ContextHandle(ctx context.Context) uintptr {
	if ctx == nil {
		ctx = context.Background()
	}
	return MustHandle(ctx)
}

// Error returns the error of the handle h, nil for 0.
func Error(h uintptr) error {
	if v := Value(h); v != nil {
		return v.(error)
	}
	return nil
}

// TakeError returns the error of the handle h, nil for 0, and deletes the handle.
func TakeError(h uintptr) error {
	err := Error(h)
	Delete(h)
	return err
}

// PanicError is the error of a Go panic that ended a call of Rust: the Rust side panics with it.
type PanicError struct {
	Value any
	Stack string
}

func (e *PanicError) Error() string {
	return fmt.Sprintf("Go panic: %v\n\n%s", e.Value, e.Stack)
}

// PanicHandle returns the handle of the *PanicError of the recovered value r: r itself if it is
// one already, the panic of a goroutine that TakeOp passes on.
func PanicHandle(r any) uintptr {
	if p, ok := r.(*PanicError); ok {
		return MustHandle(p)
	}
	return MustHandle(&PanicError{Value: r, Stack: string(debug.Stack())})
}

// Sink is embedded by the result of a call of a Rust callback: the Rust side reports there that
// the callback panicked (gointerop_sink_panic), and the Go side panics with the message.
type Sink struct {
	Panicked bool
	Message  string
}

// SinkBase returns s, for gointerop_sink_panic.
func (s *Sink) SinkBase() *Sink { return s }

// Repanic panics if the Rust callback did, or the conversion of its results.
func (s *Sink) Repanic() {
	if s.Panicked {
		panic(s.Message)
	}
}

// Recover, deferred by the export that takes the results of a Rust callback, records a panic
// of their conversion for Repanic, instead of unwinding into Rust.
func (s *Sink) Recover() {
	if r := recover(); r != nil {
		s.Panicked, s.Message = true, fmt.Sprintf("Go panic converting the results of a Rust callback: %v", r)
	}
}

// CString copies s into C memory for Rust, which frees it; nil for "".
func CString(s string) (unsafe.Pointer, uintptr) {
	if len(s) == 0 {
		return nil, 0
	}
	p := C.malloc(C.size_t(len(s)))
	copy(unsafe.Slice((*byte)(p), len(s)), s)
	return p, uintptr(len(s))
}

// CBytes copies b into C memory for Rust, which frees it; nil for an empty b.
func CBytes(b []byte) (unsafe.Pointer, uintptr) {
	if len(b) == 0 {
		return nil, 0
	}
	return C.CBytes(b), uintptr(len(b))
}

// CSlice copies s into C memory for Rust, which frees it; nil for an empty s. Only for elements
// without Go pointers (numbers, bool, handles).
func CSlice[T any](s []T) (unsafe.Pointer, uintptr) {
	if len(s) == 0 {
		return nil, 0
	}
	var zero T
	p := C.malloc(C.size_t(unsafe.Sizeof(zero) * uintptr(len(s))))
	copy(unsafe.Slice((*T)(p), len(s)), s)
	return p, uintptr(len(s))
}

// CStrings copies ss into C memory for Rust, which frees both: the bytes of all strings one after
// the other, and their lengths.
func CStrings(ss []string) (data unsafe.Pointer, lens unsafe.Pointer, n uintptr) {
	if len(ss) == 0 {
		return nil, nil, 0
	}
	sizes := make([]uintptr, len(ss))
	total := 0
	for i, s := range ss {
		sizes[i] = uintptr(len(s))
		total += len(s)
	}
	if total > 0 {
		data = C.malloc(C.size_t(total))
		buf := unsafe.Slice((*byte)(data), total)
		offset := 0
		for _, s := range ss {
			offset += copy(buf[offset:], s)
		}
	}
	lens, _ = CSlice(sizes)
	return data, lens, uintptr(len(ss))
}

// GoString copies the n bytes at p (Rust memory) into a Go string.
func GoString(p unsafe.Pointer, n uintptr) string {
	if n == 0 {
		return ""
	}
	return string(unsafe.Slice((*byte)(p), n))
}

// GoBytes copies the n bytes at p (Rust memory) into a Go slice, nil for 0.
func GoBytes(p unsafe.Pointer, n uintptr) []byte {
	if n == 0 {
		return nil
	}
	return append([]byte(nil), unsafe.Slice((*byte)(p), n)...)
}

// GoSlice copies the n elements at p (Rust memory) into a Go slice, nil for 0.
func GoSlice[T any](p unsafe.Pointer, n uintptr) []T {
	if n == 0 {
		return nil
	}
	return append([]T(nil), unsafe.Slice((*T)(p), n)...)
}

// CByteSlices copies bs into C memory for Rust as CStrings copies strings.
func CByteSlices(bs [][]byte) (data unsafe.Pointer, lens unsafe.Pointer, n uintptr) {
	if len(bs) == 0 {
		return nil, nil, 0
	}
	sizes := make([]uintptr, len(bs))
	total := 0
	for i, b := range bs {
		sizes[i] = uintptr(len(b))
		total += len(b)
	}
	if total > 0 {
		data = C.malloc(C.size_t(total))
		buf := unsafe.Slice((*byte)(data), total)
		offset := 0
		for _, b := range bs {
			offset += copy(buf[offset:], b)
		}
	}
	lens, _ = CSlice(sizes)
	return data, lens, uintptr(len(bs))
}

// GoByteSlices copies the n byte slices Rust passed: their addresses at ptrs, lengths at lens.
func GoByteSlices(ptrs unsafe.Pointer, lens unsafe.Pointer, n uintptr) [][]byte {
	if n == 0 {
		return nil
	}
	// Pointers to Rust memory, which the garbage collector ignores.
	addresses := unsafe.Slice((*unsafe.Pointer)(ptrs), n)
	sizes := unsafe.Slice((*uintptr)(lens), n)
	out := make([][]byte, n)
	for i := range out {
		out[i] = GoBytes(addresses[i], sizes[i])
	}
	return out
}

// GoArray copies the array A of numbers Rust passed at p (a [T; N] of Rust has the length of A).
func GoArray[A any](p unsafe.Pointer, n uintptr) A {
	var a A
	if p != nil && n > 0 {
		a = *(*A)(p)
	}
	return a
}

// GoStrings copies the n strings of Rust (the addresses ptrs and lengths lens of their bytes).
func GoStrings(ptrs unsafe.Pointer, lens unsafe.Pointer, n uintptr) []string {
	if n == 0 {
		return nil
	}
	// Pointers to Rust memory, which the garbage collector ignores.
	addresses := unsafe.Slice((*unsafe.Pointer)(ptrs), n)
	sizes := unsafe.Slice((*uintptr)(lens), n)
	out := make([]string, n)
	for i := range out {
		out[i] = GoString(addresses[i], sizes[i])
	}
	return out
}

// GoHandles copies the n handles at p (Rust memory).
func GoHandles(p unsafe.Pointer, n uintptr) []uintptr {
	return GoSlice[uintptr](p, n)
}

// Duration converts nanoseconds of Rust into a time.Duration.
func Duration(ns int64) time.Duration { return time.Duration(ns) }

// Time converts the seconds and nanoseconds since the Unix epoch of Rust into a time.Time.
func Time(sec int64, nsec int32) time.Time { return time.Unix(sec, int64(nsec)) }

// TimeParts converts t into seconds and nanoseconds since the Unix epoch, for Rust.
func TimeParts(t time.Time) (int64, int32) { return t.Unix(), int32(t.Nanosecond()) }

// ModuleVersion returns the version of the Go module path linked into the archive, "" if none,
// "(devel)" if go.mod replaces it with a local directory.
func ModuleVersion(path string) string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, dep := range info.Deps {
		if dep.Path == path {
			if dep.Replace == nil {
				return dep.Version
			}
			if dep.Replace.Version == "" {
				return "(devel)"
			}
			return dep.Replace.Version
		}
	}
	return ""
}

func setString(s string, out *unsafe.Pointer, outLen *C.size_t) {
	p, n := CString(s)
	*out, *outLen = p, C.size_t(n)
}

func flag(b bool) C.uint8_t {
	if b {
		return 1
	}
	return 0
}

//export gointerop_free
func gointerop_free(p unsafe.Pointer) {
	C.free(p)
}

//export gointerop_handle_delete
func gointerop_handle_delete(h C.uintptr_t) {
	Delete(uintptr(h))
}

//export gointerop_handle_clone
func gointerop_handle_clone(h C.uintptr_t) C.uintptr_t {
	return C.uintptr_t(MustHandle(Value(uintptr(h))))
}

//export gointerop_handles_live
func gointerop_handles_live() C.int64_t {
	return C.int64_t(liveHandles.Load())
}

// Verbs of gointerop_handle_format.
const (
	formatValue  = 0 // %v
	formatFields = 1 // %+v
	formatType   = 2 // %T
)

//export gointerop_handle_format
func gointerop_handle_format(h C.uintptr_t, verb C.int32_t, out *unsafe.Pointer, outLen *C.size_t) {
	v := Value(uintptr(h))
	format := "%v"
	switch verb {
	case formatFields:
		format = "%+v"
	case formatType:
		format = "%T"
	}
	setString(fmt.Sprintf(format, v), out, outLen)
}

//export gointerop_error_new
func gointerop_error_new(p unsafe.Pointer, n C.size_t) C.uintptr_t {
	return C.uintptr_t(MustHandle(errors.New(GoString(p, uintptr(n)))))
}

//export gointerop_error_message
func gointerop_error_message(h C.uintptr_t, out *unsafe.Pointer, outLen *C.size_t) {
	err := Error(uintptr(h))
	if err == nil {
		setString("<nil>", out, outLen)
		return
	}
	setString(err.Error(), out, outLen)
}

//export gointerop_error_is
func gointerop_error_is(h, target C.uintptr_t) C.uint8_t {
	return flag(errors.Is(Error(uintptr(h)), Error(uintptr(target))))
}

//export gointerop_error_unwrap
func gointerop_error_unwrap(h C.uintptr_t) C.uintptr_t {
	return C.uintptr_t(NewHandle(errors.Unwrap(Error(uintptr(h)))))
}

//export gointerop_error_is_panic
func gointerop_error_is_panic(h C.uintptr_t) C.uint8_t {
	_, ok := Value(uintptr(h)).(*PanicError)
	return flag(ok)
}

//export gointerop_sink_panic
func gointerop_sink_panic(h C.uintptr_t, p unsafe.Pointer, n C.size_t) {
	sink := Value(uintptr(h)).(interface{ SinkBase() *Sink }).SinkBase()
	sink.Panicked, sink.Message = true, "Rust panic in a callback: "+GoString(p, uintptr(n))
}

//export gointerop_context_background
func gointerop_context_background() C.uintptr_t {
	return C.uintptr_t(MustHandle(context.Background()))
}

//export gointerop_context_with_cancel
func gointerop_context_with_cancel(parent C.uintptr_t, cancel *C.uintptr_t) C.uintptr_t {
	ctx, cancelFunc := context.WithCancel(Context(uintptr(parent)))
	*cancel = C.uintptr_t(MustHandle(cancelFunc))
	return C.uintptr_t(MustHandle(ctx))
}

//export gointerop_context_with_timeout
func gointerop_context_with_timeout(parent C.uintptr_t, ns C.int64_t, cancel *C.uintptr_t) C.uintptr_t {
	ctx, cancelFunc := context.WithTimeout(Context(uintptr(parent)), time.Duration(ns))
	*cancel = C.uintptr_t(MustHandle(cancelFunc))
	return C.uintptr_t(MustHandle(ctx))
}

//export gointerop_context_cancel
func gointerop_context_cancel(cancel C.uintptr_t) {
	Value(uintptr(cancel)).(context.CancelFunc)()
}

//export gointerop_context_err
func gointerop_context_err(h C.uintptr_t) C.uintptr_t {
	return C.uintptr_t(NewHandle(Context(uintptr(h)).Err()))
}

//export gointerop_context_wait
func gointerop_context_wait(h C.uintptr_t, ns C.int64_t) C.uint8_t {
	timer := time.NewTimer(time.Duration(ns))
	defer timer.Stop()
	select {
	case <-Context(uintptr(h)).Done():
		return 1
	case <-timer.C:
		return 0
	}
}

//export gointerop_any_string
func gointerop_any_string(p unsafe.Pointer, n C.size_t) C.uintptr_t {
	return C.uintptr_t(MustHandle(GoString(p, uintptr(n))))
}

//export gointerop_any_bytes
func gointerop_any_bytes(p unsafe.Pointer, n C.size_t) C.uintptr_t {
	return C.uintptr_t(MustHandle(GoBytes(p, uintptr(n))))
}

//export gointerop_any_int64
func gointerop_any_int64(v C.int64_t) C.uintptr_t {
	return C.uintptr_t(MustHandle(int64(v)))
}

//export gointerop_any_uint64
func gointerop_any_uint64(v C.uint64_t) C.uintptr_t {
	return C.uintptr_t(MustHandle(uint64(v)))
}

//export gointerop_any_float64
func gointerop_any_float64(v C.double) C.uintptr_t {
	return C.uintptr_t(MustHandle(float64(v)))
}

//export gointerop_any_bool
func gointerop_any_bool(v C.uint8_t) C.uintptr_t {
	return C.uintptr_t(MustHandle(v != 0))
}

//export gointerop_any_as_string
func gointerop_any_as_string(h C.uintptr_t, out *unsafe.Pointer, outLen *C.size_t) C.uint8_t {
	s, ok := Value(uintptr(h)).(string)
	if ok {
		setString(s, out, outLen)
	}
	return flag(ok)
}

//export gointerop_any_as_bytes
func gointerop_any_as_bytes(h C.uintptr_t, out *unsafe.Pointer, outLen *C.size_t) C.uint8_t {
	b, ok := Value(uintptr(h)).([]byte)
	if ok {
		p, n := CBytes(b)
		*out, *outLen = p, C.size_t(n)
	}
	return flag(ok)
}

// Any signed integer kind, int64 included; false for a uint64 above math.MaxInt64.
//
//export gointerop_any_as_int64
func gointerop_any_as_int64(h C.uintptr_t, out *C.int64_t) C.uint8_t {
	switch v := Value(uintptr(h)).(type) {
	case int:
		*out = C.int64_t(v)
	case int8:
		*out = C.int64_t(v)
	case int16:
		*out = C.int64_t(v)
	case int32:
		*out = C.int64_t(v)
	case int64:
		*out = C.int64_t(v)
	case uint8:
		*out = C.int64_t(v)
	case uint16:
		*out = C.int64_t(v)
	case uint32:
		*out = C.int64_t(v)
	case uint:
		if uint64(v) > 1<<63-1 {
			return 0
		}
		*out = C.int64_t(v)
	case uint64:
		if v > 1<<63-1 {
			return 0
		}
		*out = C.int64_t(v)
	default:
		return 0
	}
	return 1
}

//export gointerop_any_as_float64
func gointerop_any_as_float64(h C.uintptr_t, out *C.double) C.uint8_t {
	switch v := Value(uintptr(h)).(type) {
	case float32:
		*out = C.double(v)
	case float64:
		*out = C.double(v)
	default:
		return 0
	}
	return 1
}

//export gointerop_any_as_bool
func gointerop_any_as_bool(h C.uintptr_t, out *C.uint8_t) C.uint8_t {
	b, ok := Value(uintptr(h)).(bool)
	if ok {
		*out = flag(b)
	}
	return flag(ok)
}

//export gointerop_go_version
func gointerop_go_version(out *unsafe.Pointer, outLen *C.size_t) {
	setString(runtime.Version(), out, outLen)
}

//export gointerop_module_version
func gointerop_module_version(p unsafe.Pointer, n C.size_t, out *unsafe.Pointer, outLen *C.size_t) {
	setString(ModuleVersion(GoString(p, uintptr(n))), out, outLen)
}

//export gointerop_gc
func gointerop_gc() {
	runtime.GC()
}
