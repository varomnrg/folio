package web_test

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

var currentTab = regexp.MustCompile(`<a href="([^"]+)" aria-current="page">(?:<span class="icon[^"]*" aria-hidden="true"></span>)?([^<]+)`)

// S43: every signed-in page has the sidebar shell and exactly one current section.
func TestS43_DesignSystemShell(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "x"})
	for p, want := range map[string]string{"/": "Artifacts", "/manage/x": "Artifacts", "/users": "Users", "/connect": "Connect"} {
		r := get(t, e.private.URL+p)
		m := currentTab.FindAllStringSubmatch(r.body, -1)
		if !strings.Contains(r.body, `<aside class="sidebar">`) || len(m) != 1 || m[0][2] != want {
			t.Fatalf("operator %s: current tabs %v", p, m)
		}
		for _, name := range []string{">Artifacts<", ">Users", ">Connect<"} {
			if !strings.Contains(r.body, name) {
				t.Fatalf("operator %s lacks tab %s", p, name)
			}
		}
	}
	b := e.member("a@example.test", "andi")
	b.post("/me/publish", url.Values{"title": {"T"}, "html": {"<p>t</p>"}, "slug": {"t"}})
	for p, want := range map[string]string{"/me": "Artifacts", "/me/a/t": "Artifacts", "/me/shared": "Shared with me", "/me/tokens": "Agent tokens", "/me/settings": "Settings"} {
		r := b.get(p)
		m := currentTab.FindAllStringSubmatch(r.body, -1)
		if r.status != 200 || len(m) != 1 || strings.TrimSpace(m[0][2]) != want {
			t.Fatalf("user %s: %d current tabs %v", p, r.status, m)
		}
		if !strings.Contains(r.body, `class="account"`) || !strings.Contains(r.body, "Sign out") {
			t.Fatalf("user %s lacks the account menu", p)
		}
	}
}

// S44: the signed-out gate is identical for shared, private-not-shared and missing artifacts.
func TestS44_GateRevealsNothing(t *testing.T) {
	e := newEnv(t)
	m := e.member("owner@example.test", "owner")
	m.post("/me/publish", url.Values{"title": {"Shared"}, "html": {"<p>s</p>"}, "slug": {"same"}})
	m.share("same", "b@example.test")
	// Three cases, compared with the slug removed so only existence could differ.
	m.post("/me/publish", url.Values{"title": {"Private"}, "html": {"<p>p</p>"}, "slug": {"priv"}})
	var bodies []string
	for _, slug := range []string{"same", "priv", "nothing-here"} {
		r := get(t, e.public.URL+"/a/"+slug+"/")
		if r.status != 404 || !strings.Contains(r.body, "Sign in to open this") || scriptTag.MatchString(r.body) {
			t.Fatalf("%s: %d gate=%v", slug, r.status, strings.Contains(r.body, "Sign in to open this"))
		}
		bodies = append(bodies, strings.ReplaceAll(r.body, "/a/"+slug+"/", "/a/SLUG/"))
	}
	if bodies[0] != bodies[1] || bodies[1] != bodies[2] {
		t.Fatal("gate bodies differ between shared, private and missing artifacts")
	}
}

// S45: sign-in from the gate returns to the artifact; anything else goes home.
func TestS45_ReturnAfterSignIn(t *testing.T) {
	e := newEnv(t)
	m := e.member("owner@example.test", "owner")
	m.post("/me/publish", url.Values{"title": {"X"}, "html": {"<p>x</p>"}, "slug": {"x"}})
	m.share("x", "b@example.test")

	signIn := func(next string) string {
		e.clock.add(3 * time.Hour) // stay under the per-address sign-in email limits
		e.browser().post("/login", url.Values{"email": {"b@example.test"}, "next": {next}})
		r := e.browser().open(e.lastLink("b@example.test", "auth"))
		if r.status != 303 {
			t.Fatalf("consume: %d", r.status)
		}
		return r.header.Get("Location")
	}
	if got := signIn("/a/x/"); got != "/a/x/" {
		t.Fatalf("next /a/x/ landed on %q", got)
	}
	for _, bad := range []string{"https://evil.example/", "//evil.example/a/x/", "/me/../x", "/a/x/../../evil", "/a/X/", "/a/x", "javascript:alert(1)"} {
		if got := signIn(bad); got != "/me/shared" {
			t.Fatalf("next %q landed on %q", bad, got)
		}
	}
	// GET /login?next= with a session redirects only to safe paths.
	e.clock.add(3 * time.Hour)
	b := e.signIn("b@example.test")
	if r := b.get("/login?next=/a/x/"); r.header.Get("Location") != "/a/x/" {
		t.Fatalf("signed-in next: %q", r.header.Get("Location"))
	}
	if r := b.get("/login?next=https://evil.example/"); r.header.Get("Location") != "/me/shared" {
		t.Fatalf("signed-in bad next: %q", r.header.Get("Location"))
	}
}

