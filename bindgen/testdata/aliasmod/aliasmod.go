// Package aliasmod uses the types of its internal package through aliases.
package aliasmod

import "example.com/aliasmod/internal/proto"

type (
	// Code is a function code.
	Code = proto.Code
	// Error refuses a code.
	Error = proto.Error
	// Other is a second alias of Code.
	Other = proto.Code
)

// Read is the code of a read.
const Read = proto.Read

// Codes are the known codes.
func Codes() []Code { return []Code{Read, 4} }

// Refuse is the error refusing c.
func Refuse(c Code) error { return &Error{Code: c} }

// Map maps c with f, a callback whose parameter and result are of the internal package.
func Map(c Code, f func(Code) Code) Code { return f(c) }

// KindOf uses a type of the internal package without an alias.
func KindOf(c Code) proto.Kind { return proto.Kind(c) }
