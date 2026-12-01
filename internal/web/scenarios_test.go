package web_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/varomnrg/folio/internal/api"
	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/config"
	"github.com/varomnrg/folio/internal/mail"
	"github.com/varomnrg/folio/internal/mcpserver"
	"github.com/varomnrg/folio/internal/members"
	"github.com/varomnrg/folio/internal/store"
	"github.com/varomnrg/folio/internal/web"
)

const token = "test-operator-token-0123456789abcdef"

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type env struct {
	t       *testing.T
	store   *store.Store
	svc     *artifacts.Service
	clock   *clock
	private *httptest.Server
	public  *httptest.Server
	mcp     *mcp.ClientSession
	acc     *members.Accounts
	out     *outbox
}

// outbox is a fake mail sender that records messages.
type outbox struct {
	mu   sync.Mutex
	msgs []mail.Message
}

func (o *outbox) Send(_ context.Context, m mail.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.msgs = append(o.msgs, m)
	return nil
}

func (o *outbox) all() []mail.Message {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]mail.Message(nil), o.msgs...)
}

// envOptions tweak newEnv.
type envOptions struct {
	noMail        bool
	operatorEmail string
	limits        *mail.Limits
}

func newEnv(t *testing.T) *env { t.Helper(); return newEnvWith(t, envOptions{}) }

func newEnvWith(t *testing.T, o envOptions) *env {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := &clock{t: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	st.SetClock(c.now)
	e := &env{t: t, store: st, clock: c}
	e.svc = &artifacts.Service{Store: st, MaxBytes: 5 << 20, Now: c.now}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	var privateH, publicH http.Handler
	e.private = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { privateH.ServeHTTP(w, r) }))
	e.public = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { publicH.ServeHTTP(w, r) }))
	t.Cleanup(e.private.Close)
	t.Cleanup(e.public.Close)
	e.svc.PrivateBase, e.svc.PublicBase = e.private.URL, e.public.URL

	limits := mail.Defaults()
	if o.limits != nil {
		limits = *o.limits
	}
	e.out = &outbox{}
	e.acc = &members.Accounts{
		Store: st, Svc: e.svc, PublicBase: e.public.URL, PrivateBase: e.private.URL,
		OperatorName: "Op", OperatorEmail: o.operatorEmail, DefaultQuota: 200 << 20, Log: log,
		Limiter: &mail.Limiter{DB: st.DB(), Limits: limits, Now: c.now},
	}
	if !o.noMail {
		e.acc.Mail = e.out
	}
	var memberMCP http.Handler
	if e.acc.Enabled() {
		memberMCP = mcpserver.MemberHandler(e.svc, e.acc, 16<<20)
	}
	app, err := web.NewApp(context.Background(), e.svc, e.acc, mcpserver.Handler(e.svc, e.acc, token, 16<<20), memberMCP, "", log)
	if err != nil {
		t.Fatal(err)
	}
	app.API = api.Private(e.svc, e.acc, token, 16<<20)
	if e.acc.Enabled() {
		app.MemberAPI = api.Public(e.svc, e.acc, 16<<20)
	}
	privateH, publicH = app.PrivateHandler(e.private.URL), app.PublicHandler(e.public.URL)
	return e
}

type bearer struct{ base http.RoundTripper }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+token)
	return b.base.RoundTrip(r)
}

func (e *env) client() *mcp.ClientSession {
	if e.mcp != nil {
		return e.mcp
	}
	c := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	s, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: e.private.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer{http.DefaultTransport}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { s.Close() })
	e.mcp = s
	return s
}

func (e *env) call(name string, args map[string]any) map[string]any {
	e.t.Helper()
	res, err := e.client().CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		e.t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		e.t.Fatalf("%s returned an error: %v", name, res.Content)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var out map[string]any
	json.Unmarshal(b, &out)
	return out
}

