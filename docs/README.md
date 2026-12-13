# How gointerop works

Diagrams of what gointerop generates, and of what happens when a program is built and when it calls Go. The
[README](../README.md) documents the commands, the settings and how Go types map to Rust.

| Page | What |
| --- | --- |
| [Overview](overview.md) | the templates, the workspace and the crates: who writes what |
| [The generator](generator.md) | a Go module in, a Go shim and Rust bindings out: the C ABI between them |
| [The Go archive](archive.md) | how the umbrella crate builds one Go archive per program and links it |
| [A call](call.md) | a Rust call through the C ABI: status, out-parameters, handles, errors, panics |
| [Callbacks](callbacks.md) | Rust closures as Go funcs, called from goroutines |
| [Async calls](async.md) | the `_async` variants: one goroutine per call, one future per goroutine |
| [Channels](channels.md) | Go channels as Rust types: blocking, timed and async |
| [Generics](generics.md) | generic Go code, bound per instance |

Two rules hold everywhere:

- **No memory is shared across a call.** Go values stay in Go, and Rust holds handles (`runtime/cgo.Handle`) to them.
  Strings and slices are copied in both directions.
- **No unwinding crosses the C ABI.** Every export recovers Go panics, and every trampoline catches Rust panics. Each
  is reported to the other side and raised again there.
