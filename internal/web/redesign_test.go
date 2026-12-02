package web_test

import (
	"math"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// tokenValues reads `--name: light-dark(#light, #dark)` or `--name: #hex` from ui.css.
func tokenValues(t *testing.T) map[string][2]string {
	t.Helper()
	css, err := os.ReadFile("static/ui.css")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][2]string{}
	pair := regexp.MustCompile(`--([a-z0-9-]+):\s*light-dark\((#[0-9a-f]{6}),\s*(#[0-9a-f]{6})\)`)
	for _, m := range pair.FindAllStringSubmatch(string(css), -1) {
		out[m[1]] = [2]string{m[2], m[3]}
	}
	single := regexp.MustCompile(`--([a-z0-9-]+):\s*(#[0-9a-f]{6});`)
	for _, m := range single.FindAllStringSubmatch(string(css), -1) {
		out[m[1]] = [2]string{m[2], m[2]}
	}
	return out
}

func luminance(hex string) float64 {
	ch := func(i int) float64 {
		v, _ := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		c := float64(v) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(0) + 0.7152*ch(1) + 0.0722*ch(2)
}

func contrast(a, b string) float64 {
	la, lb := luminance(a), luminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// S80: the colour pairs the pages use meet WCAG AA in both themes, and the accent is the one blue.
func TestS80_TokensAndContrast(t *testing.T) {
	v := tokenValues(t)
	if v["primary"] != [2]string{"#2f6fec", "#2f6fec"} {
		t.Fatalf("primary %v", v["primary"])
	}
	cases := []struct {
		fg, bg string
		min    float64
	}{
		{"ink", "canvas", 4.5}, {"ink", "surface-1", 4.5}, {"ink", "surface-3", 4.5},
		{"ink-2", "canvas", 4.5}, {"ink-2", "surface-1", 4.5}, {"ink-2", "surface-3", 4.5},
		{"ink-3", "canvas", 4.5}, {"ink-3", "surface-1", 4.5}, {"ink-3", "surface-2", 4.5},
		{"link", "canvas", 4.5}, {"link", "surface-1", 4.5},
		{"danger", "canvas", 4.5}, {"danger", "surface-1", 4.5},
		{"on-primary", "primary", 4.5}, {"on-primary", "primary-hover", 4.5},
		// UI marks (focus, star, chart bars, the switch) need 3:1 against the surfaces.
		{"primary", "canvas", 3}, {"primary", "surface-1", 3},
	}
	for _, c := range cases {
		for theme, name := range []string{"light", "dark"} {
			fg, bg := v[c.fg][theme], v[c.bg][theme]
			if fg == "" || bg == "" {
				t.Fatalf("missing token %s or %s", c.fg, c.bg)
			}
			if r := contrast(fg, bg); r < c.min {
				t.Errorf("%s: %s on %s = %.2f, want ≥ %.1f", name, c.fg, c.bg, r, c.min)
			}
		}
	}
}

var navLink = regexp.MustCompile(`<nav class="nav" aria-label="Sections">([\s\S]*?)</nav>`)

func navLabels(body string) []string {
	m := navLink.FindStringSubmatch(body)
	if m == nil {
		return nil
	}
	var out []string
	for _, l := range regexp.MustCompile(`</span>([^<]+?)\s*(?:<span class="count">|</a>)`).FindAllStringSubmatch(m[1], -1) {
		out = append(out, strings.TrimSpace(l[1]))
	}
	return out
}

// S82: the sidebar shows each role exactly its sections.
func TestS82_SidebarPerRole(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "x"})
	if got := strings.Join(navLabels(get(t, e.private.URL+"/").body), ","); got != "Artifacts,Starred,Analytics,Users,Connect" {
		t.Fatalf("operator nav %q", got)
	}
	m := e.member("m@example.test", "mika")
	r := m.get("/me")
	if got := strings.Join(navLabels(r.body), ","); got != "Artifacts,Starred,Analytics,Shared with me,Agent tokens,Settings" {
		t.Fatalf("member nav %q", got)
	}
	// The operator's sidebar lists the member as an owner shortcut.
	if !strings.Contains(get(t, e.private.URL+"/").body, `href="/?owner=mika"`) {
		t.Fatal("no owner shortcut")
	}
	m.post("/me/publish", url.Values{"title": {"S"}, "html": {"<p>s</p>"}, "slug": {"s"}})
	m.share("s", "r@example.test")
	rc := e.signIn("r@example.test")
	if got := strings.Join(navLabels(rc.get("/me/shared").body), ","); got != "Shared with me,Settings" {
		t.Fatalf("recipient nav %q", got)
	}
}

var previewFrame = regexp.MustCompile(`<iframe src="/a/([a-z0-9-]+)/raw" sandbox="([^"]+)"`)

// S83: an artifact page previews the content only where the viewer may read it.
func TestS83_PreviewRespectsAccess(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "mine"})
	r := get(t, e.private.URL+"/manage/mine")
	m := previewFrame.FindStringSubmatch(r.body)
	if m == nil || m[1] != "mine" || strings.Contains(m[2], "allow-same-origin") {
		t.Fatalf("own artifact preview %v", m)
	}
	if csp := r.header.Get("Content-Security-Policy"); !strings.Contains(csp, "frame-src 'self'") {
		t.Fatalf("CSP %q", csp)
	}
	b := e.member("m@example.test", "mika")
	b.post("/me/publish", url.Values{"title": {"Secret"}, "html": {"<p>member secret</p>"}, "slug": {"theirs"}})
	if m := previewFrame.FindStringSubmatch(b.get("/me/a/theirs").body); m == nil || m[1] != "theirs" {
		t.Fatal("member's own artifact has no preview")
	}
	op := get(t, e.private.URL+"/manage/theirs")
	if op.status != 200 || strings.Contains(op.body, "<iframe") || strings.Contains(op.body, "/a/theirs/raw") || strings.Contains(op.body, "member secret") {
		t.Fatal("operator page previews a member's private artifact")
	}
	if strings.Contains(op.header.Get("Content-Security-Policy"), "frame-src") {
		t.Fatal("operator page may frame without a preview")
	}
}
