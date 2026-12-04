package web_test

import (
	"net/url"
	"strings"
	"testing"
)

func TestPrivateSharedViewerWithoutHistory(t *testing.T) {
	for _, format := range []string{"html", "markdown"} {
		t.Run(format, func(t *testing.T) {
			e := newEnvWith(t, envOptions{operatorEmail: "op@example.test"})
			m := e.member("owner@example.test", "owner")
			s := e.memberMCP(m.token("test", "0"))
			content := "<p>First version</p>"
			if format == "markdown" {
				content = "# First version"
			}
			args := map[string]any{"slug": "shared-page", "title": "Shared page", format: content}
			if _, errText := callAs(t, s, "publish_artifact", args); errText != "" {
				t.Fatal(errText)
			}
			if _, errText := callAs(t, s, "update_artifact", map[string]any{"slug": "shared-page", format: content + " updated"}); errText != "" {
				t.Fatal(errText)
			}
			if r := m.share("shared-page", "op@example.test"); r.status != 303 {
				t.Fatalf("share: %d", r.status)
			}
			check := func(history bool) {
				t.Helper()
				r := get(t, e.private.URL+"/a/shared-page/")
				if r.status != 200 {
					t.Fatalf("viewer status: %d", r.status)
				}
				for _, want := range []string{"Shared by owner", `<iframe src="raw"`, "</header>", "</body>", "</html>"} {
					if !strings.Contains(r.body, want) {
						t.Errorf("viewer missing %q", want)
					}
				}
				if got := strings.Contains(r.body, `href="/a/shared-page/v/1/"`); got != history {
					t.Errorf("version navigation = %v, want %v", got, history)
				}
				wantStatus := 404
				if history {
					wantStatus = 200
				}
				if r := get(t, e.private.URL+"/a/shared-page/v/1/raw"); r.status != wantStatus {
					t.Errorf("old version status = %d, want %d", r.status, wantStatus)
				}
			}
			check(false)
			if r := m.post("/me/a/shared-page", url.Values{"action": {"history-on"}}); r.status != 303 {
				t.Fatalf("enable history: %d", r.status)
			}
			check(true)
		})
	}
}
