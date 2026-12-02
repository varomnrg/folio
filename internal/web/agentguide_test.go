package web_test

import (
	"strings"
	"testing"
)

// S79: /agent-guide.md is a Markdown guide for agents on both sites, with that site's addresses,
// no sign-in needed, and nothing secret in it.
func TestS79_AgentGuide(t *testing.T) {
	e := newEnv(t)
	for _, site := range []struct {
		base      string
		public    bool
		tokenPage string
	}{{e.private.URL, false, "/connect"}, {e.public.URL, true, "/me/tokens"}} {
		r := get(t, site.base+"/agent-guide.md")
		if r.status != 200 || !strings.HasPrefix(r.header.Get("Content-Type"), "text/markdown") {
			t.Fatalf("%s: %d %s", site.base, r.status, r.header.Get("Content-Type"))
		}
		for _, want := range []string{"# folio agent guide", "`" + site.base + "/mcp`", site.base + site.tokenPage,
			"publish_artifact", "folio.data", "Do not make an artifact public unless the human explicitly asks"} {
			if !strings.Contains(r.body, want) {
				t.Fatalf("%s guide lacks %q", site.base, want)
			}
		}
		if strings.Contains(r.body, "{{") || strings.Contains(r.body, token) {
			t.Fatalf("%s guide has template residue or the token", site.base)
		}
		// Members can't make pages public or list members; the private guide offers both.
		if got := strings.Contains(r.body, "`list_members`"); got == site.public {
			t.Fatalf("%s list_members shown=%v", site.base, got)
		}
		if got := strings.Contains(r.body, "`public`, `password`"); got == site.public {
			t.Fatalf("%s public param shown=%v", site.base, got)
		}
	}
	// The landing page and the Connect guide point people at it.
	if !strings.Contains(get(t, e.public.URL+"/").body, `href="/agent-guide.md"`) || !strings.Contains(get(t, e.private.URL+"/connect").body, `href="/agent-guide.md"`) {
		t.Fatal("agent guide not linked from the landing or Connect page")
	}
	// Every tool the operator MCP offers is named in the guide (keeps it honest as tools change).
	guide := get(t, e.private.URL+"/agent-guide.md").body
	tools, _ := e.client().ListTools(t.Context(), nil)
	for _, tl := range tools.Tools {
		if !strings.Contains(guide, "`"+tl.Name+"`") {
			t.Fatalf("guide does not mention tool %q", tl.Name)
		}
	}
}