func (e *env) publish(args map[string]any) map[string]any {
	if _, ok := args["html"]; !ok {
		args["html"] = "<!doctype html><p>hello</p>"
	}
	if _, ok := args["title"]; !ok {
		args["title"] = "Test"
	}
	return e.call("publish_artifact", args)
}

type resp struct {
	status int
	body   string
	header http.Header
}

func do(t *testing.T, c *http.Client, method, u string, form url.Values, headers map[string]string) resp {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, _ := http.NewRequest(method, u, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if c == nil {
		c = noRedirect(nil)
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, string(b), res.Header}
}

func noRedirect(jar http.CookieJar) *http.Client {
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func get(t *testing.T, u string) resp { return do(t, nil, "GET", u, nil, nil) }

func (e *env) dash(slug string, form url.Values) resp {
	return do(e.t, nil, "POST", e.private.URL+"/api/artifacts/"+slug, form, map[string]string{"Origin": e.private.URL})
}

func TestS1_PublishPrivate(t *testing.T) {
	e := newEnv(t)
	out := e.publish(map[string]any{"title": "Q4 Budget Review"})
	if out["slug"] != "q4-budget-review" || out["version"] != float64(1) {
		t.Fatalf("unexpected result %v", out)
	}
	if out["url"] != e.private.URL+"/a/q4-budget-review/" {
		t.Fatalf("url = %v", out["url"])
	}
	if _, ok := out["public_url"]; ok {
		t.Fatal("private artifact returned a public_url")
	}
	if r := get(t, e.private.URL+"/a/q4-budget-review/raw"); r.status != 200 || !strings.Contains(r.body, "hello") {
		t.Fatalf("private raw: %d", r.status)
	}
	for _, p := range []string{"/a/q4-budget-review/", "/a/q4-budget-review/raw"} {
		if r := get(t, e.public.URL+p); r.status != 404 || strings.Contains(r.body, "hello") {
			t.Fatalf("public %s: %d", p, r.status)
		}
	}
}

func TestS2_SlugCollisionNeverOverwrites(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "report", "html": "<p>first</p>"})
	out := e.publish(map[string]any{"slug": "report", "html": "<p>second</p>"})
	if out["slug"] != "report-2" {
		t.Fatalf("slug = %v", out["slug"])
	}
	if r := get(t, e.private.URL+"/a/report/raw"); !strings.Contains(r.body, "first") {
		t.Fatal("original artifact was overwritten")
	}
	if out := e.publish(map[string]any{"slug": "mcp"}); out["slug"] != "mcp-2" {
		t.Fatalf("reserved slug assigned: %v", out["slug"])
	}
}

func TestS3_PublishPublic(t *testing.T) {
	e := newEnv(t)
	out := e.publish(map[string]any{"title": "Shared", "public": true})
	if out["public_url"] != e.public.URL+"/a/shared/" {
		t.Fatalf("public_url = %v", out["public_url"])
	}
	if r := get(t, e.public.URL+"/a/shared/"); r.status != 200 || !strings.Contains(r.body, "<iframe") {
		t.Fatalf("public viewer: %d", r.status)
	}
	if r := get(t, e.public.URL+"/a/shared/raw"); r.status != 200 || !strings.Contains(r.body, "hello") {
		t.Fatalf("public raw: %d", r.status)
	}
}

func TestS4_UpdateKeepsHistory(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "report", "html": "<p>one</p>", "public": true})
	out := e.call("update_artifact", map[string]any{"slug": "report", "html": "<p>two</p>"})
	if out["version"] != float64(2) {
		t.Fatalf("version = %v", out["version"])
	}
	if r := get(t, e.private.URL+"/a/report/raw"); !strings.Contains(r.body, "two") {
		t.Fatal("current is not version 2")
	}
	if r := get(t, e.private.URL+"/a/report/v/1/raw"); r.status != 200 || !strings.Contains(r.body, "one") {
		t.Fatalf("private v1: %d", r.status)
	}
	if r := get(t, e.public.URL+"/a/report/v/1/raw"); r.status != 404 {
		t.Fatalf("public v1: %d", r.status)
	}
	got := e.call("get_artifact", map[string]any{"slug": "report", "version": 1})
	if got["html"] != "<p>one</p>" {
		t.Fatalf("get_artifact v1 = %v", got["html"])
	}
}

