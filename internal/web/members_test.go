package web_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/varomnrg/folio/internal/mail"
	"github.com/varomnrg/folio/internal/store"
)

var linkRE = regexp.MustCompile(`https?://[^\s"<]+/(invite|auth|stop)/[A-Za-z0-9_-]+`)

// lastLink returns the newest emailed link of a kind sent to addr.
func (e *env) lastLink(addr, kind string) string {
	e.t.Helper()
	msgs := e.out.all()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].To != addr {
			continue
		}
		for _, m := range linkRE.FindAllStringSubmatch(msgs[i].Text, -1) {
			if m[1] == kind {
				return m[0]
			}
		}
	}
	e.t.Fatalf("no %s link emailed to %s", kind, addr)
	return ""
}

func (e *env) sentTo(addr string) int {
	n := 0
	for _, m := range e.out.all() {
		if m.To == addr {
			n++
		}
	}
	return n
}

// browser is a cookie-carrying client on the public site.
type browser struct {
	e *env
	c *http.Client
}

func (e *env) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{e: e, c: noRedirect(jar)}
}

func (b *browser) get(path string) resp { return do(b.e.t, b.c, "GET", b.e.public.URL+path, nil, nil) }

func (b *browser) post(path string, form url.Values) resp {
	return do(b.e.t, b.c, "POST", b.e.public.URL+path, form, map[string]string{"Origin": b.e.public.URL})
}

// open follows an emailed link: GET shows a button, POST consumes it.
func (b *browser) open(link string) resp {
	u, _ := url.Parse(link)
	if r := b.get(u.Path); r.status != 200 {
		b.e.t.Fatalf("GET %s: %d", u.Path, r.status)
	}
	return b.post(u.Path, url.Values{})
}

func (e *env) invite(email, handle string) {
	e.t.Helper()
	r := do(e.t, nil, "POST", e.private.URL+"/api/users", url.Values{"action": {"invite"}, "email": {email}, "handle": {handle}},
		map[string]string{"Origin": e.private.URL})
	if r.status != 303 {
		e.t.Fatalf("invite: %d %s", r.status, r.body)
	}
}

// member invites and signs in a member, returning their browser.
func (e *env) member(email, handle string) *browser {
	e.t.Helper()
	e.invite(email, handle)
	b := e.browser()
	if r := b.open(e.lastLink(email, "invite")); r.status != 303 || r.header.Get("Location") != "/me" {
		e.t.Fatalf("accept: %d %s", r.status, r.header.Get("Location"))
	}
	return b
}

func (e *env) userID(email string) int64 {
	u, err := e.store.UserByEmail(context.Background(), email)
	if err != nil {
		e.t.Fatal(err)
	}
	return u.ID
}

func (e *env) friendAction(email, action string, extra url.Values) resp {
	f := url.Values{"action": {action}, "id": {itoa(e.userID(email))}}
	for k, v := range extra {
		f[k] = v
	}
	return do(e.t, nil, "POST", e.private.URL+"/api/users", f, map[string]string{"Origin": e.private.URL})
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// token creates an agent token for a signed-in member.
func (b *browser) token(name string, days string) string {
	b.e.t.Helper()
	r := b.post("/me/tokens", url.Values{"action": {"create"}, "name": {name}, "days": {days}})
	m := regexp.MustCompile(`value="(folio_[A-Za-z0-9_-]+)"`).FindStringSubmatch(r.body)
	if r.status != 200 || m == nil {
		b.e.t.Fatalf("create token: %d", r.status)
	}
	return m[1]
}

type tokenRT struct{ tok string }

func (t tokenRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.tok)
	return http.DefaultTransport.RoundTrip(r)
}

func (e *env) memberMCP(tok string) *mcp.ClientSession {
	e.t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	s, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: e.public.URL + "/mcp", HTTPClient: &http.Client{Transport: tokenRT{tok}}, DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { s.Close() })
	return s
}

// callAs calls a tool and returns (structured result, tool error text).
func callAs(t *testing.T, s *mcp.ClientSession, name string, args map[string]any) (map[string]any, string) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		b, _ := json.Marshal(res.Content)
		return nil, string(b)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var out map[string]any
	json.Unmarshal(b, &out)
	return out, ""
}

