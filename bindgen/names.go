package bindgen

import (
	"fmt"
	"strings"
	"unicode"
)

// Words Rust reserves (strict, reserved and edition 2024): an identifier gets a trailing `_`.
var rustKeywords = map[string]bool{
	"abstract": true, "as": true, "async": true, "await": true, "become": true, "box": true,
	"break": true, "const": true, "continue": true, "crate": true, "do": true, "dyn": true,
	"else": true, "enum": true, "extern": true, "false": true, "final": true, "fn": true,
	"for": true, "gen": true, "if": true, "impl": true, "in": true, "let": true, "loop": true,
	"macro": true, "match": true, "mod": true, "move": true, "mut": true, "override": true,
	"priv": true, "pub": true, "ref": true, "return": true, "self": true, "Self": true,
	"static": true, "struct": true, "super": true, "trait": true, "true": true, "try": true,
	"type": true, "typeof": true, "union": true, "unsafe": true, "unsized": true, "use": true,
	"virtual": true, "where": true, "while": true, "yield": true,
}

// Methods of the traits every generated type implements: a Go method of the same name gets a
// `go_` prefix, so that `x.clone()` stays Clone::clone.
var traitMethods = map[string]bool{
	"clone": true, "clone_from": true, "fmt": true, "drop": true, "eq": true, "ne": true,
	"handle": true, "from_handle": true, "from_any": true,
}

// Initialisms with lower case letters, kept in one word: GroupIPv4 -> group_ipv4.
var mixedInitialisms = []string{"IPv4", "IPv6"}

// snakeCase turns a Go identifier into a Rust one: HTTPClient -> http_client,
// DERControlR2_3 -> der_control_r2_3, UnitID -> unit_id.
func snakeCase(name string) string {
	for _, w := range mixedInitialisms {
		name = strings.ReplaceAll(name, w, w[:1]+strings.ToLower(w[1:]))
	}
	runes := []rune(name)
	var b strings.Builder
	for i, r := range runes {
		if unicode.IsUpper(r) && i > 0 {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower) {
				if !strings.HasSuffix(b.String(), "_") {
					b.WriteRune('_')
				}
			}
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func screamingCase(name string) string {
	return strings.ToUpper(snakeCase(name))
}

// rustIdent is a function, method, field or parameter name.
func rustIdent(goName string) string {
	return escapeKeyword(snakeCase(goName))
}

func escapeKeyword(name string) string {
	if rustKeywords[name] {
		return name + "_"
	}
	return name
}

// rustTypeName keeps the Go name, which Rust allows (non_camel_case_types is allowed).
func rustTypeName(goName string) string {
	return escapeKeyword(goName)
}

// moduleName is the Rust module of one element of a package path.
func moduleName(elem string) string {
	return escapeKeyword(sanitize(snakeCase(elem)))
}

// sanitize keeps letters, digits and underscores; the rest becomes `_`.
func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_') {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	out := b.String()
	if out == "" || unicode.IsDigit(rune(out[0])) {
		out = "_" + out
	}
	return out
}

// rustString is a Rust string literal of s.
func rustString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == unicode.ReplacementChar || !unicode.IsPrint(r):
			fmt.Fprintf(&b, `\u{%x}`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// nameSet hands out unique names within one scope (a module, an impl block, a parameter list).
type nameSet map[string]bool

func (s nameSet) claim(name string) string {
	unique := name
	for i := 2; s[unique]; i++ {
		unique = fmt.Sprintf("%s_%d", name, i)
	}
	s[unique] = true
	return unique
}
