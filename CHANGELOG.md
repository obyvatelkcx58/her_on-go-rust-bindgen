# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.4.0] - 2026-12-13

### Added

- `GOINTEROP_CRATE_DIR_PREFIX` of `gointerop.env`, optional: the folder of a binding crate is
  `<crates dir>/<dir prefix><lib>` (and `<dir prefix><lib>-utils`), named after its crate; without it nothing changes.

## [0.1.0] - 2026-12-13

The first release.

### Added

- `gointerop`, one command with the templates built in: `gointerop new` adds a binding to a workspace,
  `gointerop generate` writes its generated crates again, `gointerop bindgen` runs the generator alone,
  `gointerop version`.
- The generator: Rust bindings of Go modules from `go/types`, Go standard library only.
- Workspaces of their own, set up by `gointerop.env`: the core crate (its name, `links` and Go module), the umbrella
  crate, the folder and crate prefix of the bindings, and `GOINTEROP_HEADER`, a first line of every generated Rust, Go
  and C file (a copyright notice).
- Three generated crates: the **core crate**, the runtime only (Rust and Go); a **binding crate** per Go module, with
  its own Go module (`<crates dir>/<lib>/go/`: `go.mod` and `go.sum` belong to the workspace, `go/shim/` is
  generated); the **umbrella crate** a program depends on, with a Cargo feature per binding, whose build script builds
  the one Go archive of the program (a Go workspace in `OUT_DIR`, linked `+whole-archive`).
- `_async` variants of the functions and methods that take a `context.Context`: a `GoFuture` (`Send + 'static`, of
  any executor) that a goroutine wakes; dropping it cancels the context of the call, a Go panic is a Rust panic of the
  `.await`.
- Generic Go code, bound per instance: the instances of generic types the API uses, and `-instantiate` for generic
  functions and other instances.
- Go channels: `Receiver<T>`, `Sender<T>` and `Chan<T>` of the core, blocking, timed and async sends and receives
  (`recv_async`, `send_async`), `make_chan_<elem>` per element type.
- Hand-written Go code of a binding, bound as its Rust module `ext` (`go/ext/`, `-ext ./ext`).
- Go modules of local directories: `gointerop new -replace <dir>`, `go_module_version()` is `"(devel)"`.
- `gointerop generate` warns when two bindings build a shared Go module in different versions.
- Generation runs the Go toolchain gointerop is built with (the one of `go.mod`), not a newer local `go`: the output
  does not depend on the machine.
- `make dist`: the CLI for each OS and CPU of `DIST_PLATFORMS`, into `bin/dist`.
- `docs/`: how gointerop works, in Mermaid diagrams.

[0.4.0]: https://github.com/obyvatelkcx58/her_on-go-rust-bindgen/releases/tag/v0.4.0
[0.1.0]: https://github.com/obyvatelkcx58/her_on-go-rust-bindgen/releases/tag/v0.1.0
