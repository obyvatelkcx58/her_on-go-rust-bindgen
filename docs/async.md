# Async calls

A function or method that takes a `context.Context` also gets an `_async` variant, which returns a
`GoFuture<T>`. A goroutine runs the call and wakes the future when it returns, so no Rust thread blocks and any
executor works.

- The Go arguments are copied before the variant returns, so the future borrows nothing and is `Send + 'static`.
- The call starts when the variant is called, not when the future is first polled.
- The results stay in Go until the future takes them.

```mermaid
sequenceDiagram
    participant R as Rust: slow_async(ctx, 21, d)
    participant F as GoFuture
    participant X as Go shim: Slow__start, Slow__take
    participant O as Go: the goroutine of the Op
    participant G as Go: streams.Slow
    R->>F: GoFuture::__start(start, take)
    F->>F: Arc of Wake: wake fn, data = Arc::into_raw
    F->>X: Slow__start(ctx, n, d, wake, data, out op, out e)
    X->>X: convert and copy the arguments
    X->>O: gi.StartOp: context.WithCancel(ctx), go op.run
    X-->>F: status 0, op = handle of the Op
    F-->>R: the future
    O->>G: Slow(derived ctx, n, d)
    G-->>O: r0, err
    O->>O: op.result = a closure that writes r0, err for Rust
    O->>F: C gointerop_call_wake(wake, data): done, waker.wake()
    Note over R,F: the executor polls again
    F->>X: Slow__take(op, out o0, out e)
    X->>X: gi.TakeOp: op.result(o0, e)
    X-->>F: status, o0, e
    F-->>R: Poll::Ready(Ok(42))
```

## One generic Op for every signature

`gi.StartOp[R]` and `gi.TakeOp[R]` are generic over `R`, the type of a closure that writes the results into the
out-parameters of the take export. The goroutine stores that closure, so the runtime never needs to know a result
type. Each function gets just a start export and a take export of a few lines:

```go
*op = C.uintptr_t(gi.StartOp(v0, uintptr(wake), uintptr(data), func(ctx context.Context) func(o0 *C.int64_t, e *C.uintptr_t) C.int32_t {
	r0, err := p_example_com_streams.Slow(ctx, v1, v2)
	return func(o0 *C.int64_t, e *C.uintptr_t) C.int32_t {
		if err != nil {
			*e = C.uintptr_t(gi.MustHandle(err))
			return gi.StatusError
		}
		*o0 = C.int64_t(r0)
		return gi.StatusOK
	}
}))
```

`Slow__take` is then `return gi.TakeOp[func(o0 *C.int64_t, e *C.uintptr_t) C.int32_t](uintptr(op))(o0, e)`.

## Dropping the future, and panics

```mermaid
flowchart TD
    drop["the future is dropped before it is ready"] --> clear["Wake::clear: no waker left to call"]
    clear --> cancel["gointerop_op_cancel(op):<br/>cancels the derived context"]
    cancel --> ends["the Go function sees ctx.Done() and returns"]
    ends --> wake["the goroutine calls wake once:<br/>the Arc reference is given back"]
    drop --> handle["the handle of the Op is deleted:<br/>Go collects it, results included"]
```

```mermaid
flowchart LR
    gp["Go panic in the call"] -->|"recover in op.run"| store["op.panic = *PanicError, with the stack"]
    store --> w["wake, as for a return"]
    w --> take["the take export: TakeOp panics again with the same *PanicError"]
    take -->|"recoverPanic: PanicHandle keeps it"| st["status 2"]
    st --> rp["Rust panic in Future::poll"]
```

`wake` runs exactly once for every goroutine that `StartOp` starts, including after a panic or a cancellation.
This is what makes the `Arc` reference handed to Go sound. If the start export itself panics before the goroutine
exists, Rust takes the reference back (`Wake::forget_go`).
