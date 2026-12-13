# Overview

gointerop is a single executable with its templates built in. A workspace keeps a few files of its own:

- `gointerop.env`, with its settings;
- one `bindgen.env` per binding, with the Go module, its version and the generator arguments;
- the Go module of each binding (`go/go.mod`, `go/go.sum`);
- any hand-written Go code (`go/ext/`).

Everything else is generated.

## Who writes what

```mermaid
flowchart LR
    subgraph cli["gointerop (one executable)"]
        tcore["templates/core"]
        tbind["templates/binding"]
        tumb["templates/umbrella"]
        gen["bindgen: the generator"]
    end
    subgraph own["the workspace, by hand"]
        env["gointerop.env"]
        benv["crates/lib/bindgen.env"]
        gomod["crates/lib/go/go.mod, go.sum"]
        ext["crates/lib/go/ext/"]
    end
    subgraph out["generated"]
        core["core crate<br/>src/ (Rust runtime), go/ (Go runtime)"]
        bind["binding crate crates/lib<br/>src/bindings.rs, go/shim/"]
        umb["umbrella crate<br/>a Cargo feature per binding, build.rs"]
    end
    env --> tcore & tbind & tumb
    tcore --> core
    tbind --> bind
    benv & gomod & ext --> gen
    gen --> bind
    tumb --> umb
```

`gointerop generate` writes only the files whose content changes, and it removes generated files that are no longer
generated. Running it twice writes nothing the second time.

```mermaid
flowchart TD
    start["gointerop generate [lib...]"] --> settings["read gointerop.env and each bindgen.env"]
    settings --> core["core crate from templates/core"]
    core --> each["for each binding"]
    each --> tmpl["crate files from templates/binding"]
    tmpl --> bg["bindgen: go/shim/*.go and bindings.raw.rs"]
    bg --> fmt["rustfmt with the rustfmt.toml of the workspace: src/bindings.rs"]
    fmt --> stale["remove stale generated files"]
    stale --> each
    stale --> shared["go list -deps in each go/: warn when two bindings<br/>build a shared Go module at different versions"]
    shared --> umb["umbrella crate from templates/umbrella:<br/>features, re-exports, tests"]
```

`gointerop new <lib> <module> <version> [-replace <dir>]` first creates `crates/<lib>/go/go.mod` (from the
template, only if it is missing). It then runs `go get <module>@<version>`, generates, and runs `go mod tidy`.
`-replace` adds a `replace` directive, for a Go module in a local directory.

## Crates at build time

A program depends only on the umbrella crate and enables one feature per binding it uses. The binding crates hold
the Rust API, and their exports are resolved by the archive that the umbrella crate links.

```mermaid
flowchart TD
    app["a program"] -->|"features = [lib1]"| umb["umbrella crate<br/>links = gointerop_archive"]
    umb --> b1["binding crate lib1<br/>links = lib1"]
    umb -.->|"feature lib2, off"| b2["binding crate lib2"]
    umb --> core["core crate<br/>links = core links"]
    b1 --> core
    b2 --> core
    umb ==>|"build.rs: go build -buildmode=c-archive"| ar[("Go archive:<br/>runtime + shim of lib1")]
```