func TestS5_PasswordGate(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "secret", "html": "<p>classified</p>", "public": true, "password": "hunter22"})
	for _, base := range []string{e.private.URL, e.public.URL} {
		for _, p := range []string{"/a/secret/", "/a/secret/raw"} {
			r := get(t, base+p)
			if r.status != 401 || strings.Contains(r.body, "classified") {
				t.Fatalf("%s%s without cookie: %d", base, p, r.status)
			}
		}
		jar, _ := cookiejar.New(nil)
		c := noRedirect(jar)
		if r := do(t, c, "POST", base+"/a/secret/unlock", url.Values{"password": {"wrong"}}, nil); r.status != 401 {
			t.Fatalf("wrong password: %d", r.status)
		}
		if r := do(t, c, "POST", base+"/a/secret/unlock", url.Values{"password": {"hunter22"}}, nil); r.status != 303 {
			t.Fatalf("right password: %d", r.status)
		}
		if r := do(t, c, "GET", base+"/a/secret/raw", nil, nil); r.status != 200 || !strings.Contains(r.body, "classified") {
			t.Fatalf("unlocked raw: %d", r.status)
		}
	}
}

func TestS6_PasswordChangeInvalidatesUnlocks(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "secret", "password": "first-pass"})
	jar, _ := cookiejar.New(nil)
	c := noRedirect(jar)
	do(t, c, "POST", e.private.URL+"/a/secret/unlock", url.Values{"password": {"first-pass"}}, nil)
	if r := do(t, c, "GET", e.private.URL+"/a/secret/raw", nil, nil); r.status != 200 {
		t.Fatalf("before change: %d", r.status)
	}
	e.call("update_artifact", map[string]any{"slug": "secret", "password": "second-pass"})
	if r := do(t, c, "GET", e.private.URL+"/a/secret/raw", nil, nil); r.status != 401 {
		t.Fatalf("old cookie after password change: %d", r.status)
	}
	// The cookie also expires on its own.
	do(t, c, "POST", e.private.URL+"/a/secret/unlock", url.Values{"password": {"second-pass"}}, nil)
	e.clock.add(13 * time.Hour)
	if r := do(t, c, "GET", e.private.URL+"/a/secret/raw", nil, nil); r.status != 401 {
		t.Fatalf("expired cookie: %d", r.status)
	}
}

func TestS7_UnlockRateLimit(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "secret", "public": true, "password": "right-one"})
	for i := 1; i <= 11; i++ {
		// A spoofed X-Forwarded-For must not create a fresh budget: the public listener here has
		// no trusted client-IP header, so the TCP peer is counted.
		r := do(t, nil, "POST", e.public.URL+"/a/secret/unlock", url.Values{"password": {"wrong"}},
			map[string]string{"X-Forwarded-For": "203.0.113." + string(rune('0'+i%10))})
		want := 401
		if i == 11 {
			want = 429
		}
		if r.status != want {
			t.Fatalf("attempt %d: %d, want %d", i, r.status, want)
		}
	}
	e.clock.add(61 * time.Second)
	if r := do(t, nil, "POST", e.public.URL+"/a/secret/unlock", url.Values{"password": {"right-one"}}, nil); r.status != 303 {
		t.Fatalf("after window: %d", r.status)
	}
}

