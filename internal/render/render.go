// Package render turns Markdown artifacts into one self-contained HTML document: GitHub-flavoured
// Markdown, code coloured on the server with CSS classes, and an embedded reading stylesheet for
// light and dark. Raw HTML in the source is never passed through; it shows as text.
package render

import (
	"bytes"
	_ "embed"
	"html"
	"strings"
	"sync"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/yuin/goldmark"
	highlighting "github.com/yuin/goldmark-highlighting/v2"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

//go:embed document.css
var documentCSS string

var md = goldmark.New(
	goldmark.WithExtensions(
		extension.GFM, // tables, task lists, strikethrough, autolinks
		extension.Footnote,
		highlighting.NewHighlighting(highlighting.WithFormatOptions(chromahtml.WithClasses(true))),
	),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	// No html.WithUnsafe(): raw HTML blocks and inline tags are dropped by goldmark's renderer, and
	// escapeRawHTML below turns them into visible text first.
)

var codeCSS = sync.OnceValue(func() string {
	var light, dark bytes.Buffer
	f := chromahtml.New(chromahtml.WithClasses(true))
	_ = f.WriteCSS(&light, calmStyle("folio-light", false))
	_ = f.WriteCSS(&dark, calmStyle("folio-dark", true))
	return light.String() + "@media (prefers-color-scheme: dark) {\n" + dark.String() + "}\n"
})

// calmStyle is the code palette: muted blue, violet, green and amber on the document's own surface.
func calmStyle(name string, dark bool) *chroma.Style {
	c := map[chroma.TokenType]string{
		chroma.Comment: "italic #6b7280", chroma.Keyword: "#6d4fd6", chroma.KeywordType: "#0f7b8a",
		chroma.LiteralString: "#1e7a3c", chroma.LiteralNumber: "#b25a00", chroma.NameFunction: "#2f6fec",
		chroma.NameClass: "#2f6fec", chroma.NameBuiltin: "#0f7b8a", chroma.NameTag: "#6d4fd6",
		chroma.NameAttribute: "#b25a00", chroma.NameConstant: "#b25a00", chroma.Operator: "#5f646c",
		chroma.GenericDeleted: "#c42b2b", chroma.GenericInserted: "#1e7a3c", chroma.GenericHeading: "bold",
	}
	if dark {
		c = map[chroma.TokenType]string{
			chroma.Comment: "italic #8a8f98", chroma.Keyword: "#b69cf5", chroma.KeywordType: "#5ec4d4",
			chroma.LiteralString: "#7fd196", chroma.LiteralNumber: "#e6b06a", chroma.NameFunction: "#6b9cf3",
			chroma.NameClass: "#6b9cf3", chroma.NameBuiltin: "#5ec4d4", chroma.NameTag: "#b69cf5",
			chroma.NameAttribute: "#e6b06a", chroma.NameConstant: "#e6b06a", chroma.Operator: "#a3a8b0",
			chroma.GenericDeleted: "#eb7b7b", chroma.GenericInserted: "#7fd196", chroma.GenericHeading: "bold",
		}
	}
	entries := chroma.StyleEntries{}
	for t, v := range c {
		entries[t] = v
	}
	return chroma.MustNewStyle(name, entries)
}

// Document renders Markdown source as a complete HTML document titled title.
func Document(title string, source []byte) []byte {
	var body bytes.Buffer
	if err := md.Convert(escapeRawHTML(source), &body); err != nil {
		body.Reset()
		body.WriteString("<pre>" + html.EscapeString(string(source)) + "</pre>")
	}
	var b bytes.Buffer
	b.WriteString("<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	b.WriteString("<meta name=\"color-scheme\" content=\"light dark\">\n")
	b.WriteString("<title>" + html.EscapeString(title) + "</title>\n")
	if d := Summary(source); d != "" {
		b.WriteString("<meta name=\"description\" content=\"" + html.EscapeString(d) + "\">\n")
	}
	b.WriteString("<style>\n" + documentCSS + codeCSS() + "</style>\n</head>\n<body>\n<main class=\"doc\">\n")
	b.Write(body.Bytes())
	b.WriteString("</main>\n</body>\n</html>\n")
	return b.Bytes()
}

// escapeRawHTML escapes '<' outside code spans and fenced or indented code so that HTML written in
// Markdown appears as text. Autolinks (<https://…>) keep working.
func escapeRawHTML(src []byte) []byte {
	var out bytes.Buffer
	lines := strings.SplitAfter(string(src), "\n")
	fence := ""
	for _, line := range lines {
		trimmed := strings.TrimLeft(line, " ")
		if fence != "" {
			out.WriteString(line)
			if strings.HasPrefix(trimmed, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fence = trimmed[:3]
			out.WriteString(line)
			continue
		}
		if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			out.WriteString(line)
			continue
		}
		out.WriteString(escapeLine(line))
	}
	return out.Bytes()
}

func escapeLine(line string) string {
	var b strings.Builder
	inCode := 0 // length of the open backtick run, 0 when outside a code span
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c == '`' {
			n := 1
			for i+n < len(line) && line[i+n] == '`' {
				n++
			}
			switch {
			case inCode == 0:
				inCode = n
			case inCode == n:
				inCode = 0
			}
			b.WriteString(line[i : i+n])
			i += n - 1
			continue
		}
		if c == '<' && inCode == 0 && !autolinkAt(line[i:]) {
			b.WriteString("&lt;")
			continue
		}
		b.WriteByte(c)
	}
	return b.String()
}

func autolinkAt(s string) bool {
	end := strings.IndexByte(s, '>')
	if end < 0 {
		return false
	}
	inner := s[1:end]
	if strings.ContainsAny(inner, " <\"'") {
		return false
	}
	return strings.HasPrefix(inner, "http://") || strings.HasPrefix(inner, "https://") || strings.HasPrefix(inner, "mailto:")
}

// Title returns the text of the first level-1 heading, or "".
func Title(source []byte) string {
	doc := md.Parser().Parse(text.NewReader(source))
	var title string
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if h, ok := n.(*ast.Heading); ok && entering && h.Level == 1 {
			title = strings.TrimSpace(plain(h, source))
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return title
}

// Summary returns the first paragraph as plain text, at most 300 characters, for link previews.
func Summary(source []byte) string {
	doc := md.Parser().Parse(text.NewReader(source))
	var s string
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if p, ok := n.(*ast.Paragraph); ok && entering {
			s = strings.Join(strings.Fields(plain(p, source)), " ")
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300])
	}
	return s
}

func plain(n ast.Node, source []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.Text:
			b.Write(t.Segment.Value(source))
			if t.SoftLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			b.Write(t.Value)
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}
