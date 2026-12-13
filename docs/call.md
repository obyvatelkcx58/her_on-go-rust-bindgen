# A call

Every bound function crosses the C ABI the same way:

- the inputs are C values and handles;
- one out-parameter per result, plus one for an error handle;
- an `int32_t` status: 0 ok, 1 Go error, 2 Go panic.

Go runs the call on the calling Rust thread, which cgo attaches to the Go runtime the first time.

```mermaid
sequenceDiagram
    autonumber
    participant R as Rust: streams::slow
    participant X as Go shim: gointerop_streams__Slow
    participant G as Go: streams.Slow
    R->>X: handle of ctx, n as int64, d as int64 ns,<br/>out o0, out e
    Note over X: defer recoverPanic(status, e)
    X->>X: gi.Context(handle), int(n), gi.Duration(d)
    X->>G: Slow(ctx, n, d)
    G-->>X: r0, err
    alt err is not nil
        X-->>R: status 1, e = handle of err
        R->>R: Err(GoError), which owns the handle
    else Slow panicked
        X-->>R: status 2, e = handle of a *PanicError
        R->>R: panic with the Go value and stack
    else
        X-->>R: status 0, o0 = r0
        R->>R: Ok(o0)
    end
```

What the generator writes for it, on both sides:

```go
//export gointerop_streams__Slow
func gointerop_streams__Slow(a0 C.uintptr_t, a1 C.int64_t, a2 C.int64_t, o0 *C.int64_t, e *C.uintptr_t) (status C.int32_t) {
	defer recoverPanic(&status, e)
	v0 := gi.Context(uintptr(a0))
	v1 := int(a1)
	v2 := gi.Duration(int64(a2))
	r0, err := p_example_com_streams.Slow(v0, v1, v2)
	if err != nil {
		*e = C.uintptr_t(gi.MustHandle(err))
		return gi.StatusError
	}
	*o0 = C.int64_t(r0)
	return gi.StatusOK
}
```

```rust
pub fn slow(ctx: &__Context, n: i64, d: __Duration) -> __Result<i64, __GoError> {
    let mut __o0: i64 = 0;
    let mut __e: usize = 0;
    let __s = unsafe {
        crate::__ffi::gointerop_streams__Slow(
            __GoObject::handle(ctx).raw(), n, __rt::duration_to_go(d), &mut __o0, &mut __e,
        )
    };
    __rt::status(__s, __e)?;
    __Ok(unsafe { __o0 })
}
```

## Handles and memory

```mermaid
flowchart LR
    subgraph go["Go"]
        val["a Go value, e.g. *Summer"]
        table["runtime/cgo handle table"]
        table -->|"keeps it alive"| val
    end
    subgraph rust["Rust"]
        h["Summer(Handle): a non-zero usize"]
    end
    h -->|"refers to"| table
    h -->|"Clone: gointerop_handle_clone, a new handle"| table
    h -->|"Drop: gointerop_handle_delete"| table
```

```mermaid
flowchart LR
    rin["Rust &str, &[u8]"] -->|"pointer and length,<br/>valid during the call"| gin["Go copies them<br/>before the export returns"]
    gout["Go string, []byte result"] -->|"copied into C.malloc memory"| cmem["C memory"]
    cmem -->|"Rust copies it, then gointerop_free"| rout["Rust String, Vec#lt;u8#gt;"]
```

Go never keeps a pointer into Rust memory, and Rust never keeps one into Go memory. `gointerop::live_handles()`
counts the handles Rust holds, which is useful for finding leaks in tests.
