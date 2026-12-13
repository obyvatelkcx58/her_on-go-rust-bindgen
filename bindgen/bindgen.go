// Package bindgen generates the Rust bindings of Go packages: a Go package of cgo exports (the
// shim), in the Go module of the binding crate, and the Rust code that calls them (included into
// the binding crate, which re-exports the core crate as gointerop). The umbrella crate of a
// gointerop workspace builds the shims and the Go runtime of the core crate into one C archive.
//
// It reads the packages with go/types, from the export data of `go list -export` run in the Go
// module of the shim (its go.mod pins the versions), and their doc comments from the sources.
// What it cannot bind (maps, func values returned to Rust, ...) it leaves out and lists in the
// report.
//
// `gointerop generate` runs it for each binding of a workspace, `gointerop bindgen` alone:
//
//	gointerop bindgen -lib mylib -module example.com/mylib -go-dir <dir> -runtime <import path> \
//	    [-package . -package client ...] [-extern crypto/tls.LoadX509KeyPair ...] \
//	    [-blocklist-name XMLName ...] [-ext ./ext] [-instantiate 'codec.Read[float32]' ...] \
//	    [-header 'Copyright ...'] -rust-out bindings.rs -go-out <dir>/shim -report report.json
package bindgen

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

// Version of the generator, written into the generated files.
const Version = "0.4.0"

// GoBinary is the go command: $GO, or go.
func GoBinary() string {
	if goBin := os.Getenv("GO"); goBin != "" {
		return goBin
	}
	return "go"
}

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

type options struct {
	lib       string
	module    string
	goDir     string
	runtime   string
	packages  listFlag
	externs   listFlag
	blocklist listFlag
	// <package>.<Name>[<type arguments>][=<Rust name>]
	instantiate listFlag
	ext         string
	header      string
	rustOut     string
	goOut       string
	report      string
}

// Main runs the generator with its command-line arguments (without the command name, which name
// is, for the usage message).
func Main(name string, args []string) error {
	var opts options
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.StringVar(&opts.lib, "lib", "", "binding name: the suffix of the Rust crate and of the C symbols of the shim")
	fs.StringVar(&opts.module, "module", "", "Go module to bind, required in the go.mod of -go-dir")
	fs.StringVar(&opts.goDir, "go-dir", "", "the Go module of the shim (its go.mod pins the versions)")
	fs.StringVar(&opts.runtime, "runtime", "", "the import path of the Go runtime of the bindings (the Go module of the core crate), required in the go.mod of -go-dir")
	fs.Var(&opts.packages, "package", "package of the module to bind, relative to its root (\".\" is the root); repeatable, default: all but internal and main ones")
	fs.Var(&opts.externs, "extern", "<package path>.<Name> of another package to bind as well (a function, variable, constant or type with its members); repeatable")
	fs.Var(&opts.blocklist, "blocklist-name", "Go name to leave out everywhere (functions, methods, fields, types); repeatable")
	fs.Var(&opts.instantiate, "instantiate", "<package>.<Name>[<type arguments>][=<Rust name>]: an instance of a generic function or type to bind, e.g. codec.Read[float32] (codec::read_float32); <package> as -package, the root package without <package>.; type arguments name the types of the package, the predeclared ones and pkgname.Type of the packages it imports; repeatable")
	fs.StringVar(&opts.ext, "ext", "", "hand-written Go package of the Go module of -go-dir (./<dir> or its import path), bound as the Rust module ext: Go code for what Rust cannot do itself, such as a type that implements an interface of the module")
	fs.StringVar(&opts.header, "header", "", "a line to start every generated file with, as a comment: a copyright notice, for one")
	fs.StringVar(&opts.rustOut, "rust-out", "", "the Rust file to write")
	fs.StringVar(&opts.goOut, "go-out", "", "the directory of the Go shim package to write (re-created), inside -go-dir: its name is the name of the package")
	fs.StringVar(&opts.report, "report", "", "the JSON report to write: what was bound and what was left out, with the reason")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q: an option takes one value", fs.Arg(0))
	}
	for _, required := range []struct{ name, value string }{
		{"-lib", opts.lib}, {"-module", opts.module}, {"-go-dir", opts.goDir}, {"-runtime", opts.runtime},
		{"-rust-out", opts.rustOut}, {"-go-out", opts.goOut},
	} {
		if required.value == "" {
			return fmt.Errorf("%s is required (%s -help)", required.name, name)
		}
	}
	return run(&opts)
}

func run(opts *options) error {
	prog, err := load(opts)
	if err != nil {
		return err
	}
	g := newGenerator(opts, prog)
	if err := g.collect(); err != nil {
		return err
	}
	if err := g.write(); err != nil {
		return err
	}
	fmt.Println(g.summary())
	return nil
}
