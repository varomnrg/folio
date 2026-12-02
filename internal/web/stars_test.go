package web_test

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

// rowOrder returns the slugs of list rows in page order (rows link to /a/<slug>/ or /manage/<slug>).
var rowSlug = regexp.MustCompile(`<div class="row[^"]*">\s*(?:<form[^>]*star-form[^>]*>.*?</form>\s*)?<div class="grow"><a class="t" href="/(?:a|manage|me/a)/([a-z0-9-]+)`)

func rowOrder(body string) []string {
	var out []string
	for _, m := range rowSlug.FindAllStringSubmatch(body, -1) {
		out = append(out, m[1])
	}
	return out
}

func starredOn(body, slug string) bool {
	return strings.Contains(body, `aria-label="Unstar `+slug+`"`)
}

func (b *browser) star(slug string, on bool) resp {
	act := "star"
	if !on {
		act = "unstar"
	}
	return b.post("/me/star/"+slug, url.Values{"action": {act}, "back": {"/me"}})
}

// S73: stars are personal, pinned first, filterable, and go away with the share.
func TestS73_StarsPersonalAndPinned(t *testing.T) {
	e := newEnv(t)
	a := e.member("a@example.test", "andi")
	b := e.member("b@example.test", "budi")
	for _, s := range []string{"a1", "a2"} {
		a.post("/me/publish", url.Values{"title": {s}, "html": {"<p>x</p>"}, "slug": {s}})
		e.clock.add(time.Minute) // a2 is newer, so a1 is last without stars
	}
	b.post("/me/publish", url.Values{"title": {"b1"}, "html": {"<p>x</p>"}, "slug": {"b1"}})
	if r := b.share("b1", "a@example.test"); r.status != 303 {
		t.Fatalf("share: %d", r.status)
	}
	if got := rowOrder(a.get("/me").body); strings.Join(got, ",") != "a2,a1" {
		t.Fatalf("order before: %v", got)
	}
	for _, s := range []string{"a1", "b1"} {
		if r := a.star(s, true); r.status != 303 {
			t.Fatalf("star %s: %d", s, r.status)
		}
	}
	mine := a.get("/me").body
	if got := rowOrder(mine); strings.Join(got, ",") != "a1,a2" || !starredOn(mine, "a1") || starredOn(mine, "a2") {
		t.Fatalf("pinned: %v", got)
	}
	if got := rowOrder(a.get("/me?starred=1").body); strings.Join(got, ",") != "a1" {
		t.Fatalf("filter: %v", got)
	}
	if !starredOn(a.get("/me/shared").body, "b1") {
		t.Fatal("shared star missing")
	}
	// Nobody else sees A's stars.
	if starredOn(b.get("/me").body, "b1") {
		t.Fatal("owner sees recipient's star")
	}
	op := get(t, e.private.URL+"/").body
	if starredOn(op, "a1") || starredOn(op, "b1") {
		t.Fatal("operator sees member stars")
	}
	// Revoking the share removes A's star on it.
	if r := b.post("/me/a/b1", url.Values{"action": {"unshare"}, "email": {"a@example.test"}}); r.status != 303 {
		t.Fatalf("unshare: %d", r.status)
	}
	if e.store.IsStarred(t.Context(), e.userID("a@example.test"), "b1") {
		t.Fatal("star survived the revoked share")
	}
	// Unstar.
	a.star("a1", false)
	if starredOn(a.get("/me").body, "a1") {
		t.Fatal("unstar")
	}
}

// S74: a member stars only their own and shared artifacts; the operator stars anything, and only
// the owner's star clears an expiry.
func TestS74_WhoMayStar(t *testing.T) {
	e := newEnv(t)
	a := e.member("a@example.test", "andi")
	c := e.member("c@example.test", "citra")
	c.post("/me/publish", url.Values{"title": {"c1"}, "html": {"<p>x</p>"}, "slug": {"c1"}, "days": {"7"}})
	r := a.star("c1", true)
	unknown := a.star("no-such-thing", true)
	if r.status != 404 || r.status != unknown.status || r.body != unknown.body {
		t.Fatalf("foreign star: %d vs unknown %d", r.status, unknown.status)
	}
	if e.store.IsStarred(t.Context(), e.userID("a@example.test"), "c1") {
		t.Fatal("foreign star stored")
	}
	// Operator stars a member's artifact: allowed, expiry kept.
	if r := e.dash("c1", url.Values{"action": {"star"}, "back": {"/"}}); r.status != 303 {
		t.Fatalf("operator star: %d", r.status)
	}
	art, _ := e.store.Get(t.Context(), "c1")
	if art.ExpiresAt.IsZero() {
		t.Fatal("operator star cleared a member's expiry")
	}
	if !starredOn(get(t, e.private.URL+"/").body, "c1") {
		t.Fatal("operator star not shown")
	}
	// Star needs the dashboard's origin.
	if r := do(t, nil, "POST", e.private.URL+"/api/artifacts/c1", url.Values{"action": {"star"}}, map[string]string{"Origin": "null"}); r.status != 403 {
		t.Fatalf("cross-origin operator star: %d", r.status)
	}
	if r := do(t, a.c, "POST", e.public.URL+"/me/star/c1", url.Values{"action": {"star"}}, map[string]string{"Origin": "null"}); r.status != 403 {
		t.Fatalf("cross-origin member star: %d", r.status)
	}
	// Back must be a local path.
	pub := e.publish(map[string]any{"slug": "op1"})
	_ = pub
	r = e.dash("op1", url.Values{"action": {"star"}, "back": {"//evil.example/x"}})
	if loc := r.header.Get("Location"); loc != "/manage/op1" {
		t.Fatalf("back redirect: %q", loc)
	}
}

