# gointerop: Rust bindings of Go modules

gointerop generates Rust bindings of Go modules, for a Rust program that calls Go code (Rust is the host). It is
one command, `gointerop`, written in Go with its standard library only:

- `bindgen/`, the generator: it reads the packages of a Go module with `go/types` and writes the Go side of the
  bindings (cgo exports, the shim) and the Rust side that calls them;
- `templates/core/`, the core crate of a workspace: the runtime of the bindings, in Rust and in Go;
- `templates/binding/`, the crate of one binding, with its Go module (the shim, hand-written Go code);
- `templates/umbrella/`, the crate a program depends on: a Cargo feature per binding, and the build script that
  builds the one Go archive of the program.

The templates are part of the command (`embed`). The bindings live in a **workspace**, a Cargo workspace of their own,
which commits what gointerop generated for it and builds without gointerop. [docs/](docs/README.md) shows how it all
works, in diagrams: the generated C ABI, calls, callbacks, async calls, channels, generics and the Go archive.

## Install

```bash
GOTOOLCHAIN=go1.26.12 go install github.com/obyvatelkcx58/her_on-go-rust-bindgen/cmd/gointerop@latest
```

`GOTOOLCHAIN` is the toolchain of `go.mod`: `go install` builds with the local `go` otherwise.

