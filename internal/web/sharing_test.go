package web_test

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/varomnrg/folio/internal/mail"
)

// recipient signs in a share recipient through an emailed sign-in link.
func (e *env) signIn(email string) *browser {
	e.t.Helper()
	e.browser().post("/login", url.Values{"email": {email}})
	b := e.browser()
	if r := b.open(e.lastLink(email, "auth")); r.status != 303 {
		e.t.Fatalf("sign in %s: %d", email, r.status)
	}
	return b
}

func (b *browser) share(slug, email string) resp {
	return b.post("/me/a/"+slug, url.Values{"action": {"share"}, "email": {email}})
}

func TestS34_ShareAndNotice(t *testing.T) {
	e := newEnv(t)
	m := e.member("owner@example.test", "owner")
	m.post("/me/publish", url.Values{"title": {"Plan"}, "html": {"<p>plan</p>"}, "slug": {"plan"}})
	if r := m.share("plan", "new@example.test"); r.status != 303 {
		t.Fatalf("share: %d", r.status)
	}
	msgs := e.out.all()
	last := msgs[len(msgs)-1]
	if last.To != "new@example.test" || !strings.Contains(last.Subject, "owner shared") || !strings.Contains(last.Text, e.public.URL+"/a/plan/") ||
		strings.Count(last.Text, "/stop/") != 2 || !strings.Contains(last.Text, "stored unencrypted") {
		t.Fatalf("notice: %+v", last)
	}
	if r := m.share("plan", "new@example.test"); r.status != 303 || e.sentTo("new@example.test") != 1 {
		t.Fatal("re-share re-emailed")
	}
	// MCP share works too and reports the same success.
	s := e.memberMCP(m.token("a", "0"))
	if out, errText := callAs(t, s, "share_artifact", map[string]any{"slug": "plan", "email": "two@example.test"}); errText != "" || out["shared"] != true {
		t.Fatalf("mcp share: %v %s", out, errText)
	}
	out, _ := callAs(t, s, "list_shares", map[string]any{"slug": "plan"})
	if len(out["recipients"].([]any)) != 2 {
		t.Fatalf("list_shares: %v", out)
	}
}

func TestS35_RecipientViewsWithoutPassword(t *testing.T) {
	e := newEnv(t)
	m := e.member("owner@example.test", "owner")
	m.post("/me/publish", url.Values{"title": {"Plan"}, "html": {"<p>secret-plan</p>"}, "slug": {"plan"}})
	m.post("/me/a/plan", url.Values{"action": {"set-password"}, "password": {"pw-123456"}})
	m.share("plan", "r@example.test")
	// Signed out: 404 with the generic sign-in hint.
	r := get(t, e.public.URL+"/a/plan/")
	if r.status != 404 || !strings.Contains(r.body, "/login") {
		t.Fatalf("signed out: %d", r.status)
	}
	rb := e.signIn("r@example.test")
	if r := rb.get("/me/shared"); !strings.Contains(r.body, "Plan") || !strings.Contains(r.body, ">new<") {
		t.Fatal("not in Shared with me")
	}
	if r := rb.get("/a/plan/raw"); r.status != 200 || !strings.Contains(r.body, "secret-plan") {
		t.Fatalf("recipient raw: %d", r.status)
	}
	rb.get("/a/plan/")
	if r := rb.get("/me/shared"); strings.Contains(r.body, ">new<") {
		t.Fatal("still new after opening")
	}
	other := e.member("other@example.test", "other")
	if r := other.get("/a/plan/raw"); r.status != 404 {
		t.Fatalf("other user: %d", r.status)
	}
	// A recipient only sees Shared with me, not a dashboard.
	if r := rb.get("/me"); r.status != 303 || r.header.Get("Location") != "/me/shared" {
		t.Fatalf("recipient /me: %d", r.status)
	}
}