// S46: Users replaces Friends everywhere a person reads it.
func TestS46_UsersNotFriends(t *testing.T) {
	e := newEnv(t)
	e.invite("x@example.test", "xxx")
	if r := get(t, e.private.URL+"/users"); r.status != 200 || !strings.Contains(r.body, "Send invite") || !strings.Contains(r.body, "xxx") {
		t.Fatalf("/users: %d", r.status)
	}
	if r := get(t, e.private.URL+"/friends"); r.status != 301 || r.header.Get("Location") != "/users" {
		t.Fatalf("/friends: %d %q", r.status, r.header.Get("Location"))
	}
	friend := regexp.MustCompile(`(?i)friend`)
	b := e.member("a@example.test", "andi")
	pages := map[string]string{}
	for _, p := range []string{"/", "/users", "/connect"} {
		pages["private "+p] = get(t, e.private.URL+p).body
	}
	for _, p := range []string{"/me", "/me/tokens", "/me/shared", "/me/settings", "/login"} {
		pages["public "+p] = b.get(p).body
	}
	for _, m := range e.out.all() {
		pages["mail "+m.Subject] = m.Text + m.HTML
	}
	tools, _ := e.client().ListTools(t.Context(), nil)
	for _, tl := range tools.Tools {
		pages["tool "+tl.Name] = tl.Description
	}
	for name, body := range pages {
		if friend.MatchString(body) {
			t.Fatalf("%s mentions friends", name)
		}
	}
}

// S47: emails follow the design: one centred button, unsubscribe links in the footer, text in order.
func TestS47_EmailDesign(t *testing.T) {
	e := newEnv(t)
	m := e.member("owner@example.test", "owner")
	m.post("/me/publish", url.Values{"title": {"Plan"}, "html": {"<p>p</p>"}, "slug": {"plan"}})
	m.share("plan", "b@example.test")
	e.browser().post("/login", url.Values{"email": {"owner@example.test"}})
	button := regexp.MustCompile(`<a href="[^"]+" style="display:inline-block;padding:9px 18px`)
	var share, login, invite bool
	for _, msg := range e.out.all() {
		if n := len(button.FindAllString(msg.HTML, -1)); n != 1 || !strings.Contains(msg.HTML, "text-align:center") {
			t.Fatalf("%q: %d buttons", msg.Subject, n)
		}
		switch {
		case strings.Contains(msg.Subject, "shared"):
			share = true
			for _, want := range []string{"Unsubscribe from owner", "from all folio email"} {
				if !strings.Contains(msg.HTML, want) || !strings.Contains(msg.Text, want) {
					t.Fatalf("share notice lacks %q", want)
				}
			}
			ti, ta := strings.Index(msg.Text, "Open artifact:"), strings.Index(msg.Text, "Unsubscribe from owner")
			hi, ha := strings.Index(msg.HTML, "Open artifact"), strings.Index(msg.HTML, "Unsubscribe from owner")
			if ti < 0 || ta < ti || hi < 0 || ha < hi {
				t.Fatal("share notice parts out of order")
			}
		case strings.Contains(msg.Subject, "Sign in"):
			login = true
		case strings.Contains(msg.Subject, "invited"):
			invite = true
		}
	}
	if !share || !login || !invite {
		t.Fatalf("missing emails: share=%v login=%v invite=%v", share, login, invite)
	}
}

