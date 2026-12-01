package render

import (
	"strings"
	"testing"
)

const sample = "# Trip plan\n\nA short *summary* line.\n\n| Day | Where |\n|---|---|\n| 1 | Kyoto |\n\n- [x] book\n- [ ] pack\n\n```go\nfunc main() {}\n```\n\n<script>alert(1)</script>\n\nInline <b>bold</b> and `<i>code</i>` and <https://example.com>.\n\n    <div>indented code</div>\n"

func TestRenderDocument(t *testing.T) {
	out := string(Document("T <x>", []byte(sample)))
	for _, want := range []string{
		"<title>T &lt;x&gt;</title>", "<table>", "<td>Kyoto</td>", `type="checkbox"`, `class="chroma"`,
		"&lt;script&gt;alert(1)", "&lt;b&gt;bold", "<code>&lt;i&gt;code&lt;/i&gt;</code>",
		`<a href="https://example.com">`, "&lt;div&gt;indented code", `<meta name="description" content="A short summary line.">`,
		"prefers-color-scheme: dark",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"<script>", "<b>bold", "<div>indented"} {
		if strings.Contains(out, bad) {
			t.Errorf("raw HTML passed through: %q", bad)
		}
	}
	if strings.Contains(out, "style=") {
		t.Error("inline style attribute in rendered document")
	}
}

func TestTitleAndSummary(t *testing.T) {
	if got := Title([]byte(sample)); got != "Trip plan" {
		t.Fatalf("title %q", got)
	}
	if got := Title([]byte("no heading\n\n## two\n")); got != "" {
		t.Fatalf("title without h1 %q", got)
	}
	if got := Summary([]byte("# T\n\n" + strings.Repeat("word ", 100))); len([]rune(got)) != 300 {
		t.Fatalf("summary length %d", len([]rune(got)))
	}
}
