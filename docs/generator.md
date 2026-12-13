# The generator

`gointerop bindgen` (and `gointerop generate`, which runs it) reads the packages of a Go module and writes two
sides of one C ABI. The Go shim exports a C function for each bound Go function, method, field accessor and
channel operation. `bindings.rs` declares those functions and wraps them in a safe Rust API.

Both sides come from the same description of each call: its inputs, outputs, and whether it takes a
`context.Context` or returns an error. So the C signatures of the two sides always match.

```mermaid
flowchart LR
    subgraph load["load"]
        list["go list -deps -export -json<br/>with the toolchain gointerop is built with"]
        imp["go/importer: compiler export data<br/>to go/types"]
        docs["go/parser: doc comments"]
        list --> imp & docs
    end
    subgraph collect["collect"]
        objs["functions, types, methods,<br/>fields, variables, constants"]
        conv["each Go type: its C form<br/>and its Rust form"]
        extra["callback signatures, channel element types,<br/>generic instances"]
        left["left out, with the reason"]
        objs --> conv --> extra
        conv --> left
    end
    subgraph emit["emit"]
        shim["go/shim/*_pkg.go: //export functions<br/>callbacks.go, chans.go, shim.h, shim.c"]
        rs["bindings.rs: modules, types, functions,<br/>__ffi, __callbacks, __chans"]
        rep["report.json"]
    end
    load --> collect --> emit
```

## From a Go function to two sides of the C ABI

```mermaid
flowchart TD
    go["func Slow(ctx context.Context, n int, d time.Duration) (int, error)"]
    go --> c["one call description<br/>inputs: ctx handle, n int64, d int64 ns<br/>outputs: o0 int64, error handle"]
    c --> gs["Go: //export gointerop_streams__Slow<br/>(a0, a1, a2, *o0, *e) status"]
    c --> rf["Rust: extern C gointerop_streams__Slow<br/>(usize, i64, i64, *mut i64, *mut usize) -> i32"]
    rf --> api["Rust: pub fn slow(ctx: &Context, n: i64, d: Duration)<br/>-> Result#lt;i64, GoError#gt;"]
    c -->|"takes a context.Context"| as["also: Slow__start, Slow__take<br/>and pub fn slow_async(...) -> GoFuture"]
```

| Go | across the C ABI | Rust |
| --- | --- | --- |
| `int`, `float64`, `bool` | `int64_t`, `double`, `uint8_t` | `i64`, `f64`, `bool` |
| `string`, `[]byte`, `[]<number>` | pointer and length, copied | `&str`, `&[u8]` in; `String`, `Vec<u8>` out |
| struct, pointer, interface, `context.Context` | `uintptr_t` handle | a handle type, `Context` |
| `error` | handle in the error out-parameter, status 1 | `Result<_, GoError>` |
| `time.Duration` | `int64_t` nanoseconds | `Duration` |
| `time.Time` | `int64_t` seconds and `int32_t` nanoseconds | `SystemTime` |
| `func(...)` | trampoline, closure data and drop function | `impl Fn(...) + Send + Sync + 'static` |
| `chan T` | handle, and an operations table per element type | `Chan<T>`, `Receiver<T>`, `Sender<T>` |

The shim is Go code in the binding's own Go module, so the Go compiler type-checks every conversion when the
archive is built. `make test` of this repository generates the fixtures of `bindgen/testdata` and runs `go vet` on
their shims.
