package web_test

import (
	"regexp"
	"strings"
	"testing"
)

// The exact script-free policy of folio's public pages (publicPageCSP).
const landingCSP = "default-src 'none'; style-src 'self'; font-src 'self'; img-src 'self' data:; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

func hasLink(body, href string) bool { return strings.Contains(body, `href="`+href+`"`) }

// S78: the public site's / is a script-free landing page.
func TestS78_Landing(t *testing.T) {
	e := newEnv(t)

	r := e.browser().get("/")
	if r.status != 200 {
		t.Fatalf("status %d", r.status)
	}
	if got := r.header.Get("Content-Security-Policy"); got != landingCSP {
		t.Errorf("CSP %q", got)
	}
	if strings.Contains(strings.ToLower(r.body), "<script") {
		t.Error("landing page has a script")
	}
	for _, img := range []string{"sprint", "incident", "checklist", "dashboard"} {
		m := regexp.MustCompile(`src="(/static/[^"]*/landing/` + img + `\.jpg)"`).FindStringSubmatch(r.body)
		if m == nil {
			t.Errorf("no %s image", img)
			continue
		}
		if s := e.browser().get(m[1]); s.status != 200 || !strings.HasPrefix(s.header.Get("Content-Type"), "image/jpeg") || len(s.body) > 60000 {
			t.Errorf("%s image: %d %s %d bytes", img, s.status, s.header.Get("Content-Type"), len(s.body))
		}
	}
	if !hasLink(r.body, "/login") || hasLink(r.body, "/me") {
		t.Error("signed-out visitor should see Sign in and not Your pages")
	}
	if strings.Contains(r.body, "Timothy") {
		t.Error("landing copy must be generic")
	}

	// A signed-in member sees Your pages instead.
	m := e.member("lena@example.test", "lena").get("/")
	if m.status != 200 || !hasLink(m.body, "/me") || hasLink(m.body, "/login") {
		t.Errorf("member view: %d, me=%v login=%v", m.status, hasLink(m.body, "/me"), hasLink(m.body, "/login"))
	}

	// The private site's / is still the operator dashboard.
	p := do(t, nil, "GET", e.private.URL+"/", nil, map[string]string{"Authorization": "Bearer " + token})
	if !strings.Contains(p.body, "operator") || strings.Contains(p.body, "What your AI makes") {
		t.Errorf("private /: %d", p.status)
	}
}

func TestS78_LandingMembersOff(t *testing.T) {
	e := newEnvWith(t, envOptions{noMail: true})
	r := e.browser().get("/")
	if r.status != 200 || hasLink(r.body, "/login") || !strings.Contains(r.body, "private") {
		t.Errorf("members off: %d login=%v", r.status, hasLink(r.body, "/login"))
	}
}
