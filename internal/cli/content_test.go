package cli_test

import (
	"encoding/json"
	"net/http"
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

// S75 through the CLI: list marks stars, --starred filters; nothing in the CLI writes stars.
func TestS75_CLIStarred(t *testing.T) {
	srv := server(t)
	env := map[string]string{"FOLIO_URL": srv.URL, "FOLIO_TOKEN": opToken}
	folio(env, "<title>One</title>", "publish", "-", "--slug", "one")
	folio(env, "<title>Two</title>", "publish", "-", "--slug", "two")
	req, _ := http.NewRequest("POST", srv.URL+"/api/artifacts/one", strings.NewReader("action=star"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", srv.URL)
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode >= 400 {
		t.Fatalf("star: %v %v", err, res)
	}
	r := folio(env, "", "list")
	lines := strings.Split(strings.TrimSpace(r.out), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "one\t") || !strings.HasSuffix(lines[0], "\t★") || strings.Contains(lines[1], "★") {
		t.Fatalf("list: %q", r.out)
	}
	if r = folio(env, "", "list", "--starred"); strings.TrimSpace(r.out) != "one\tprivate\tv1\tOne\t★" {
		t.Fatalf("list --starred: %q", r.out)
	}
	if r = folio(env, "", "star", "two"); r.code == 0 {
		t.Fatal("the CLI has a star command")
	}
}
