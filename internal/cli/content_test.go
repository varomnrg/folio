package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// S60 through the CLI: .md files publish as Markdown; folio data reads and clears saved data.
func TestS60_CLIMarkdownAndData(t *testing.T) {
	srv := server(t)
	env := map[string]string{"FOLIO_URL": srv.URL, "FOLIO_TOKEN": opToken}
	file := filepath.Join(t.TempDir(), "notes.md")
	os.WriteFile(file, []byte("# Field notes\n\n- one\n"), 0o644)
	r := folio(env, "", "publish", file, "--json")
	var info map[string]any
	if r.code != 0 || json.Unmarshal([]byte(r.out), &info) != nil || info["format"] != "markdown" || info["title"] != "Field notes" {
		t.Fatalf("publish .md: %+v", r)
	}
	if r = folio(env, "# Piped\n", "publish", "-", "--markdown", "--json"); r.code != 0 || json.Unmarshal([]byte(r.out), &info) != nil || info["format"] != "markdown" {
		t.Fatalf("publish - --markdown: %+v", r)
	}
	if r = folio(env, "", "get", "field-notes", "--html"); !strings.Contains(r.out, "<li>one</li>") {
		t.Fatalf("rendered: %+v", r)
	}
	if r = folio(env, "", "data", "field-notes", "--json"); r.code != 0 || !strings.Contains(r.out, `"entries"`) {
		t.Fatalf("data: %+v", r)
	}
	if r = folio(env, "", "data", "field-notes", "--clear"); r.code != 0 {
		t.Fatalf("data --clear: %+v", r)
	}
}
