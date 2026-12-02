package web_test

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var (
	scriptTag = regexp.MustCompile(`(?i)<script\b`)
	assetRef  = regexp.MustCompile(`(?i)(?:src|href)="([^"]+)"`)
	inlineJS  = regexp.MustCompile(`(?i)\son[a-z]+=|javascript:|\sstyle="`)
)

func TestUI_S1_ArtifactsStaySandboxed(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "x", "public": true})
	for _, base := range []string{e.private.URL, e.public.URL} {
		csp := get(t, base+"/a/x/raw").header.Get("Content-Security-Policy")
		if !strings.HasPrefix(csp, "sandbox ") || strings.Contains(csp, "allow-same-origin") || strings.Contains(csp, "script-src") {
			t.Fatalf("raw CSP %q", csp)
		}
	}
}

func TestUI_S2_PublicPagesCarryNoScript(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "open", "public": true})
	e.publish(map[string]any{"slug": "locked", "public": true, "password": "a-password"})
	for _, p := range []string{"/a/open/", "/a/locked/", "/a/missing/", "/"} {
		r := get(t, e.public.URL+p)
		if scriptTag.MatchString(r.body) {
			t.Fatalf("public %s has a script element", p)
		}
		if csp := r.header.Get("Content-Security-Policy"); strings.Contains(csp, "script-src") {
			t.Fatalf("public %s CSP grants scripts: %q", p, csp)
		}
	}
}

func TestUI_S3_PrivatePagesLoadOnlyFirstPartyScript(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "x"})
	for _, p := range []string{"/", "/manage/x", "/a/x/"} {
		r := get(t, e.private.URL+p)
		csp := r.header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe-") {
			t.Fatalf("%s CSP %q", p, csp)
		}
		if !scriptTag.MatchString(r.body) {
			t.Fatalf("%s does not load folio.js", p)
		}
		if inlineJS.MatchString(r.body) {
			t.Fatalf("%s has inline script or style attributes", p)
		}
		for _, m := range assetRef.FindAllStringSubmatch(r.body, -1) {
			u := m[1]
			if strings.HasPrefix(u, "/static/") || strings.HasPrefix(u, "/a/") || strings.HasPrefix(u, "/manage/") || u == "/" || u == "/users" || u == "/connect" || u == "/analytics" || u == "/?starred=1" || u == "/?public=1" || strings.HasPrefix(u, "/?owner=") || u == "raw" || u == "download" || strings.HasPrefix(u, "http://127.0.0.1") {
				continue
			}
			t.Fatalf("%s references %q", p, u)
		}
	}
}

func TestUI_S4_WorksWithoutJavaScript(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "x"})
	detail := get(t, e.private.URL+"/manage/x").body
	for _, want := range []string{`name="action" value="set-password"`, `name="action" value="set-expiry"`, `value="publish"`, `?confirm=delete`} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail page lacks no-JS control %q", want)
		}
	}
	confirm := get(t, e.private.URL+"/manage/x?confirm=delete").body
	if !strings.Contains(confirm, `form="delete-form"`) {
		t.Fatal("confirm page lacks a delete button")
	}
	if r := e.dash("x", url.Values{"action": {"publish"}, "back": {"/"}}); r.status != 303 || r.header.Get("Location") != "/" {
		t.Fatalf("dashboard menu form: %d %s", r.status, r.header.Get("Location"))
	}
	if r := e.dash("x", url.Values{"action": {"delete"}}); r.status != 303 {
		t.Fatalf("delete: %d", r.status)
	}
	if get(t, e.private.URL+"/a/x/raw").status != 404 {
		t.Fatal("delete without JS did not apply")
	}
}

func TestUI_S8_StaticAssets(t *testing.T) {
	e := newEnv(t)
	body := get(t, e.private.URL+"/").body
	refs := regexp.MustCompile(`/static/([0-9a-f]{12})/[^"]+`).FindAllString(body, -1)
	if len(refs) < 4 {
		t.Fatalf("expected stylesheet and script references, got %v", refs)
	}
	for _, ref := range refs {
		r := get(t, e.private.URL+ref)
		if r.status != 200 || !strings.Contains(r.header.Get("Cache-Control"), "immutable") {
			t.Fatalf("%s: %d %q", ref, r.status, r.header.Get("Cache-Control"))
		}
	}
	version := strings.Split(refs[0], "/")[2]
	for _, p := range []string{"/static/000000000000/css/base.css", "/static/" + version + "/nope.css", "/static/" + version + "/templates/head.html"} {
		if r := get(t, e.private.URL+p); r.status != 404 {
			t.Fatalf("%s: %d", p, r.status)
		}
	}
	// Path escapes never serve a file outside static/ (the mux cleans "..", then it is a plain miss).
	for _, p := range []string{"/static/" + version + "/../web.go", "/static/" + version + "/%2e%2e/web.go"} {
		if r := do(t, noRedirect(nil), "GET", e.private.URL+p, nil, nil); r.status == 200 {
			t.Fatalf("%s served a file", p)
		}
	}
	// Fonts and module scripts get correct types.
	if ct := get(t, e.private.URL+"/static/"+version+"/folio.js").header.Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("folio.js type %q", ct)
	}
	if ct := get(t, e.private.URL+"/static/"+version+"/vendor/fonts/GeistMono-Variable.woff2").header.Get("Content-Type"); ct != "font/woff2" {
		t.Fatalf("font type %q", ct)
	}
}

// Browsers send "Origin: null" on same-site form posts under Referrer-Policy no-referrer, which the
// dashboard's origin check rejects; folio's own pages must let their forms carry their origin.
func TestUI_S4_FormsKeepTheirOrigin(t *testing.T) {
	e := newEnv(t)
	for _, base := range []string{e.private.URL, e.public.URL} {
		if rp := get(t, base+"/").header.Get("Referrer-Policy"); rp != "same-origin" {
			t.Fatalf("%s Referrer-Policy %q", base, rp)
		}
	}
}