func TestS36_HistorySwitch(t *testing.T) {
	e := newEnv(t)
	m := e.member("owner@example.test", "owner")
	m.post("/me/publish", url.Values{"title": {"Doc"}, "html": {"<p>v1</p>"}, "slug": {"doc"}})
	s := e.memberMCP(m.token("a", "0"))
	callAs(t, s, "update_artifact", map[string]any{"slug": "doc", "html": "<p>v2</p>"})
	m.share("doc", "r@example.test")
	before := len(e.out.all())
	callAs(t, s, "update_artifact", map[string]any{"slug": "doc", "html": "<p>v3</p>"})
	if len(e.out.all()) != before {
		t.Fatal("update sent an email")
	}
	rb := e.signIn("r@example.test")
	if r := rb.get("/a/doc/v/1/raw"); r.status != 404 {
		t.Fatalf("history off: %d", r.status)
	}
	if r := rb.get("/a/doc/raw"); !strings.Contains(r.body, "v3") {
		t.Fatal("latest not shown")
	}
	callAs(t, s, "update_artifact", map[string]any{"slug": "doc", "share_history": true})
	if r := rb.get("/a/doc/v/1/raw"); r.status != 200 || !strings.Contains(r.body, "v1") {
		t.Fatalf("history on: %d", r.status)
	}
	m.post("/me/a/doc", url.Values{"action": {"history-off"}})
	if r := rb.get("/a/doc/v/1/raw"); r.status != 404 {
		t.Fatalf("history off via web: %d", r.status)
	}
}

func TestS37_NoticeLimits(t *testing.T) {
	lim := mail.Defaults()
	lim.SharePerSenderDay = 2
	e := newEnvWith(t, envOptions{limits: &lim})
	m := e.member("owner@example.test", "owner")
	m.post("/me/publish", url.Values{"title": {"Doc"}, "html": {"<p>x</p>"}, "slug": {"doc"}})
	for _, to := range []string{"a@example.test", "b@example.test", "c@example.test"} {
		if r := m.share("doc", to); r.status != 303 {
			t.Fatalf("share %s: %d", to, r.status)
		}
	}
	if e.sentTo("c@example.test") != 0 || e.sentTo("b@example.test") != 1 {
		t.Fatal("per-sender limit not applied")
	}
	shares, _ := e.store.SharesOf(context.Background(), "doc")
	if len(shares) != 3 {
		t.Fatal("over-limit share was not created")
	}
	e.clock.add(25 * time.Hour)
	m.share("doc", "d@example.test")
	if e.sentTo("d@example.test") != 1 {
		t.Fatal("limit did not reset")
	}
}

func TestS38_RecipientControlsAreSilent(t *testing.T) {
	e := newEnv(t)
	m := e.member("owner@example.test", "owner")
	for _, s := range []string{"a", "b", "c", "d", "e"} {
		m.post("/me/publish", url.Values{"title": {s}, "html": {"<p>x</p>"}, "slug": {s}})
	}
	m.share("a", "r@example.test")
	stop := e.lastLink("r@example.test", "stop") // the second link is "all"; take the sender one
	msg := e.out.all()[len(e.out.all())-1].Text
	senderStop := linkRE.FindAllString(msg, -1)[0]
	_ = stop
	u, _ := url.Parse(senderStop)
	if r := e.browser().get(u.Path); r.status != 200 || !strings.Contains(r.body, "this sender") {
		t.Fatalf("stop page: %d", r.status)
	}
	if n := e.sentTo("r@example.test"); n != 1 {
		t.Fatal("GET on stop link did something")
	}
	if r := e.browser().post(u.Path, url.Values{}); r.status != 200 {
		t.Fatalf("stop: %d", r.status)
	}
	r1 := m.share("b", "r@example.test")
	if e.sentTo("r@example.test") != 1 || r1.status != 303 {
		t.Fatal("blocked sender still emailed, or the sender saw a difference")
	}
	// A blocked sender's shares are hidden.
	rb := e.signIn("r@example.test")
	if r := rb.get("/me/shared"); strings.Contains(r.body, `href="/a/b/"`) {
		t.Fatal("blocked sender's share visible")
	}
	rb.post("/me/settings", url.Values{"action": {"unblock"}, "key": {"user:" + itoa(e.userID("owner@example.test"))}})
	m.share("c", "r@example.test")
	if e.sentTo("r@example.test") != 3 { // first notice, sign-in link, this notice
		t.Fatalf("unblock did not restore email: %d", e.sentTo("r@example.test"))
	}
	rb.post("/me/settings", url.Values{"action": {"notify-app"}})
	m.share("d", "r@example.test")
	if e.sentTo("r@example.test") != 3 {
		t.Fatal("in-folio-only still emailed")
	}
	if r := rb.get("/me/shared"); !strings.Contains(r.body, `href="/a/d/"`) {
		t.Fatal("in-folio-only share not listed")
	}
}