func TestS8_Expiry(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "brief", "public": true, "expires_in_days": 1})
	if r := get(t, e.public.URL+"/a/brief/"); r.status != 200 {
		t.Fatalf("before expiry: %d", r.status)
	}
	e.clock.add(25 * time.Hour)
	if r := get(t, e.public.URL+"/a/brief/"); r.status != 404 {
		t.Fatalf("public after expiry: %d", r.status)
	}
	if r := get(t, e.private.URL+"/a/brief/raw"); r.status != 410 {
		t.Fatalf("private after expiry: %d", r.status)
	}
	if r := get(t, e.private.URL+"/"); !strings.Contains(r.body, "expired") {
		t.Fatal("dashboard does not show expired")
	}
	if n, _ := e.store.SweepExpired(context.Background(), 7*24*time.Hour); n != 0 {
		t.Fatal("swept before the grace period")
	}
	e.clock.add(7 * 24 * time.Hour)
	if n, _ := e.store.SweepExpired(context.Background(), 7*24*time.Hour); n != 1 {
		t.Fatalf("swept %d", n)
	}
}

func TestS9_SandboxIsolation(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "x", "public": true})
	for _, base := range []string{e.private.URL, e.public.URL} {
		raw := get(t, base+"/a/x/raw")
		csp := raw.header.Get("Content-Security-Policy")
		if !strings.HasPrefix(csp, "sandbox allow-scripts") || strings.Contains(csp, "allow-same-origin") {
			t.Fatalf("raw CSP %q", csp)
		}
		if raw.header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatal("raw lacks nosniff")
		}
		view := get(t, base+"/a/x/")
		m := regexp.MustCompile(`<iframe[^>]*sandbox="([^"]*)"`).FindStringSubmatch(view.body)
		if m == nil || strings.Contains(m[1], "allow-same-origin") || !strings.Contains(m[1], "allow-scripts") {
			t.Fatalf("viewer iframe sandbox %v", m)
		}
		if !strings.Contains(view.header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatal("viewer can be framed")
		}
	}
}

func TestS10_OriginCheck(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "x"})
	for _, origin := range []string{"null", "https://evil.example", ""} {
		r := do(t, nil, "POST", e.private.URL+"/api/artifacts/x", url.Values{"action": {"publish"}}, map[string]string{"Origin": origin})
		if r.status != 403 {
			t.Fatalf("origin %q: %d", origin, r.status)
		}
	}
	if a, _ := e.store.Get(context.Background(), "x"); a.Public {
		t.Fatal("a rejected request changed the artifact")
	}
	if r := e.dash("x", url.Values{"action": {"publish"}}); r.status != 303 {
		t.Fatalf("same origin: %d", r.status)
	}
	if a, _ := e.store.Get(context.Background(), "x"); !a.Public {
		t.Fatal("same-origin publish did not apply")
	}
}

func TestS11_PublicRouterHasNoOperatorSurface(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "x", "public": true})
	cases := []struct{ method, path string }{
		{"GET", "/"}, {"GET", "/manage/x"}, {"POST", "/api/artifacts/x"}, {"GET", "/friends"}, {"POST", "/api/friends"}, {"GET", "/users"}, {"POST", "/api/users"}, {"GET", "/connect"},
		{"POST", "/api/shares/x"}, {"POST", "/mcp"}, {"GET", "/mcp"},
	}
	for _, c := range cases {
		r := do(t, nil, c.method, e.public.URL+c.path, url.Values{"action": {"delete"}},
			map[string]string{"Authorization": "Bearer " + token, "Origin": e.public.URL})
		// The public /mcp is the member endpoint: the operator token is refused there (401).
		if r.status != 404 && r.status != 405 && !(c.path == "/mcp" && r.status == 401) {
			t.Fatalf("%s %s on public: %d", c.method, c.path, r.status)
		}
	}
	if _, err := e.store.Get(context.Background(), "x"); err != nil {
		t.Fatal("public router deleted an artifact")
	}
}

