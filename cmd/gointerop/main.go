// Command gointerop generates Rust bindings of Go modules into a gointerop workspace: a Cargo
// workspace whose gointerop.env names its core crate (the runtime of the bindings), its umbrella
// crate (a Cargo feature per binding, and the build of the one Go archive of a program) and the
// folder of its binding crates. See README.md.
//
// Usage:
//
//	gointerop [-C <workspace>] generate [<lib>...]
//	gointerop [-C <workspace>] new [-replace <dir>] <lib> <go module> <version> [<generator argument>...]
//	gointerop bindgen <generator argument>...
//	gointerop version
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"

	gointerop "github.com/obyvatelkcx58/her_on-go-rust-bindgen"
	"github.com/obyvatelkcx58/her_on-go-rust-bindgen/bindgen"
)

// The templates of the core crate, of a binding crate and of the umbrella crate (templates/ at the
// root of the module).
var templates = gointerop.Templates

// The Go toolchain of go.mod: gointerop is built with it (make build), and runs it.
const goToolchain = "go1.26.12"

const usage = `gointerop generates Rust bindings of Go modules into a gointerop workspace (README.md).

Usage:
  gointerop [-C <workspace>] generate [<lib>...]
        generate the core crate, the bindings (all of them, or the given ones) and the umbrella
        crate
  gointerop [-C <workspace>] new [-replace <dir>] <lib> <go module> <version> [<generator argument>...]
        add the binding <lib> of a Go module, or bind another version or other packages, e.g.
        gointerop new mylib example.com/mylib v1.2.3 -package . -package client
        -replace <dir>: the Go module is the local directory <dir> of the workspace
  gointerop bindgen <generator argument>...
        run the generator alone (gointerop bindgen -help lists its arguments)
  gointerop version

-C <workspace> is the root of the workspace, the folder of its gointerop.env (default: .).
`

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("gointerop", flag.ContinueOnError)
	dir := fs.String("C", ".", "the root of the workspace")
	fs.Usage = func() { fmt.Fprint(fs.Output(), usage) }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return 2
	}
	var err error
	switch cmd, rest := fs.Arg(0), fs.Args()[1:]; cmd {
	case "generate":
		err = generate(*dir, rest)
	case "new":
		err = newBinding(*dir, rest)
	case "bindgen":
		setGoEnv()
		err = bindgen.Main("gointerop bindgen", rest)
	case "version":
		fmt.Printf("gointerop %s (%s)\n", bindgen.Version, runtime.Version())
	case "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "gointerop: unknown command %q\n\n%s", cmd, usage)
		return 2
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(os.Stderr, "gointerop:", err)
		return 1
	}
	return 0
}