func TestS39_RevokeDisableDeleteRemoveAccess(t *testing.T) {
	e := newEnv(t)
	m := e.member("owner@example.test", "owner")
	for _, s := range []string{"one", "two", "three"} {
		m.post("/me/publish", url.Values{"title": {s}, "html": {"<p>x</p>"}, "slug": {s}})
		m.share(s, "r@example.test")
	}
	rb := e.signIn("r@example.test")
	m.post("/me/a/one", url.Values{"action": {"unshare"}, "email": {"r@example.test"}})
	if rb.get("/a/one/raw").status != 404 {
		t.Fatal("revoked share still opens")
	}
	m.post("/me/a/two", url.Values{"action": {"delete"}})
	if rb.get("/a/two/raw").status != 404 {
		t.Fatal("deleted artifact opens")
	}
	e.friendAction("owner@example.test", "disable", nil)
	if rb.get("/a/three/raw").status != 404 || strings.Contains(rb.get("/me/shared").body, "three") {
		t.Fatal("disabled owner's share still visible")
	}
	e.friendAction("owner@example.test", "enable", nil)
	if rb.get("/a/three/raw").status != 200 {
		t.Fatal("re-enabled owner's share not restored")
	}
	m = e.signIn("owner@example.test")
	m.post("/me/settings", url.Values{"action": {"delete-account"}, "confirm": {"owner@example.test"}})
	if rb.get("/a/three/raw").status != 404 {
		t.Fatal("deleted owner's share opens")
	}
}

func TestS40_DeleteMyData(t *testing.T) {
	e := newEnv(t)
	m := e.member("owner@example.test", "owner")
	m.post("/me/publish", url.Values{"title": {"A"}, "html": {"<p>x</p>"}, "slug": {"a"}})
	m.post("/me/publish", url.Values{"title": {"B"}, "html": {"<p>x</p>"}, "slug": {"b"}})
	m.share("a", "r@example.test")
	rb := e.signIn("r@example.test")
	rb.post("/me/settings", url.Values{"action": {"delete-account"}, "confirm": {"r@example.test"}})
	if _, err := e.store.UserByEmail(context.Background(), "r@example.test"); err == nil {
		t.Fatal("recipient kept")
	}
	var n int
	e.store.DB().QueryRow("SELECT count(*) FROM suppressions").Scan(&n)
	var raw string
	e.store.DB().QueryRow("SELECT hex(email_hmac) FROM suppressions").Scan(&raw)
	if n != 1 || strings.Contains(strings.ToLower(raw), "72406578616d706c65") {
		t.Fatal("suppression missing or reversible")
	}
	before := e.sentTo("r@example.test")
	m.share("b", "r@example.test")
	if e.sentTo("r@example.test") != before {
		t.Fatal("suppressed address emailed")
	}
	// Signing in again (asked for by the person) clears the suppression.
	e.signIn("r@example.test")
	e.store.DB().QueryRow("SELECT count(*) FROM suppressions").Scan(&n)
	if n != 0 {
		t.Fatal("suppression not cleared on sign-in")
	}
}