func TestS12_MCPTokenRequired(t *testing.T) {
	e := newEnv(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	for _, auth := range []string{"", "Bearer wrong", "Bearer " + token + "x", token} {
		req, _ := http.NewRequest("POST", e.private.URL+"/mcp", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatalf("auth %q: %d", auth, res.StatusCode)
		}
	}
	tools, err := e.client().ListTools(context.Background(), nil)
	if err != nil || len(tools.Tools) != 10 {
		t.Fatalf("tools: %v %v", err, tools)
	}

	// Without a configured token, /mcp does not exist and startup warns.
	_, warnings, err := config.Load(func(string) string { return "" })
	if err != nil || len(warnings) == 0 {
		t.Fatalf("no-token config: %v %v", err, warnings)
	}
	st, _ := store.Open(t.TempDir())
	defer st.Close()
	svc := &artifacts.Service{Store: st, PrivateBase: "http://localhost:8080", MaxBytes: 1 << 20, Now: time.Now}
	app, _ := web.NewApp(context.Background(), svc, nil, nil, nil, "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv := httptest.NewServer(app.PrivateHandler("http://localhost:8080"))
	defer srv.Close()
	if r := do(t, nil, "POST", srv.URL+"/mcp", nil, nil); r.status != 404 {
		t.Fatalf("/mcp without token configured: %d", r.status)
	}
}

func TestS13_DashboardActions(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "x", "html": "<p>body</p>"})
	step := func(form url.Values) {
		t.Helper()
		if r := e.dash("x", form); r.status != 303 {
			t.Fatalf("%v: %d", form, r.status)
		}
	}
	step(url.Values{"action": {"publish"}})
	if get(t, e.public.URL+"/a/x/raw").status != 200 {
		t.Fatal("publish not reflected on public")
	}
	step(url.Values{"action": {"set-password"}, "password": {"dash-pass"}})
	if get(t, e.public.URL+"/a/x/raw").status != 401 || get(t, e.private.URL+"/a/x/raw").status != 401 {
		t.Fatal("password not enforced on both routers")
	}
	step(url.Values{"action": {"clear-password"}})
	step(url.Values{"action": {"set-expiry"}, "days": {"1"}})
	e.clock.add(25 * time.Hour)
	if get(t, e.public.URL+"/a/x/raw").status != 404 || get(t, e.private.URL+"/a/x/raw").status != 410 {
		t.Fatal("expiry not reflected")
	}
	step(url.Values{"action": {"clear-expiry"}})
	if get(t, e.public.URL+"/a/x/raw").status != 200 {
		t.Fatal("clear-expiry not reflected")
	}
	step(url.Values{"action": {"unpublish"}})
	if get(t, e.public.URL+"/a/x/raw").status != 404 {
		t.Fatal("unpublish not reflected")
	}
	if r := get(t, e.private.URL+"/manage/x"); r.status != 200 || !strings.Contains(r.body, "v1") {
		t.Fatalf("detail page: %d", r.status)
	}
	step(url.Values{"action": {"delete"}})
	if get(t, e.private.URL+"/a/x/raw").status != 404 {
		t.Fatal("delete not reflected")
	}
	if r := get(t, e.private.URL+"/?q=nothing"); r.status != 200 {
		t.Fatalf("dashboard: %d", r.status)
	}
}

func TestS14_ZeroConfigurationAndNoDeploymentSpecifics(t *testing.T) {
	cfg, warnings, err := config.Load(func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PrivateAddr != "127.0.0.1:8080" || cfg.PublicEnabled() || cfg.MCPEnabled() || cfg.MailEnabled() || len(warnings) != 2 {
		t.Fatalf("defaults: %+v %v", cfg, warnings)
	}
	root, _ := filepath.Abs("../..")
	out, err := exec.Command("git", "-C", root, "grep", "-IinE", "taurelio|atlas|komplek", "--", ".", ":!*_test.go").CombinedOutput()
	if err == nil {
		t.Fatalf("deployment-specific strings in the repository:\n%s", out)
	}
	if _, statErr := os.Stat(filepath.Join(root, ".git")); statErr != nil {
		t.Skip("not a git checkout")
	}
}
