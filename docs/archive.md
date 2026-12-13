# The Go archive

A process can run only one Go runtime. So all the Go code of a program goes into one C archive: the runtime of the
core and the shims of the enabled bindings. The umbrella crate builds that archive.

The core and binding crates build nothing. Their build scripts only pass the location of their Go modules on to the
umbrella crate, as Cargo `links` metadata. So they compile without Go, and a binding crate on its own does not link.

```mermaid
sequenceDiagram
    participant Cargo
    participant Core as core build.rs
    participant Bind as binding build.rs
    participant Umb as umbrella build.rs
    participant Go as go build
    participant LD as linker
    Cargo->>Core: run (links = core links)
    Core-->>Cargo: cargo:gointerop_runtime=core/go
    Cargo->>Bind: run, for each enabled feature (links = lib)
    Bind-->>Cargo: cargo:gointerop_go=lib/go<br/>cargo:gointerop_import=module/shim
    Cargo->>Umb: run with DEP_*_GOINTEROP_RUNTIME,<br/>DEP_*_GOINTEROP_GO, DEP_*_GOINTEROP_IMPORT
    Umb->>Umb: write OUT_DIR/go/go.work and archive/main.go
    Umb->>Go: -buildmode=c-archive -tags=netgo,osusergo<br/>GOWORK, GOOS and GOARCH of the Cargo target
    Go-->>Umb: libgointerop_archive.a
    Umb-->>Cargo: rustc-link-lib=static:+whole-archive=gointerop_archive
    Cargo->>LD: Rust code, the archive, pthread or the macOS frameworks
```

## The Go workspace in OUT_DIR

```mermaid
flowchart LR
    subgraph work["OUT_DIR/go"]
        gw["go.work<br/>use ./archive, lib1/go, lib2/go<br/>replace core module => core/go"]
        main["archive/main.go<br/>package main<br/>import _ core module<br/>import _ lib1 shim, lib2 shim"]
    end
    b1["crates/lib1/go<br/>require core module v0.0.0<br/>replace => ../../core/go"]
    b2["crates/lib2/go"]
    core["core/go: the Go runtime"]
    gw --> b1 & b2
    gw -->|"replace of the workspace wins over<br/>the relative replace of each go.mod"| core
    main --> mvs{{"minimal version selection over all modules:<br/>one version of each shared Go module"}}
    mvs --> ar[("libgointerop_archive.a")]
```

- **The `replace` of the workspace** points to the core crate this build actually uses. This matters when the
  crates come from a registry, where the relative `replace` of a binding's `go.mod` points nowhere.
- **Minimal version selection** builds one version of each Go module, the newest that any binding requires. If two
  bindings were generated against different versions of a shared module, one of them runs on a version it was not
  generated against. `gointerop generate` warns about this, and the umbrella crate's `tests/bindings.rs` checks that
  each bound module is linked at the version its binding was generated from.
- **`+whole-archive`**: the binding crates that call into the archive come after the umbrella crate on the linker
  command line. A single-pass linker (GNU ld) would otherwise drop the objects of the archive that nothing before it
  uses.
- **`links = "gointerop_archive"`** on the umbrella crate, and `links` on the core crate, stop Cargo from accepting
  a second archive or a second runtime in one dependency graph.