func TestS41_OperatorShares(t *testing.T) {
	e := newEnvWith(t, envOptions{operatorEmail: "op@example.test"})
	m := e.member("owner@example.test", "owner")
	m.post("/me/publish", url.Values{"title": {"For op"}, "html": {"<p>for-op</p>"}, "slug": {"for-op"}})
	m.post("/me/publish", url.Values{"title": {"Not for op"}, "html": {"<p>nope</p>"}, "slug": {"not-for-op"}})
	m.share("for-op", "op@example.test")
	if r := get(t, e.private.URL+"/"); !strings.Contains(r.body, "Shared with me") || !strings.Contains(r.body, "For op") {
		t.Fatal("not on the operator dashboard")
	}
	if r := get(t, e.private.URL+"/a/for-op/raw"); r.status != 200 || !strings.Contains(r.body, "for-op") {
		t.Fatalf("operator open: %d", r.status)
	}
	if r := get(t, e.private.URL+"/a/not-for-op/raw"); r.status != 404 {
		t.Fatalf("unshared friend's artifact on private site: %d", r.status)
	}
	msgs := e.out.all()
	text := msgs[len(msgs)-1].Text
	priv, pub := strings.Index(text, e.private.URL+"/a/for-op/"), strings.Index(text, e.public.URL+"/a/for-op/")
	if priv < 0 || pub < 0 || priv > pub {
		t.Fatalf("operator notice links: %q", text)
	}
	// The operator's notice also works through the public site after sign-in.
	ob := e.signIn("op@example.test")
	if r := ob.get("/a/for-op/raw"); r.status != 200 {
		t.Fatalf("operator public sign-in: %d", r.status)
	}
	// Operator shares its own artifacts from the dashboard.
	e.publish(map[string]any{"slug": "mine"})
	r := do(t, nil, "POST", e.private.URL+"/api/shares/mine", url.Values{"action": {"share"}, "email": {"friend2@example.test"}},
		map[string]string{"Origin": e.private.URL})
	if r.status != 303 || e.sentTo("friend2@example.test") != 1 || !strings.Contains(e.out.all()[len(e.out.all())-1].Subject, "Op shared") {
		t.Fatalf("operator share: %d", r.status)
	}
	if r := do(t, nil, "POST", e.private.URL+"/api/shares/mine", url.Values{"action": {"share"}, "email": {"x@example.test"}}, nil); r.status != 403 {
		t.Fatalf("operator share without origin: %d", r.status)
	}
}

func TestS42_OnlyOwnersShareOnlyPrivate(t *testing.T) {
	e := newEnv(t)
	a := e.member("a@example.test", "aaa")
	b := e.member("b@example.test", "bbb")
	a.post("/me/publish", url.Values{"title": {"A"}, "html": {"<p>x</p>"}, "slug": {"a"}})
	a.post("/me/publish", url.Values{"title": {"P"}, "html": {"<p>x</p>"}, "slug": {"p"}})
	a.post("/me/a/p", url.Values{"action": {"publish"}})
	if r := b.share("a", "z@example.test"); r.status != 404 {
		t.Fatalf("non-owner share: %d", r.status)
	}
	if r := a.share("p", "z@example.test"); r.status != 400 {
		t.Fatalf("public share: %d", r.status)
	}
	if r := a.share("a", "a@example.test"); r.status != 400 {
		t.Fatalf("self share: %d", r.status)
	}
	if _, errText := callAs(t, e.client(), "share_artifact", map[string]any{"slug": "a", "email": "z@example.test"}); errText == "" {
		t.Fatal("operator shared a friend's artifact")
	}
	if r := do(t, nil, "POST", e.private.URL+"/api/shares/a", url.Values{"action": {"share"}, "email": {"z@example.test"}},
		map[string]string{"Origin": e.private.URL}); r.status != 404 {
		t.Fatalf("operator dashboard shared a friend's artifact: %d", r.status)
	}
	if e.sentTo("z@example.test") != 0 {
		t.Fatal("refused share sent email")
	}
}
