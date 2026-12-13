package bindgen

import (
	"go/doc/comment"
	"go/token"
	"strings"
)

// docContext is where a doc comment is: its package, and the package pkg.go.dev does not have
// (the -ext one, of the Go module of the shim), whose links are left out.
type docContext struct {
	pkg   string
	local string
}

// markdown turns a Go doc comment into the Markdown of rustdoc: code blocks fenced as text (they
// are Go, not Rust doctests), links to the Go docs on pkg.go.dev.
func markdown(text string, ctx docContext) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	parser := comment.Parser{
		LookupSym: func(recv, name string) bool {
			return token.IsExported(name) && (recv == "" || token.IsExported(recv))
		},
	}
	doc := parser.Parse(text)
	var b strings.Builder
	for i, block := range doc.Content {
		if i > 0 {
			b.WriteString("\n")
		}
		writeBlock(&b, block, ctx)
	}
	return strings.TrimRight(b.String(), "\n")
}

func writeBlock(b *strings.Builder, block comment.Block, ctx docContext) {
	switch x := block.(type) {
	case *comment.Paragraph:
		b.WriteString(spans(x.Text, ctx))
		b.WriteString("\n")
	case *comment.Heading:
		b.WriteString("# ")
		b.WriteString(spans(x.Text, ctx))
		b.WriteString("\n")
	case *comment.Code:
		b.WriteString("```text\n")
		b.WriteString(strings.TrimRight(x.Text, "\n"))
		b.WriteString("\n```\n")
	case *comment.List:
		for n, item := range x.Items {
			marker := "- "
			if item.Number != "" {
				marker = item.Number + ". "
			}
			for j, content := range item.Content {
				var inner strings.Builder
				writeBlock(&inner, content, ctx)
				lines := strings.Split(strings.TrimRight(inner.String(), "\n"), "\n")
				for k, line := range lines {
					switch {
					case j == 0 && k == 0:
						b.WriteString(marker)
					case line == "":
					default:
						b.WriteString(strings.Repeat(" ", len(marker)))
					}
					b.WriteString(line)
					b.WriteString("\n")
				}
			}
			if x.BlankBetween() && n < len(x.Items)-1 {
				b.WriteString("\n")
			}
		}
	}
}

func spans(text []comment.Text, ctx docContext) string {
	var b strings.Builder
	for _, t := range text {
		switch x := t.(type) {
		case comment.Plain:
			b.WriteString(escapeMarkdown(string(x)))
		case comment.Italic:
			b.WriteString("*" + escapeMarkdown(string(x)) + "*")
		case *comment.Link:
			b.WriteString("[" + spans(x.Text, ctx) + "](" + x.URL + ")")
		case *comment.DocLink:
			if url := docLinkURL(x, ctx); url != "" {
				b.WriteString("[" + spans(x.Text, ctx) + "](" + url + ")")
			} else {
				b.WriteString(spans(x.Text, ctx))
			}
		}
	}
	return b.String()
}

// docLinkURL of a [Name], [pkg.Name] or [Type.Method] link of a Go doc comment, "" for one into
// the local package.
func docLinkURL(link *comment.DocLink, ctx docContext) string {
	pkg := link.ImportPath
	if pkg == "" {
		pkg = ctx.pkg
	}
	if pkg == ctx.local {
		return ""
	}
	anchor := link.Name
	if link.Recv != "" {
		anchor = link.Recv + "." + link.Name
	}
	url := "https://pkg.go.dev/" + pkg
	if anchor != "" {
		url += "#" + anchor
	}
	return url
}

// escapeMarkdown keeps brackets from being read as Rust intra-doc links.
func escapeMarkdown(s string) string {
	return strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`, "`", "\\`").Replace(s)
}

// docLines are the `///` (or `//!`) lines of a Markdown text.
func docLines(md, prefix, indent string) string {
	if md == "" {
		return ""
	}
	var b strings.Builder
	for _, line := range strings.Split(md, "\n") {
		b.WriteString(indent)
		b.WriteString(prefix)
		if line != "" {
			b.WriteString(" ")
			b.WriteString(line)
		}
		b.WriteString("\n")
	}
	return b.String()
}
