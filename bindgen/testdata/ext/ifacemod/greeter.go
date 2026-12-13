// Package ext is the hand-written Go code of the bindings of ifacemod (copied into the Go module
// of the shim by the test).
package ext

import "example.com/ifacemod"

// FuncGreeter is an ifacemod.Greeter: [FuncGreeter.Greet] calls Fn, whose error is returned as
// is (see [errors.Is]).
type FuncGreeter struct {
	Fn func(name string) (string, error)
}

var _ ifacemod.Greeter = (*FuncGreeter)(nil)

// Greet calls Fn.
func (g *FuncGreeter) Greet(name string) (string, error) { return g.Fn(name) }