// S75: agents read stars and filter by them, but nothing writes stars except the dashboards.
func TestS75_AgentsReadStars(t *testing.T) {
	e := newEnv(t)
	a := e.member("a@example.test", "andi")
	tok := a.token("agent", "30")
	for _, s := range []string{"a1", "a2"} {
		a.post("/me/publish", url.Values{"title": {s}, "html": {"<p>x</p>"}, "slug": {s}})
	}
	a.star("a2", true)
	res, msg := callAs(t, e.memberMCP(tok), "list_artifacts", map[string]any{})
	if msg != "" {
		t.Fatal(msg)
	}
	list := res["artifacts"].([]any)
	if first := list[0].(map[string]any); first["slug"] != "a2" || first["starred"] != true || list[1].(map[string]any)["starred"] != false {
		t.Fatalf("mcp list: %v", list)
	}
	res, _ = callAs(t, e.memberMCP(tok), "list_artifacts", map[string]any{"starred_only": true})
	if l := res["artifacts"].([]any); len(l) != 1 || l[0].(map[string]any)["slug"] != "a2" {
		t.Fatalf("mcp starred_only: %v", l)
	}
	r := do(t, nil, "GET", e.public.URL+"/api/v1/artifacts?starred=1", nil, map[string]string{"Authorization": "Bearer " + tok})
	var out struct {
		Artifacts []map[string]any `json:"artifacts"`
	}
	_ = json.Unmarshal([]byte(r.body), &out)
	if len(out.Artifacts) != 1 || out.Artifacts[0]["slug"] != "a2" {
		t.Fatalf("api starred: %d %v", r.status, out)
	}
	// The member's stars are not the operator's.
	op := e.call("list_artifacts", map[string]any{})
	for _, it := range op["artifacts"].([]any) {
		if it.(map[string]any)["starred"] == true {
			t.Fatal("operator list shows a member star")
		}
	}
	// No tool can write stars.
	tools, _ := e.memberMCP(tok).ListTools(t.Context(), nil)
	for _, tl := range tools.Tools {
		if strings.Contains(tl.Name, "star") {
			t.Fatalf("star-writing tool %q", tl.Name)
		}
	}
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		if r := do(t, nil, m, e.public.URL+"/api/v1/artifacts/a2/star", nil, map[string]string{"Authorization": "Bearer " + tok}); r.status != 404 && r.status != 405 {
			t.Fatalf("API %s star: %d", m, r.status)
		}
	}
}

// S77: cleanup is opt-in, shown on the page, and starring by the owner keeps the page.
func TestS77_Cleanup(t *testing.T) {
	e := newEnv(t)
	a := e.member("a@example.test", "andi")
	a.post("/me/publish", url.Values{"title": {"tmp"}, "html": {"<p>x</p>"}, "slug": {"tmp"}, "days": {"7"}})
	a.post("/me/publish", url.Values{"title": {"keep"}, "html": {"<p>x</p>"}, "slug": {"keep"}})
	if art, _ := e.store.Get(t.Context(), "keep"); !art.ExpiresAt.IsZero() {
		t.Fatal("default publish set an expiry")
	}
	// Other values than 7/30/90 are ignored: kept forever.
	a.post("/me/publish", url.Values{"title": {"odd"}, "html": {"<p>x</p>"}, "slug": {"odd"}, "days": {"1"}})
	if art, _ := e.store.Get(t.Context(), "odd"); !art.ExpiresAt.IsZero() {
		t.Fatal("unoffered days set an expiry")
	}
	if !strings.Contains(a.get("/me/a/tmp").body, "Deletes in 7 days") {
		t.Fatal("detail lacks the deletion note")
	}
	if !strings.Contains(a.get("/me").body, "expires in 7d") {
		t.Fatal("list lacks the expiry note")
	}
	r := a.post("/me/star/tmp", url.Values{"action": {"star"}, "back": {"/me/a/tmp"}})
	if loc := r.header.Get("Location"); loc != "/me/a/tmp?kept=1" {
		t.Fatalf("star redirect: %q", loc)
	}
	if art, _ := e.store.Get(t.Context(), "tmp"); !art.ExpiresAt.IsZero() {
		t.Fatal("owner star kept the expiry")
	}
	if !strings.Contains(a.get("/me/a/tmp?kept=1").body, "kept forever") {
		t.Fatal("kept note missing")
	}
	// MCP and API publish without expiry keep forever too.
	tok := a.token("agent", "30")
	res, _ := callAs(t, e.memberMCP(tok), "publish_artifact", map[string]any{"title": "Agent", "html": "<p>x</p>"})
	if art, _ := e.store.Get(t.Context(), res["slug"].(string)); !art.ExpiresAt.IsZero() {
		t.Fatal("agent publish set an expiry")
	}
	// Operator: own artifact with an expiry, starred on the dashboard, is kept.
	e.publish(map[string]any{"slug": "op-tmp", "expires_in_days": 7})
	e.dash("op-tmp", url.Values{"action": {"star"}})
	if art, _ := e.store.Get(t.Context(), "op-tmp"); !art.ExpiresAt.IsZero() {
		t.Fatal("operator star on own artifact kept the expiry")
	}
}
