// Package proto is internal: the root package re-exports its types by aliases.
package proto

import "fmt"

// Code is a function code.
type Code uint8

// Read is the code of a read.
const Read Code = 3

// String names the code.
func (c Code) String() string { return fmt.Sprintf("code %d", uint8(c)) }

// Error refuses a code.
type Error struct {
	// Code is the refused code.
	Code Code
}

func (e *Error) Error() string { return "refused: " + e.Code.String() }

// Kind has no alias: the API that uses it cannot be bound.
type Kind int