// S48: "Shared by" in the viewer bar for share recipients; "by <handle>" for another user's public page.
func TestS48_SharedBy(t *testing.T) {
	e := newEnvWith(t, envOptions{})
	e.publish(map[string]any{"slug": "op-page", "title": "Op page"})
	e.call("share_artifact", map[string]any{"slug": "op-page", "email": "b@example.test"})
	b := e.signIn("b@example.test")
	if r := b.get("/a/op-page/"); r.status != 200 || !strings.Contains(r.body, "Shared by Op") {
		t.Fatalf("recipient view: %d", r.status)
	}
	if r := get(t, e.private.URL+"/a/op-page/"); strings.Contains(r.body, "Shared by") {
		t.Fatal("operator's own view shows Shared by")
	}
	m := e.member("owner@example.test", "owner")
	m.post("/me/publish", url.Values{"title": {"Pub"}, "html": {"<p>p</p>"}, "slug": {"pub"}})
	m.post("/me/a/pub", url.Values{"action": {"publish"}})
	if r := get(t, e.public.URL+"/a/pub/"); !strings.Contains(r.body, "by owner") || strings.Contains(r.body, "Shared by") {
		t.Fatal("public user page lacks 'by owner'")
	}
	if r := m.get("/a/pub/"); strings.Contains(r.body, "by owner") {
		t.Fatal("owner's own view credits themselves")
	}
}

// S57 (dashboard part): the description set on the detail page reaches the public preview.
func TestS57_DescriptionFromDashboard(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "d", "public": true})
	if r := e.dash("d", url.Values{"action": {"set-description"}, "description": {"Quarterly numbers"}}); r.status != 303 {
		t.Fatalf("set: %d", r.status)
	}
	if r := get(t, e.public.URL+"/a/d/"); !strings.Contains(r.body, `og:description" content="Quarterly numbers"`) {
		t.Fatal("description not in the preview")
	}
	if r := e.dash("d", url.Values{"action": {"set-description"}, "description": {strings.Repeat("x", 301)}}); r.status != 400 {
		t.Fatalf("long description: %d", r.status)
	}
}

// S59: the connect guide shows the new token once, then only placeholders; it needs no script.
func TestS59_ConnectGuide(t *testing.T) {
	e := newEnv(t)
	b := e.member("a@example.test", "andi")
	if r := b.get("/me"); !strings.Contains(r.body, `href="/me/tokens"`) || !strings.Contains(r.body, "Connect your agent") {
		t.Fatal("empty Artifacts page does not link to the guide")
	}
	tok := b.token("laptop", "0")
	r := b.post("/me/tokens", url.Values{"action": {"create"}, "name": {"phone"}, "days": {"0"}})
	secret := regexp.MustCompile(`value="(folio_[A-Za-z0-9_-]+)"`).FindStringSubmatch(r.body)[1]
	for _, app := range []string{"claude mcp add", "mcp-remote", "codex mcp add", "mcpServers", "folio login"} {
		if !strings.Contains(r.body, app) {
			t.Fatalf("guide lacks %q", app)
		}
	}
	if strings.Count(r.body, secret) < 4 || !strings.Contains(r.body, e.public.URL+"/mcp") {
		t.Fatal("the new token and address are not filled into the snippets")
	}
	again := b.get("/me/tokens")
	if strings.Contains(again.body, secret) || strings.Contains(again.body, tok) || !strings.Contains(again.body, "&lt;your-token&gt;") {
		t.Fatal("reloading the tokens page shows a token")
	}
	if !strings.Contains(again.body, `<details class="card guide"`) {
		t.Fatal("guide is not a no-JavaScript details section")
	}
	if r := get(t, e.private.URL+"/connect"); !strings.Contains(r.body, e.private.URL+"/mcp") || !strings.Contains(r.body, "claude mcp add") {
		t.Fatal("operator connect page lacks the private MCP address")
	}
}