func mcpStatus(t *testing.T, endpoint, tok string) int {
	req, _ := http.NewRequest("POST", endpoint, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestS18_InviteAndAccept(t *testing.T) {
	e := newEnv(t)
	e.invite("friend@example.test", "andi")
	if e.sentTo("friend@example.test") != 1 {
		t.Fatal("invite email not sent once")
	}
	link := e.lastLink("friend@example.test", "invite")
	u, _ := url.Parse(link)
	b := e.browser()
	// GET alone changes nothing.
	b.get(u.Path)
	b.get(u.Path)
	if us, _ := e.store.UserByEmail(context.Background(), "friend@example.test"); us.Status != "invited" {
		t.Fatal("GET activated the invite")
	}
	// Copy invite link issues a new link and voids the emailed one, without email.
	r := e.friendAction("friend@example.test", "copy-link", nil)
	copied := regexp.MustCompile(`value="(http[^"]+/invite/[^"]+)"`).FindStringSubmatch(r.body)
	if r.status != 200 || copied == nil || e.sentTo("friend@example.test") != 1 {
		t.Fatalf("copy link: %d", r.status)
	}
	if r := b.post(u.Path, url.Values{}); r.status != 410 {
		t.Fatalf("voided link: %d", r.status)
	}
	if r := b.open(copied[1]); r.status != 303 || r.header.Get("Location") != "/me" {
		t.Fatalf("accept: %d", r.status)
	}
	if r := b.get("/me"); r.status != 200 {
		t.Fatalf("/me after accept: %d", r.status)
	}
	cu, _ := url.Parse(copied[1])
	if r := e.browser().post(cu.Path, url.Values{}); r.status != 410 {
		t.Fatalf("reused link: %d", r.status)
	}
	// An invite older than 7 days is dead.
	e.invite("late@example.test", "late")
	old := e.lastLink("late@example.test", "invite")
	e.clock.add(7*24*time.Hour + time.Minute)
	ou, _ := url.Parse(old)
	if r := e.browser().get(ou.Path); r.status != 410 {
		t.Fatalf("expired invite: %d", r.status)
	}
}

func TestS19_SignInLinksDoNotEnumerate(t *testing.T) {
	e := newEnv(t)
	e.member("active@example.test", "active")
	e.member("off@example.test", "off")
	e.friendAction("off@example.test", "disable", nil)
	e.invite("pending@example.test", "pending")
	before := len(e.out.all())
	var bodies []string
	for _, addr := range []string{"active@example.test", "off@example.test", "nobody@example.test", "pending@example.test"} {
		r := e.browser().post("/login", url.Values{"email": {addr}})
		bodies = append(bodies, r.body)
		if r.status != 200 {
			t.Fatalf("login %s: %d", addr, r.status)
		}
	}
	for _, b := range bodies[1:] {
		if b != bodies[0] {
			t.Fatal("login responses differ")
		}
	}
	msgs := e.out.all()[before:]
	if len(msgs) != 1 || msgs[0].To != "active@example.test" {
		t.Fatalf("emailed %d messages", len(msgs))
	}
	link := e.lastLink("active@example.test", "auth")
	b := e.browser()
	if r := b.open(link); r.status != 303 {
		t.Fatalf("sign in: %d", r.status)
	}
	if r := e.browser().open2(link); r.status != 410 {
		t.Fatalf("reused sign-in link: %d", r.status)
	}
	e.browser().post("/login", url.Values{"email": {"active@example.test"}})
	late := e.lastLink("active@example.test", "auth")
	e.clock.add(16 * time.Minute)
	lu, _ := url.Parse(late)
	if r := e.browser().post(lu.Path, url.Values{}); r.status != 410 {
		t.Fatalf("expired sign-in link: %d", r.status)
	}
}

// open2 posts to a link without the GET check.
func (b *browser) open2(link string) resp {
	u, _ := url.Parse(link)
	return b.post(u.Path, url.Values{})
}

func TestS20_EmailLimits(t *testing.T) {
	lim := mail.Defaults()
	lim.GlobalPerDay = 8
	e := newEnvWith(t, envOptions{limits: &lim})
	e.member("a@example.test", "aaa") // 1 email
	n := func() int { return e.sentTo("a@example.test") }
	for i := 0; i < 4; i++ {
		e.browser().post("/login", url.Values{"email": {"a@example.test"}})
	}
	if n() != 1+3 {
		t.Fatalf("per-address hourly limit: %d emails", n())
	}
	// Per-IP: 10 requests an hour, counted whether or not they send.
	e.clock.add(2 * time.Hour)
	for i := 0; i < 11; i++ {
		e.browser().post("/login", url.Values{"email": {"nobody@example.test"}})
	}
	if r := e.browser().post("/login", url.Values{"email": {"a@example.test"}}); r.status != 200 || n() != 4 {
		t.Fatalf("per-IP limit: %d emails", n())
	}
	// Global daily limit: 8 in total; reached, nothing is sent and the dashboard warns.
	e.clock.add(2 * time.Hour)
	for i := 0; i < 5; i++ {
		e.invite("x"+itoa(int64(i))+"@example.test", "x"+itoa(int64(i))+"x")
	}
	if total := len(e.out.all()); total != 8 {
		t.Fatalf("global limit: %d emails", total)
	}
	if !strings.Contains(get(t, e.private.URL+"/").body, "email limit is reached") {
		t.Fatal("no dashboard warning")
	}
}

func TestS21_Sessions(t *testing.T) {
	e := newEnv(t)
	b := e.member("s@example.test", "sss")
	var c *http.Cookie
	u, _ := url.Parse(e.public.URL)
	for _, k := range b.c.Jar.Cookies(u) {
		c = k
	}
	if c == nil || c.Name != "folio_s" {
		t.Fatalf("session cookie %+v", c)
	}
	r := do(t, nil, "GET", e.public.URL+"/me", nil, nil)
	if r.status != 303 {
		t.Fatalf("/me without session: %d", r.status)
	}
	// Idle 29 days twice: renewed on use.
	e.clock.add(29 * 24 * time.Hour)
	if b.get("/me").status != 200 {
		t.Fatal("session expired early")
	}
	e.clock.add(29 * 24 * time.Hour)
	if b.get("/me").status != 200 {
		t.Fatal("session not renewed")
	}
	e.clock.add(31 * 24 * time.Hour)
	if b.get("/me").status != 303 {
		t.Fatal("idle session survived 31 days")
	}
	// Sign out everywhere ends every session.
	b1 := e.member("t@example.test", "ttt")
	e.browser().post("/login", url.Values{"email": {"t@example.test"}})
	b2 := e.browser()
	b2.open(e.lastLink("t@example.test", "auth"))
	b1.post("/me/settings", url.Values{"action": {"signout-all"}})
	if b2.get("/me").status != 303 {
		t.Fatal("sign out everywhere left a session")
	}
}

func TestS21_SecureCookieShape(t *testing.T) {
	// Over https the cookie is __Host-, Secure, HttpOnly, SameSite=Lax, Path=/.
	e := newEnv(t)
	e.invite("h@example.test", "hhh")
	link := e.lastLink("h@example.test", "invite")
	u, _ := url.Parse(link)
	req, _ := http.NewRequest("POST", e.public.URL+u.Path, nil)
	req.Header.Set("Origin", e.public.URL)
	res, err := noRedirect(nil).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	sc := res.Header.Get("Set-Cookie")
	if !strings.Contains(sc, "HttpOnly") || !strings.Contains(sc, "SameSite=Lax") || !strings.Contains(sc, "Path=/") {
		t.Fatalf("cookie %q", sc)
	}
}

func TestS22_PublicWritesNeedPublicOrigin(t *testing.T) {
	e := newEnv(t)
	b := e.member("o@example.test", "ooo")
	for _, origin := range []string{"", "null", e.private.URL, "https://evil.example"} {
		h := map[string]string{}
		if origin != "" {
			h["Origin"] = origin
		}
		r := do(t, b.c, "POST", e.public.URL+"/me/publish", url.Values{"title": {"x"}, "html": {"<p>x</p>"}}, h)
		if r.status != 403 {
			t.Fatalf("origin %q: %d", origin, r.status)
		}
	}
	if list, _ := e.store.List(context.Background(), "", store.AllOwners); len(list) != 0 {
		t.Fatal("a cross-origin publish was stored")
	}
}

func TestS23_MembersOwnOnlyTheirArtifacts(t *testing.T) {
	e := newEnv(t)
	a := e.member("a@example.test", "aaa")
	b := e.member("b@example.test", "bbb")
	a.post("/me/publish", url.Values{"title": {"A secret"}, "html": {"<p>a-secret</p>"}, "slug": {"a-secret"}})
	for _, p := range []string{"/a/a-secret/", "/a/a-secret/raw", "/me/a/a-secret", "/a/a-secret/v/1/raw"} {
		r := b.get(p)
		if r.status != 404 || strings.Contains(r.body, "a-secret</p>") {
			t.Fatalf("B %s: %d", p, r.status)
		}
	}
	if r := b.post("/me/a/a-secret", url.Values{"action": {"delete"}}); r.status != 303 {
		t.Fatalf("B delete: %d", r.status)
	}
	if _, err := e.store.Get(context.Background(), "a-secret"); err != nil {
		t.Fatal("B deleted A's artifact")
	}
	if r := b.get("/me"); strings.Contains(r.body, "A secret") {
		t.Fatal("B lists A's artifact")
	}
	if r := a.get("/a/a-secret/raw"); r.status != 200 || !strings.Contains(r.body, "a-secret") {
		t.Fatalf("A own: %d", r.status)
	}
	s := e.memberMCP(b.token("b agent", "0"))
	if _, errText := callAs(t, s, "get_artifact", map[string]any{"slug": "a-secret"}); errText == "" {
		t.Fatal("B's agent read A's artifact")
	}
	if _, errText := callAs(t, s, "delete_artifact", map[string]any{"slug": "a-secret"}); errText == "" {
		t.Fatal("B's agent deleted A's artifact")
	}
	out, _ := callAs(t, s, "list_artifacts", map[string]any{})
	if arts := out["artifacts"].([]any); len(arts) != 0 {
		t.Fatal("B's agent lists A's artifacts")
	}
}

func TestS24_MemberAgentsStayPrivate(t *testing.T) {
	e := newEnv(t)
	b := e.member("m@example.test", "mmm")
	s := e.memberMCP(b.token("agent", "0"))
	if _, errText := callAs(t, s, "publish_artifact", map[string]any{"title": "x", "html": "<p>x</p>", "public": true}); !strings.Contains(errText, "only you can make") {
		t.Fatalf("public publish not refused: %s", errText)
	}
	out, _ := callAs(t, s, "publish_artifact", map[string]any{"title": "Mine", "html": "<p>x</p>"})
	if out["public"] == true || out["url"] != e.public.URL+"/a/mine/" && out["slug"] != "mine" {
		t.Fatalf("publish: %v", out)
	}
	if _, errText := callAs(t, s, "update_artifact", map[string]any{"slug": "mine", "public": true}); errText == "" {
		t.Fatal("agent made it public")
	}
	if a, _ := e.store.Get(context.Background(), "mine"); a.Public {
		t.Fatal("artifact became public")
	}
	b.post("/me/a/mine", url.Values{"action": {"publish"}})
	if a, _ := e.store.Get(context.Background(), "mine"); !a.Public {
		t.Fatal("member's own click did not publish")
	}
	if r := get(t, e.public.URL+"/a/mine/raw"); r.status != 200 {
		t.Fatalf("public view: %d", r.status)
	}
}

func TestS25_APITokens(t *testing.T) {
	e := newEnv(t)
	b := e.member("k@example.test", "kkk")
	tok := b.token("laptop", "0")
	if !strings.HasPrefix(tok, "folio_") {
		t.Fatal("token prefix")
	}
	if r := b.get("/me/tokens"); strings.Contains(r.body, tok) {
		t.Fatal("token shown again")
	}
	var raw string
	e.store.DB().QueryRow("SELECT hex(hash) FROM api_tokens").Scan(&raw)
	if strings.Contains(strings.ToLower(raw), strings.ToLower(tok)) || len(raw) != 64 {
		t.Fatal("token not stored as a hash")
	}
	pub := e.public.URL + "/mcp"
	if mcpStatus(t, pub, tok) != 200 {
		t.Fatal("token refused")
	}
	if mcpStatus(t, pub, token) != 401 {
		t.Fatal("public /mcp accepted the operator token")
	}
	if mcpStatus(t, e.private.URL+"/mcp", tok) != 401 {
		t.Fatal("private /mcp accepted a member token")
	}
	// Regenerate kills the old secret.
	toks, _ := e.store.APITokens(context.Background(), e.userID("k@example.test"))
	r := b.post("/me/tokens", url.Values{"action": {"regenerate"}, "id": {itoa(toks[0].ID)}, "name": {"laptop"}})
	nt := regexp.MustCompile(`value="(folio_[A-Za-z0-9_-]+)"`).FindStringSubmatch(r.body)
	if nt == nil || mcpStatus(t, pub, tok) != 401 || mcpStatus(t, pub, nt[1]) != 200 {
		t.Fatal("regenerate")
	}
	b.post("/me/tokens", url.Values{"action": {"revoke"}, "id": {itoa(toks[0].ID)}})
	if mcpStatus(t, pub, nt[1]) != 401 {
		t.Fatal("revoked token works")
	}
	// Expiry is checked at use.
	exp := b.token("short", "30")
	e.clock.add(31 * 24 * time.Hour)
	if mcpStatus(t, pub, exp) != 401 {
		t.Fatal("expired token works")
	}
	b = e.browser()
	e.browser().post("/login", url.Values{"email": {"k@example.test"}})
	b.open(e.lastLink("k@example.test", "auth"))
	// At most 10.
	for i := 0; i < 9; i++ {
		b.token("t"+itoa(int64(i)), "0")
	}
	if r := b.post("/me/tokens", url.Values{"action": {"create"}, "name": {"eleven"}, "days": {"0"}}); r.status != 400 {
		t.Fatalf("11th token: %d", r.status)
	}
}

func TestS26_Quota(t *testing.T) {
	e := newEnv(t)
	b := e.member("q@example.test", "qqq")
	e.friendAction("q@example.test", "quota", url.Values{"quota_mib": {"1"}})
	big := "<p>" + strings.Repeat("x", 600<<10) + "</p>"
	if r := b.post("/me/publish", url.Values{"title": {"one"}, "html": {big}, "slug": {"one"}}); r.status != 303 {
		t.Fatalf("first publish: %d", r.status)
	}
	r := b.post("/me/publish", url.Values{"title": {"two"}, "html": {big}})
	if r.status != 400 || !strings.Contains(r.body, "quota") {
		t.Fatalf("over quota publish: %d", r.status)
	}
	s := e.memberMCP(b.token("a", "0"))
	if _, errText := callAs(t, s, "update_artifact", map[string]any{"slug": "one", "html": big}); !strings.Contains(errText, "quota") {
		t.Fatalf("over quota update: %s", errText)
	}
	if list, _ := e.store.List(context.Background(), "", e.userID("q@example.test")); len(list) != 1 || list[0].CurrentVer != 1 {
		t.Fatal("over-quota write stored something")
	}
}

func TestS27_OperatorCannotOpenFriendsPrivateContent(t *testing.T) {
	e := newEnv(t)
	b := e.member("f@example.test", "fff")
	b.post("/me/publish", url.Values{"title": {"Diary"}, "html": {"<p>dear-diary</p>"}, "slug": {"diary"}})
	dash := get(t, e.private.URL+"/").body
	if !strings.Contains(dash, "Diary") || !strings.Contains(dash, "fff") {
		t.Fatal("dashboard does not list the friend's artifact")
	}
	for _, p := range []string{"/a/diary/", "/a/diary/raw", "/a/diary/v/1/", "/a/diary/v/1/raw"} {
		r := get(t, e.private.URL+p)
		if r.status != 404 || strings.Contains(r.body, "dear-diary") {
			t.Fatalf("private %s: %d", p, r.status)
		}
	}
	if r := get(t, e.private.URL+"/manage/diary"); r.status != 200 || strings.Contains(r.body, "dear-diary") || strings.Contains(r.body, "/v/1/") {
		t.Fatalf("detail leaks content: %d", r.status)
	}
	if _, errText := callAs(t, e.client(), "get_artifact", map[string]any{"slug": "diary"}); errText == "" {
		t.Fatal("operator get_artifact read it")
	}
	if _, errText := callAs(t, e.client(), "update_artifact", map[string]any{"slug": "diary", "title": "x"}); errText == "" {
		t.Fatal("operator update_artifact changed it")
	}
	if _, errText := callAs(t, e.client(), "delete_artifact", map[string]any{"slug": "diary"}); errText == "" {
		t.Fatal("operator delete_artifact deleted it")
	}
	// The dashboard can lock, release and delete.
	b.post("/me/a/diary", url.Values{"action": {"publish"}})
	e.dash("diary", url.Values{"action": {"lock"}})
	if a, _ := e.store.Get(context.Background(), "diary"); a.Public || !a.OperatorLocked {
		t.Fatal("lock")
	}
	e.dash("diary", url.Values{"action": {"unlock"}})
	if a, _ := e.store.Get(context.Background(), "diary"); a.OperatorLocked {
		t.Fatal("release")
	}
	if r := e.dash("diary", url.Values{"action": {"set-password"}, "password": {"x"}}); r.status != 400 {
		t.Fatalf("operator changed a friend's artifact: %d", r.status)
	}
	e.dash("diary", url.Values{"action": {"delete"}})
	if _, err := e.store.Get(context.Background(), "diary"); err == nil {
		t.Fatal("delete")
	}
	// A friend's public artifact opens normally for the operator.
	b.post("/me/publish", url.Values{"title": {"Open"}, "html": {"<p>open-one</p>"}, "slug": {"open-one"}})
	b.post("/me/a/open-one", url.Values{"action": {"publish"}})
	if r := get(t, e.private.URL+"/a/open-one/raw"); r.status != 200 {
		t.Fatalf("friend's public artifact on private site: %d", r.status)
	}
}

func TestS28_OperatorLock(t *testing.T) {
	e := newEnv(t)
	b := e.member("l@example.test", "lll")
	b.post("/me/publish", url.Values{"title": {"Thing"}, "html": {"<p>x</p>"}, "slug": {"thing"}})
	b.post("/me/a/thing", url.Values{"action": {"publish"}})
	e.dash("thing", url.Values{"action": {"lock"}})
	if r := b.post("/me/a/thing", url.Values{"action": {"publish"}}); r.status != 400 {
		t.Fatalf("locked publish via web: %d", r.status)
	}
	if r := b.get("/me/a/thing"); !strings.Contains(r.body, "operator made this artifact private") {
		t.Fatal("no lock note")
	}
	s := e.memberMCP(b.token("a", "0"))
	callAs(t, s, "update_artifact", map[string]any{"slug": "thing", "html": "<p>v2</p>"})
	if a, _ := e.store.Get(context.Background(), "thing"); a.Public || a.CurrentVer != 2 {
		t.Fatal("locked artifact: update should work, publish should not")
	}
	e.dash("thing", url.Values{"action": {"unlock"}})
	b.post("/me/a/thing", url.Values{"action": {"publish"}})
	if a, _ := e.store.Get(context.Background(), "thing"); !a.Public {
		t.Fatal("released artifact cannot be published")
	}
}

func TestS29_Disable(t *testing.T) {
	e := newEnv(t)
	b := e.member("d@example.test", "ddd")
	tok := b.token("a", "0")
	b.post("/me/publish", url.Values{"title": {"Pub"}, "html": {"<p>x</p>"}, "slug": {"pub"}})
	b.post("/me/a/pub", url.Values{"action": {"publish"}})
	e.friendAction("d@example.test", "disable", nil)
	if b.get("/me").status != 303 || mcpStatus(t, e.public.URL+"/mcp", tok) != 401 {
		t.Fatal("disabled member still signed in")
	}
	for _, base := range []string{e.public.URL, e.private.URL} {
		if r := get(t, base+"/a/pub/raw"); r.status != 404 {
			t.Fatalf("disabled member's artifact on %s: %d", base, r.status)
		}
	}
	e.friendAction("d@example.test", "enable", nil)
	if r := get(t, e.public.URL+"/a/pub/raw"); r.status != 200 {
		t.Fatalf("re-enabled: %d", r.status)
	}
	if mcpStatus(t, e.public.URL+"/mcp", tok) != 200 {
		t.Fatal("unexpired token should work again")
	}
}

func TestS30_AccountDeletion(t *testing.T) {
	e := newEnv(t)
	b := e.member("del@example.test", "del")
	b.post("/me/publish", url.Values{"title": {"Gone"}, "html": {"<p>x</p>"}, "slug": {"gone"}})
	tok := b.token("a", "0")
	if r := b.post("/me/settings", url.Values{"action": {"delete-account"}, "confirm": {"wrong@example.test"}}); r.status != 400 {
		t.Fatalf("wrong confirmation: %d", r.status)
	}
	if _, err := e.store.Get(context.Background(), "gone"); err != nil {
		t.Fatal("wrong confirmation deleted")
	}
	b.post("/me/settings", url.Values{"action": {"delete-account"}, "confirm": {"DEL@example.test "}})
	if _, err := e.store.UserByEmail(context.Background(), "del@example.test"); err == nil {
		t.Fatal("user kept")
	}
	if _, err := e.store.Get(context.Background(), "gone"); err == nil {
		t.Fatal("artifact kept")
	}
	if mcpStatus(t, e.public.URL+"/mcp", tok) != 401 || b.get("/me").status != 303 {
		t.Fatal("token or session survived")
	}
	if out := e.publish(map[string]any{"slug": "gone"}); out["slug"] != "gone" {
		t.Fatal("slug not freed")
	}
}

func TestS31_InfoMenuAndNamespace(t *testing.T) {
	e := newEnv(t)
	b := e.member("n@example.test", "andi")
	b.post("/me/publish", url.Values{"title": {"Report"}, "html": {"<p>x</p>"}, "slug": {"report"}})
	b.post("/me/a/report", url.Values{"action": {"publish"}})
	r := get(t, e.public.URL+"/a/report/")
	if !strings.Contains(r.body, "Published by <b>andi</b>") || scriptTag.MatchString(r.body) {
		t.Fatal("friend's page: publisher missing or script present")
	}
	op := e.publish(map[string]any{"slug": "report", "public": true})
	if op["slug"] != "report-2" {
		t.Fatalf("collision: %v", op["slug"])
	}
	if r := get(t, e.public.URL+"/a/report-2/"); strings.Contains(r.body, "Published by") {
		t.Fatal("operator page shows a publisher")
	}
}

func TestS32_ThemeSwitchOnSignedInPagesOnly(t *testing.T) {
	e := newEnv(t)
	b := e.member("th@example.test", "theme")
	b.post("/me/publish", url.Values{"title": {"T"}, "html": {"<p>x</p>"}, "slug": {"t"}})
	b.post("/me/a/t", url.Values{"action": {"publish"}})
	for _, p := range []string{"/me", "/me/a/t", "/me/tokens", "/me/shared", "/me/settings"} {
		r := b.get(p)
		if !strings.Contains(r.body, "data-theme-switch") || !themeScript.MatchString(r.body) {
			t.Fatalf("%s has no theme switch", p)
		}
		if csp := r.header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "unsafe") {
			t.Fatalf("%s CSP %q", p, csp)
		}
	}
	for _, p := range []string{"/", "/users", "/connect"} {
		if r := get(t, e.private.URL+p); !strings.Contains(r.body, "data-theme-switch") {
			t.Fatalf("operator %s has no theme switch", p)
		}
	}
	e.invite("x@example.test", "xxx")
	inv, _ := url.Parse(e.lastLink("x@example.test", "invite"))
	for _, p := range []string{"/a/t/", "/login", inv.Path, "/a/missing/"} {
		r := get(t, e.public.URL+p)
		if scriptTag.MatchString(r.body) || strings.Contains(r.header.Get("Content-Security-Policy"), "script-src") {
			t.Fatalf("public %s carries script", p)
		}
	}
}

func TestS33_WithoutSMTP(t *testing.T) {
	e := newEnvWith(t, envOptions{noMail: true})
	for _, p := range []string{"/login", "/me", "/mcp"} {
		if r := get(t, e.public.URL+p); r.status != 404 && r.status != 405 {
			t.Fatalf("public %s without mail: %d", p, r.status)
		}
	}
	for _, p := range []string{"/users", "/friends"} {
		if r := get(t, e.private.URL+p); r.status != 404 {
			t.Fatalf("%s without mail: %d", p, r.status)
		}
	}
	tools, _ := e.client().ListTools(context.Background(), nil)
	if len(tools.Tools) != 7 {
		t.Fatalf("tools without mail: %d", len(tools.Tools))
	}
}
