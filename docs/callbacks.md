# Callbacks

A Go `func` parameter or field takes a Rust closure. The generator writes one trampoline per func signature: an
`extern "C" fn` in Rust, generic over the closure type. It also writes a C helper in the shim, because Go cannot call
a C function pointer directly.

Results come back through a second export (`_return`) while the trampoline is still running. Go copies them out of
Rust memory there, before the trampoline returns, so nothing has to be allocated for the other side.

```mermaid
sequenceDiagram
    participant R as Rust: handler.set_holding_registers(f)
    participant S as Go shim
    participant G as a goroutine of go-modbus
    participant C as C helper: gointerop_modbus__cb3_call
    participant T as Rust trampoline: __cb3 of F
    R->>S: fn = trampoline of F, data = Box of f,<br/>drop = drop_callback of F
    S->>S: newCb3: gi.NewCallback(fn, data, drop),<br/>a Go func that calls it
    Note over G: later, on any goroutine
    G->>S: func(ctx, req)
    S->>S: res = new(cb3Result), sink = handle of res,<br/>arguments as C values
    S->>C: fn, data, arguments, sink
    C->>T: the function pointer fn
    T->>T: catch_unwind: f(Context, HoldingRegistersRequest)
    T->>S: gointerop_modbus__cb3_return(sink, results or error)
    S->>S: res.r0, res.err: Go copies of the results
    T-->>C: return
    C-->>S: return
    S->>S: res.Repanic(): a Go panic if f panicked
    S-->>G: r0, err
```

```mermaid
flowchart TD
    gc["no Go func refers to the Callback any more:<br/>the Go garbage collector frees it"] --> cleanup["runtime.AddCleanup runs:<br/>gointerop_call_drop(drop, data)"]
    cleanup --> drop["drop_callback of F: Box::from_raw(data), dropped"]
```

## Panics, both ways

```mermaid
flowchart LR
    rp["Rust panic in f"] -->|"catch_unwind in run_callback"| sink["gointerop_sink_panic:<br/>the message into the sink"]
    sink --> gp["Repanic: Go panic in the Go func"]
    gp -->|"in a call from Rust"| exp["recoverPanic of the export: status 2"]
    exp --> rp2["Rust panic of the call"]
    gp -->|"on a goroutine the library started"| crash["a Go panic: recovered by the library,<br/>or the process ends, as in Go"]
```

The closure is `Fn + Send + Sync + 'static` because Go may call it from any of its threads, several times at once,
for as long as Go keeps the func.
