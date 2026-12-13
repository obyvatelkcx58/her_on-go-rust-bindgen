// Package gointerop embeds the templates of the gointerop command (cmd/gointerop): the core crate,
// a binding crate and the umbrella crate. See README.md.
package gointerop

import "embed"

// Templates are the templates of the core crate, of a binding crate and of the umbrella crate, under
// templates/.
//
//go:embed templates
var Templates embed.FS