Each [release](https://github.com/obyvatelkcx58/her_on-go-rust-bindgen/releases) also has an executable per OS and CPU.
From a checkout of this repository:

```bash
make build     # bin/gointerop
make install   # go install: into the bin folder of go
make dist      # bin/dist/gointerop-<os>-<arch>: an executable per OS and CPU, to hand out prebuilt
```

They build with the Go toolchain of `go.mod` (downloaded once by a `go` 1.21+), also when the local `go` is newer:
gointerop runs the toolchain it is built with to read the Go packages, and its output must not depend on the machine
(it warns when it is built with another one). A prebuilt gointerop still needs a `go` 1.21+ and rustfmt to generate.
A workspace can build it from a checkout of this repository instead, as in
[A workspace Makefile](#a-workspace-makefile).

## A workspace

The files a workspace writes itself:

| File | What |
| --- | --- |
| `gointerop.env` | its settings, `KEY=value` lines (make can include it), see below |
| `Cargo.toml` | `[workspace]` with the members (`crates/*`), `[workspace.package]` (`version`, `edition`, `license`, `rust-version`, `authors`: the generated crates inherit them), `[workspace.lints]` and `[workspace.dependencies]` with the core crate (`<core crate> = { version = "=<version>", path = "<core dir>" }`); gointerop adds the umbrella crate and the bindings next to it |
| `<crates dir>/<lib>/bindgen.env` | the settings of a binding: its Go module, version and generator arguments (`gointerop new` writes it) |
| `<crates dir>/<lib>/go/go.mod`, `go.sum` | the Go module of a binding: the version of the bound Go module and of what it requires (`gointerop new` creates it, `go get` changes it) |
| `<crates dir>/<lib>/go/ext/` | hand-written Go code of a binding, see [Hand-written Go code](#hand-written-go-code) |
| `<crates dir>/<lib>-utils/` | hand-written Rust code on top of a binding: helpers, tests, examples |

```bash
# gointerop.env
GOINTEROP_CORE_DIR=crates/my-gointerop-core    # the core crate
GOINTEROP_CORE_CRATE=my_gointerop_core          # its name
GOINTEROP_CORE_LINKS=my_gointerop               # its `links` (default: its name)
GOINTEROP_CORE_GO_MODULE=my/gointerop           # the Go module of the runtime (the bindings: my/gointerop/<lib>)
GOINTEROP_UMBRELLA_DIR=crates/my-go             # the umbrella crate
GOINTEROP_UMBRELLA_CRATE=my_go                  # its name
GOINTEROP_CRATES_DIR=crates                     # <crates dir>/<lib> is a binding
GOINTEROP_CRATE_PREFIX=my_go_                   # ... the crate <prefix><lib>
GOINTEROP_CRATE_DIR_PREFIX=my-go-               # optional: <crates dir>/<dir prefix><lib> is a binding instead
GOINTEROP_HEADER=Copyright 2026 Example.        # optional: the first line, as a comment, of the generated Rust, Go and C files
```

With `GOINTEROP_CRATE_DIR_PREFIX` the folder of a binding is named as its crate: `<crates dir>/<dir prefix><lib>/`,
and `<crates dir>/<dir prefix><lib>-utils/` the hand-written code on top of it; `<lib>` alone still names the Cargo
feature, the module of the umbrella crate, the Go module of the binding and `target/gointerop/<lib>`. `gointerop
generate` refuses a binding folder without the prefix (one of before the setting) and names the folder it moves to.

What gointerop generates there, which is never edited by hand:

- the core crate `<core dir>/`, from `templates/core`: the Rust runtime (`src/`) and the Go runtime (`go/`);
- `<crates dir>/<lib>/`, the crate of a binding (but for `bindgen.env`, `go/go.mod`, `go/go.sum` and `go/ext/`):
  `src/bindings.rs` and the shim `go/shim/` from the generator, the rest from `templates/binding`;
- the umbrella crate `<umbrella dir>/`, from `templates/umbrella`: a Cargo feature and a module per binding, the core
  as its module `gointerop`, and the build script of the Go archive.

## Commands

They run in the root of the workspace (the folder of its `gointerop.env`), or with `-C <workspace>`:

```bash
gointerop new [-replace <dir>] <lib> <go module> <version> [<generator argument>...]
gointerop generate [<lib>...]
gointerop bindgen <generator argument>...      # the generator alone: gointerop bindgen -help
gointerop version
```

`gointerop new` adds a binding, or binds another version or other packages: it writes `<crates dir>/<lib>/bindgen.env`,
creates the Go module `go/go.mod` of the binding when missing, requires the module there (`go get`), adds the
workspace dependency `<prefix><lib>` and generates the workspace. `<lib>` names the folder and the crate (after their
prefixes), the Cargo feature and the module of the umbrella crate. The generator arguments go to its `bindgen.env`:

```bash
gointerop new mylib example.com/mylib v1.2.3 -package . -package client -instantiate 'client.Get[string]'
```

```bash
# bindgen.env
GO_MODULE=example.com/mylib
GO_MODULE_VERSION=v1.2.3

# The arguments of the generator, an option and its value per line (`gointerop bindgen -help`).
-package .
-package client
-instantiate client.Get[string]
```

`gointerop generate` writes the core crate, the bindings (all of them, or the given ones) and the umbrella crate again
from their `bindgen.env`, after a change of gointerop or of a Go module of a local directory; it writes only the files
that change, and removes the generated files that are no more. `target/gointerop/<lib>/report.json` lists what the
generator bound, and what it left out with the reason.

The Go archive of a program is built from the Go modules of all its bindings: a Go module two of them require is
built in one version, the newest either requires (minimal version selection). `gointerop generate` warns when the
`go.mod` of two bindings require different versions of one, as the older binding then runs on a version it is not
generated from: `go get <module>@<version>` in its `go/` aligns them.

### A workspace Makefile

A target per binding keeps its arguments: it generates the binding again, for the next version of the module. The CLI
can come from a checkout of this repository, or from `make dist`:

```make
include gointerop.env

GOINTEROP_ENGINE ?= ../gointerop
GOINTEROP := target/bin/gointerop
MYLIB_VERSION ?= v1.2.3

gointerop:
	$(MAKE) -s -C $(GOINTEROP_ENGINE) build BIN=$(abspath $(GOINTEROP))

bindings: gointerop
	$(GOINTEROP) generate $(LIB)

generate-mylib-bindings: gointerop
	set -f; $(GOINTEROP) new mylib example.com/mylib $(MYLIB_VERSION) -package . -package client
```

(`set -f`: the `[...]` of `-instantiate` are no globs.)

### A Go module that is not on a module proxy

A Go module of a local directory (or one a proxy does not have) takes `-replace <dir>` (relative to the workspace),
a `replace` directive in the `go.mod` of the binding:

```bash
gointerop new -replace greetings greetings example.com/greetings v0.0.1 -package .
```

Its version is the one `go.mod` requires (`v0.0.1`), its code the one of the directory: `go_module_version()` of the
binding is `"(devel)"`.

## Using the bindings

A program depends on the umbrella crate, with a Cargo feature per binding it uses, never on the binding crates:

```toml
[dependencies]
my_go = { version = "...", features = ["mylib"] }
```

```rust
use my_go::{gointerop::Context, mylib};
```

## Go toolchain

Building a program needs Go 1.21+ with cgo and a C compiler (gcc or clang). The build script of the umbrella crate
compiles the Go runtime and the Go code of the bindings of the enabled features into one C archive
(`go build -buildmode=c-archive`), in a Go workspace of their modules, with the newest toolchain their `go.mod` pin
(`toolchain` line), which an older `go` downloads (`GOTOOLCHAIN=auto`). The Go modules come from the module proxy as
in any Go build (`GOPROXY`, `GOPRIVATE`). The core and binding crates build no Go code: they compile without Go.

A process runs one Go runtime: two Go archives cannot be linked into one binary. That is why one crate, the umbrella
crate, builds the archive of all bindings, and the `links` keys of the core and the umbrella crate keep a second one
out of a dependency graph ([docs/archive.md](docs/archive.md)).

## The generator

| Argument | What |
| --- | --- |
| `-package <dir>` | a package of the module to bind, relative to its root (`.` is the root); default: all but the internal and main ones |
| `-extern <package>.<Name>` | a function, variable, constant or type of another module or the standard library to bind as well, a type with its members |
| `-instantiate <package>.<Name>[<type arguments>][=<Rust name>]` | an instance of a generic function or type, see [Generics](#generics) |
| `-blocklist-name <Name>` | a Go name to leave out everywhere |
| `-ext ./ext` | the hand-written Go package of the binding; `gointerop generate` passes it when `<crates dir>/<lib>/go/ext` has Go files |
| `-header <text>` | the first line of the generated files, as a comment; `gointerop generate` passes `GOINTEROP_HEADER` |

| Go | Rust |
| --- | --- |
| package `<module>/a/b` | module `a::b`; the root package is the crate root, the packages of other modules are under `go::` |
| struct, interface, other types | handle of the Go value: `Clone` copies the handle; a field getter refers into the Go value, a setter copies |
| named number, bool or string, named slice or array of numbers | newtype by value, e.g. `pub struct Code(pub u8)` |
| `error`, `(T, error)` | `GoError`, `Result<T, GoError>`; error types convert into `GoError` and back (`T::from_error`, `errors.As`) |
| `context.Context`, `time.Duration`, `time.Time` | `gointerop::Context`, `std::time::Duration`, `std::time::SystemTime`; a function or method that takes a `context.Context` has an `_async` variant too, see [Threads and async](#threads-and-async) |
| `string`, `[]byte`, `[]string`, `[][]byte`, `[]<number>` | copied: `&str` / `String`, `&[u8]` / `Vec<u8>`, ... |
| `*T` | `Option<T>` where Go may return nil; `T` next to an error and from a `New...` function |
| `func` parameters and fields | Rust closures (`Fn + Send + Sync + 'static`) that Go calls from its goroutines |
| `any`, interface parameters | `&dyn GoObject` (any handle); `GoAny` results, `T::from_any` / `GoAny::downcast` |
| `<-chan T`, `chan<- T`, `chan T` | `gointerop::Receiver<T>`, `Sender<T>`, `Chan<T>`, see [Channels](#channels) |
| `Box[int]` (an instance of a generic type) | a type of its own: `BoxInt` |
| panic | Rust panic, also one raised in a callback |

A type of an internal package that the API re-exports by an alias (`type Code = proto.Code`) is bound at the alias.
Maps and func values returned to Rust are left out, and so is the API of other modules (`net/http.Server`, ...) unless
the binding names it with `-extern`. Go code of [`go/ext`](#hand-written-go-code) can give Rust what is left out.

### Generics

Generic Go code is bound per instance. An instance of a generic type that the API uses is a Rust type of its own,
named after its type arguments, with the methods and fields of that instance: `codec.Codec[float32]`, the result of a
`codec.NewFloat32Codec`, is `codec::CodecFloat32`. A generic function, or an instance the API does not use, takes
`-instantiate`:

```bash
-instantiate 'codec.Read[float32]'              # codec::read_float32(...)
-instantiate 'Zip[string,int]'                  # a function of the root package: zip_string_int
-instantiate 'Box[time.Duration]=DurationBox'   # a type, with a Rust name of its own
```

The type arguments name predeclared types (`float32`, `[]byte`, `any`), types of the package (`Event`, `*Event`) and
`pkgname.Type` of a package that the package imports or that is bound (`time.Time`, `net.IP`). `byte` and `uint8`
are one instance. A generic type or function that has no instance is listed in the report.

### Channels

A Go channel is a handle of a Rust type of the core, by its direction: `<-chan T` a `Receiver<T>`, `chan<- T` a
`Sender<T>`, `chan T` a `Chan<T>` (both); `T` is the Rust type of the elements, `()` for `struct{}`.

```rust
let events = mylib::events(&["a", "b"]);      // <-chan Event
for event in &events {                        // until Go closes the channel
    println!("{}", event.name());
}
let words = mylib::make_chan_string(0);       // make(chan string, 0): a Chan<String>
let upper = mylib::upper(&words);             // a parameter <-chan string takes a Receiver or a Chan
words.send("go".into())?;                     // blocks until Go receives, Err(Closed) once closed
assert_eq!(upper.recv_timeout(Duration::from_secs(1)), Ok("GO".to_string()));
words.close();
let next = upper.recv_async().await;          // a Future: None once closed and drained
words.send_async("rust".into()).await?;       // a Future as well
```

`recv`, `send` and `iter` block the calling thread as in Go; `try_recv`, `try_send` don't, `recv_timeout` and
`send_timeout` wait up to a timeout. A send on a closed channel is an `Err`, not the panic of Go, and `close` of a closed
one is `false`. A nil Go channel blocks for ever, as in Go. `make_chan_<elem>(capacity)` at the crate root makes a
channel of each element type the API uses, for the Go functions that take one. A channel whose elements Rust gets
differently from how it gives them (interfaces, errors: `Option<GoError>` out, `&GoError` in) receives only.

## Threads and async

- **A Go call blocks the calling Rust thread** until Go returns, like any Go function. Go runs the call on that
  thread (cgo attaches it to the Go runtime once); while the call waits (network, channel), the thread sleeps and Go
  goes on with its other goroutines on its own threads.
- **The `_async` variant** of a function or method that takes a `context.Context` blocks no thread: it returns a
  `gointerop::GoFuture`, `Send + 'static`, of any executor. Go copies the arguments and runs the call in a goroutine,
  started by the variant (not by the first poll), which wakes the future once it returns; the results stay in Go
  until the future takes them. Dropping the future cancels the context of the call (derived from the one given), a Go
  panic in the call is a Rust panic of the `.await` ([docs/async.md](docs/async.md)). A Go call that waits and takes
  no context belongs on a blocking thread in an async runtime (`tokio::task::spawn_blocking`), not on a worker.
- **Go calls Rust closures on its own threads**, from its goroutines: they are `Send + Sync + 'static`. A Rust panic
  in a closure is a Go panic in the Go func: during a call from Rust, the export of the call recovers it and Rust gets
  it as a panic of the call; on a goroutine the Go library started itself, it is a panic of that goroutine (a
  `net/http` server recovers the panics of its handlers, unrecovered ones end the process). No unwinding crosses the C
  ABI.
- **No memory is shared across a call.** Go copies what Rust passes before the call returns, and Rust copies what Go
  returns: Go never keeps a pointer into Rust memory, Rust never one into Go memory. Go values stay in Go, Rust holds
  `runtime/cgo` handles of them, which keep them alive (`gointerop::live_handles()` counts them).
- **`recv_async` and `send_async` are futures that a goroutine wakes.** A ready value needs no goroutine. Otherwise a
  goroutine receives (or sends) and keeps the value in Go until the future takes it; it only holds a reference count
  of the waker of the future, which it gives back by waking it, once. So dropping the future at any time (`select!`,
  a timeout) is safe: it stops the goroutine, though a value received at that moment is lost.
- **A panic of a goroutine that the Go library starts itself** ends the process, as in any Go program: no export runs
  there to recover it.

## Hand-written Go code

What the generated bindings cannot do takes Go code: a Go type that implements an interface of the module (Rust cannot
implement one), accessors of a map, Go values that reflection decodes into. It goes to the Go package
`<crates dir>/<lib>/go/ext/` (`package ext`), in the Go module of the binding: compiled into the archive with its shim
and published with the binding crate. `gointerop generate` binds it as the module `ext` of the binding crate, like a
package of the module, and never deletes it. It imports the bound modules, the standard library and what the `go.mod`
of the binding requires already.

## Notes

- A binding has its own types, without members, for the types of another bound module that its API uses
  (`go::example_com::other::Client`). They are handles of the same Go values: `GoType::from_any` converts them.
- A value that holds a lock (`sync.Mutex`, atomics) is not copied from Rust: its fields get no setter, and a function
  that takes it by value is left out.
- The core crate is formatted as `rustfmt.toml` has it: a workspace formats it with the same settings, or leaves it out
  of its formatter. `src/bindings.rs` is formatted by gointerop (rustfmt with the `rustfmt.toml` of the workspace).

## Development

```bash
make test        # go vet and go test: the generator fixtures (bindgen/testdata) generate bindings and vet them
make fmt         # gofmt the Go code, rustfmt the Rust templates
make dist        # the CLI for each OS and CPU of DIST_PLATFORMS, into bin/dist
```

- Go standard library only (the CLI, the generator and the Go runtime of the core), the Rust runtime of the core uses
  the Rust standard library only.
- A new Go construct comes with a fixture module in `bindgen/testdata/` and its test in `bindgen/gen_test.go`.
- The output is deterministic: generating again without changes writes no file, on any machine.
- A change of the generated code bumps `Version` of `bindgen/bindgen.go`, written into every generated file.
- The Go toolchain is pinned in `go.mod`, `goToolchain` of `cmd/gointerop/main.go`, `templates/core/go/go.mod.in` and
  `templates/binding/go/go.mod.in` alike (a test checks it), and in the `go install` line of [Install](#install).
- `templates/core/go` is the Go runtime of the core, a package of this module too: `make test` vets it.
- [docs/](docs/README.md) describes how it works in Mermaid diagrams: a change of a mechanism changes its page.
- The command is `cmd/gointerop`; the package at the root of the module (`templates.go`) embeds `templates/`.
- A release is a tag `vX.Y.Z` (its section of this CHANGELOG.md, `Version` of `bindgen/bindgen.go`): the release
  workflow tests, builds `make dist` and attaches the executables to a GitHub release.

## Author

Klaudiusz Czapla <klaudiusz.czapla.88@gmail.com>

## License

[Apache License 2.0](LICENSE)
