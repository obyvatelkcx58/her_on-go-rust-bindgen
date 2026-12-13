# AGENTS.md

Read [README.md](README.md) first, its Development section above all.

Human-first approach: code readability, easy to maintain in the future.

- Never `git commit`, `git push` or open a pull request without being asked: the developers commit and push their
  own work, after they have reviewed the changes.
- Never run commands that change remote state (`gh`, pipelines, ...) without explicit approval.
- Go standard library only (the CLI, the generator and the Go runtime of the core); the Rust runtime of the core uses
  the Rust standard library only. Never add a dependency without asking for approval.
- Keep it generic: nothing of a particular workspace or Go module (names, paths, headers) in the code, the templates or
  the docs; a workspace sets what is its own in its `gointerop.env` and its generator arguments.
- Never introduce a breaking change of the generated API or of the commands without asking for approval; when one is
  approved, it goes to [CHANGELOG.md](CHANGELOG.md).
- The output stays deterministic: generating again without changes writes no file, on any machine.
- A change of the generated code bumps `Version` of `bindgen/bindgen.go`; a new Go construct comes with a fixture in
  `bindgen/testdata/` and a test. `make test` and `make fmt-check` pass before a change is ready.
- Comments only where the code cannot tell the intent itself.
- No copyright header in the files of this repository, nor in the templates: a workspace gives the generated files
  its own (`GOINTEROP_HEADER`).
- A change of a mechanism (the C ABI of calls, callbacks, async calls, channels, generics, the build of the Go archive)
  updates its page of [docs/](docs/README.md): Mermaid diagrams, few sentences.
