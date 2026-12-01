package web_test

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var ogRE = regexp.MustCompile(`(?i)(og:|twitter:)`)

func metaContent(body, prop string) string {
	m := regexp.MustCompile(`<meta (?:property|name)="` + regexp.QuoteMeta(prop) + `" content="([^"]*)">`).FindStringSubmatch(body)
	if m == nil {
		return ""
	}
	return m[1]
}

// S57: previews reveal only public artifacts.
func TestS57_PreviewsOnlyForPublicArtifacts(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"title": "Public One", "slug": "p", "public": true, "description": "Plain & <simple>"})
	e.publish(map[string]any{"title": "Private X", "slug": "x", "description": "secret words"})
	e.publish(map[string]any{"title": "Shared S", "slug": "s", "description": "shared words"})
	e.publish(map[string]any{"title": "Locked Q", "slug": "q", "public": true, "password": "pw-123456", "description": "locked words"})
	e.call("share_artifact", map[string]any{"slug": "s", "email": "r@example.test"})

	r := get(t, e.public.URL+"/a/p/")
	if r.status != 200 {
		t.Fatalf("public viewer: %d", r.status)
	}
	for prop, want := range map[string]string{
		"og:title": "Public One", "og:description": "Plain &amp; &lt;simple&gt;", "og:type": "website",
		"og:url": e.public.URL + "/a/p/", "twitter:card": "summary_large_image",
	} {
		if got := metaContent(r.body, prop); got != want {
			t.Errorf("%s = %q, want %q", prop, got, want)
		}
	}
	img := metaContent(r.body, "og:image")
	if !strings.HasPrefix(img, e.public.URL+"/static/") || !strings.HasSuffix(img, "/og.png") {
		t.Fatalf("og:image %q", img)
	}
	png := get(t, e.public.URL+strings.TrimPrefix(img, e.public.URL))
	if png.status != 200 || png.header.Get("Content-Type") != "image/png" || !strings.HasPrefix(png.body, "\x89PNG") {
		t.Errorf("og image not served: %d %q", png.status, png.header.Get("Content-Type"))
	}
	if strings.Count(r.body, "</head>") != 1 || !strings.Contains(r.body, "<iframe") {
		t.Error("viewer page malformed")
	}

	// Not previewed: private, shared (to a visitor and to the signed-in recipient), password, gate page, versions.
	rb := e.signIn("r@example.test")
	for name, body := range map[string]resp{
		"private (visitor)":  get(t, e.public.URL+"/a/x/"),
		"shared (visitor)":   get(t, e.public.URL+"/a/s/"),
		"shared (recipient)": rb.get("/a/s/"),
		"password gate":      get(t, e.public.URL+"/a/q/"),
		"private site view":  get(t, e.private.URL+"/a/p/"),
		"private site list":  get(t, e.private.URL+"/"),
		"public 404":         get(t, e.public.URL+"/a/none/"),
	} {
		if ogRE.MatchString(body.body) {
			t.Errorf("%s has preview tags", name)
		}
		if strings.Contains(body.body, "secret words") || strings.Contains(body.body, "locked words") || strings.Contains(body.body, "shared words") {
			t.Errorf("%s leaks a description", name)
		}
	}
	if rb.get("/a/s/").status != 200 {
		t.Error("recipient cannot open the shared artifact")
	}
	// Unlocked with the password: still no preview.
	b := e.browser()
	b.post("/a/q/unlock", url.Values{"password": {"pw-123456"}})
	if v := b.get("/a/q/"); v.status != 200 || ogRE.MatchString(v.body) {
		t.Errorf("unlocked password artifact: %d preview=%v", v.status, ogRE.MatchString(v.body))
	}
	// An operator-locked (made private) member artifact is not public at all.
}

func TestS57_DescriptionFallsBackToMetaTag(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"title": "Meta", "slug": "m", "public": true,
		"html": `<!doctype html><title>Meta</title><meta name="viewport" content="x"><meta content='From &quot;the&quot; page' name="description"><p>x</p>`})
	e.publish(map[string]any{"title": "None", "slug": "n", "public": true})
	e.publish(map[string]any{"title": "Both", "slug": "b", "public": true, "description": "Explicit",
		"html": `<!doctype html><meta name="description" content="Fallback"><p>x</p>`})

	if got := metaContent(get(t, e.public.URL+"/a/m/").body, "og:description"); got != "From &#34;the&#34; page" {
		t.Errorf("fallback description %q", got)
	}
	r := get(t, e.public.URL+"/a/n/")
	if !strings.Contains(r.body, `og:title`) || strings.Contains(r.body, "description") {
		t.Errorf("artifact without description: should have title tags and no description tag")
	}
	if got := metaContent(get(t, e.public.URL+"/a/b/").body, "og:description"); got != "Explicit" {
		t.Errorf("explicit description %q", got)
	}
	// The fallback follows the current version.
	e.call("update_artifact", map[string]any{"slug": "m", "html": `<meta name="description" content="Second">`})
	if got := metaContent(get(t, e.public.URL+"/a/m/").body, "og:description"); got != "Second" {
		t.Errorf("after update %q", got)
	}
	// Clearing the explicit description falls back again.
	e.call("update_artifact", map[string]any{"slug": "b", "description": ""})
	if got := metaContent(get(t, e.public.URL+"/a/b/").body, "og:description"); got != "Fallback" {
		t.Errorf("after clearing %q", got)
	}
}
