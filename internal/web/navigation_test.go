package web_test

import (
	"strings"
	"testing"
)

func TestArtifactNavigation(t *testing.T) {
	for _, format := range []string{"html", "markdown"} {
		t.Run(format, func(t *testing.T) {
			e := newEnv(t)
			content := "<p><a href=\"https://example.test/pr\">PR</a></p>"
			if format == "markdown" {
				content = "[PR](https://example.test/pr)"
			}
			e.call("publish_artifact", map[string]any{"slug": "links", "title": "Links", format: content, "public": true})
			for _, base := range []string{e.private.URL, e.public.URL} {
				r := get(t, base+"/a/links/raw")
				if r.status != 200 || !strings.Contains(r.body, `window.open(u.href,"_blank","noopener")`) {
					t.Error("raw document lacks external navigation handler")
				}
				if !strings.Contains(r.header.Get("Content-Security-Policy"), "allow-popups-to-escape-sandbox") {
					t.Error("raw CSP does not allow independent external tabs")
				}
				r = get(t, base+"/a/links/")
				if !strings.Contains(r.body, "allow-popups-to-escape-sandbox") || strings.Contains(r.body, "allow-same-origin") || strings.Contains(r.body, "allow-top-navigation") {
					t.Error("viewer sandbox flags incorrect")
				}
			}
			if r := get(t, e.private.URL+"/a/links/download"); strings.Contains(r.body, "window.open(u.href") {
				t.Error("download was modified")
			}
		})
	}
}
