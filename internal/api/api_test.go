package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/varomnrg/folio/internal/api"
	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/mail"
	"github.com/varomnrg/folio/internal/mcpserver"
	"github.com/varomnrg/folio/internal/members"
	"github.com/varomnrg/folio/internal/store"
	"github.com/varomnrg/folio/internal/web"
)

const opToken = "test-operator-token-0123456789abcdef"

type sink struct {
	mu sync.Mutex
	n  int
}

func (s *sink) Send(context.Context, mail.Message) error {
	s.mu.Lock()
	s.n++
	s.mu.Unlock()
	return nil
}

type env struct {
	t       *testing.T
	st      *store.Store
	svc     *artifacts.Service
	acc     *members.Accounts
	private *httptest.Server
	public  *httptest.Server
	clock   time.Time
	mu      sync.Mutex
}

func (e *env) now() time.Time { e.mu.Lock(); defer e.mu.Unlock(); return e.clock }
func (e *env) advance(d time.Duration) {
	e.mu.Lock()
	e.clock = e.clock.Add(d)
	e.mu.Unlock()
}

func newEnv(t *testing.T) *env {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	e := &env{t: t, st: st, clock: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)}
	st.SetClock(e.now)
	e.svc = &artifacts.Service{Store: st, MaxBytes: 5 << 20, Now: e.now, WriteLimits: artifacts.NewWriteLimiter()}
	e.svc.WriteLimits.Now = e.now
	var privateH, publicH http.Handler
	e.private = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { privateH.ServeHTTP(w, r) }))
	e.public = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { publicH.ServeHTTP(w, r) }))
	t.Cleanup(e.private.Close)
	t.Cleanup(e.public.Close)
	e.svc.PrivateBase, e.svc.PublicBase = e.private.URL, e.public.URL
	e.acc = &members.Accounts{
		Store: st, Svc: e.svc, PublicBase: e.public.URL, PrivateBase: e.private.URL, Mail: &sink{},
		OperatorName: "Op", DefaultQuota: 200 << 20, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Limiter: &mail.Limiter{DB: st.DB(), Limits: mail.Defaults(), Now: e.now},
	}
	app, err := web.NewApp(context.Background(), e.svc, e.acc, mcpserver.Handler(e.svc, e.acc, opToken, 16<<20),
		mcpserver.MemberHandler(e.svc, e.acc, 16<<20), "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	app.API = api.Private(e.svc, e.acc, opToken, 16<<20)
	app.MemberAPI = api.Public(e.svc, e.acc, 16<<20)
	privateH, publicH = app.PrivateHandler(e.private.URL), app.PublicHandler(e.public.URL)
	return e
}

// member creates an active member and returns an agent token.
func (e *env) member(email, handle string, quota int64) string {
	e.t.Helper()
	ctx := context.Background()
	u, err := e.st.Invite(ctx, email, handle, quota)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.st.SetUserStatus(ctx, u.ID, "active"); err != nil {
		e.t.Fatal(err)
	}
	u, _ = e.st.UserByID(ctx, u.ID)
	tok, err := e.acc.CreateToken(ctx, u, "cli", 0)
	if err != nil {
		e.t.Fatal(err)
	}
	return tok
}

type result struct {
	status int
	body   map[string]any
	raw    string
	header http.Header
}

func call(t *testing.T, base, tok, method, path string, body any, extra map[string]string) result {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, base+path, rd)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	out := result{status: res.StatusCode, raw: string(b), header: res.Header}
	_ = json.Unmarshal(b, &out.body)
	return out
}

func page(html string) string { return "<!doctype html><title>t</title><p>" + html + "</p>" }

// S53: the API returns what the MCP tools return for the same inputs.
func TestS53_APIMirrorsMCP(t *testing.T) {
	e := newEnv(t)
	c := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	sess, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: e.private.URL + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: roundTrip(func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+opToken) })},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	tool := func(name string, args map[string]any) map[string]any {
		res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %v", name, err, res)
		}
		b, _ := json.Marshal(res.StructuredContent)
		var m map[string]any
		json.Unmarshal(b, &m)
		return m
	}
	strip := func(m map[string]any) map[string]any {
		delete(m, "slug")
		delete(m, "url")
		delete(m, "public_url")
		return m
	}
	eq := func(what string, a, b any) {
		t.Helper()
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(b)
		if string(x) != string(y) {
			t.Errorf("%s differs:\n api: %s\n mcp: %s", what, x, y)
		}
	}

	in := map[string]any{"title": "Mirror", "html": page("hi"), "description": "A mirror."}
	viaMCP := tool("publish_artifact", in)
	mcpSlug := viaMCP["slug"]
	r := call(t, e.private.URL, opToken, "POST", "/api/v1/artifacts", in, nil)
	if r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.raw)
	}
	slug := r.body["slug"].(string)
	if r.body["description"] != "A mirror." {
		t.Errorf("description not kept: %v", r.body)
	}
	eq("publish", strip(r.body), strip(viaMCP))

	r = call(t, e.private.URL, opToken, "PATCH", "/api/v1/artifacts/"+slug, map[string]any{"html": page("v2"), "description": "Changed."}, nil)
	viaMCP = tool("update_artifact", map[string]any{"slug": mcpSlug, "html": page("v2"), "description": "Changed."})
	if r.status != 200 {
		t.Fatalf("update: %d %s", r.status, r.raw)
	}
	eq("update", strip(r.body), strip(viaMCP))

	r = call(t, e.private.URL, opToken, "GET", "/api/v1/artifacts/"+slug, nil, nil)
	eq("get", strip(r.body), strip(tool("get_artifact", map[string]any{"slug": slug})))

	r = call(t, e.private.URL, opToken, "GET", "/api/v1/artifacts?q=mirror", nil, nil)
	if r.status != 200 || len(r.body["artifacts"].([]any)) != 2 {
		t.Errorf("list: %d %s", r.status, r.raw)
	}
	eq("list", r.body, tool("list_artifacts", map[string]any{"query": "mirror"}))

	r = call(t, e.private.URL, opToken, "POST", "/api/v1/artifacts/"+slug+"/shares", map[string]any{"email": "a@example.com"}, nil)
	eq("share", r.body, tool("share_artifact", map[string]any{"slug": slug, "email": "a@example.com"}))
	r = call(t, e.private.URL, opToken, "GET", "/api/v1/artifacts/"+slug+"/shares", nil, nil)
	eq("shares", r.body, tool("list_shares", map[string]any{"slug": slug}))
	r = call(t, e.private.URL, opToken, "DELETE", "/api/v1/artifacts/"+slug+"/shares/a@example.com", nil, nil)
	eq("unshare", r.body, tool("unshare_artifact", map[string]any{"slug": slug, "email": "a@example.com"}))

	r = call(t, e.private.URL, opToken, "DELETE", "/api/v1/artifacts/"+slug, nil, nil)
	if r.status != 200 || r.body["deleted"] != true {
		t.Errorf("delete: %d %s", r.status, r.raw)
	}
	r = call(t, e.private.URL, opToken, "GET", "/api/v1/artifacts/"+slug, nil, nil)
	if r.status != 404 {
		t.Errorf("get deleted: %d", r.status)
	}
	// The same error text as the MCP tool.
	if _, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: "get_artifact", Arguments: map[string]any{"slug": slug}}); err != nil {
		t.Fatal(err)
	}
	if want := "no artifact with slug " + slug; r.body["error"] != want {
		t.Errorf("error text %q, want %q", r.body["error"], want)
	}
	if cc := r.header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	if r.header.Get("Access-Control-Allow-Origin") != "" {
		t.Error("CORS must not be enabled")
	}
}

type roundTrip func(*http.Request)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	f(r)
	return http.DefaultTransport.RoundTrip(r)
}

// S54: tokens stay on their own site; cookies alone never authenticate.
func TestS54_TokensStayOnTheirSite(t *testing.T) {
	e := newEnv(t)
	userTok := e.member("u@example.com", "uu", 0)
	for _, tc := range []struct {
		name, base, tok string
		want            int
	}{
		{"operator on private", e.private.URL, opToken, 200},
		{"user on public", e.public.URL, userTok, 200},
		{"operator on public", e.public.URL, opToken, 401},
		{"user on private", e.private.URL, userTok, 401},
		{"no token private", e.private.URL, "", 401},
		{"no token public", e.public.URL, "", 401},
		{"wrong token", e.private.URL, "nope", 401},
	} {
		if r := call(t, tc.base, tc.tok, "GET", "/api/v1/artifacts", nil, nil); r.status != tc.want {
			t.Errorf("%s: %d, want %d", tc.name, r.status, tc.want)
		}
	}
	// A session cookie with no bearer token: 401 on both sites, for reads and writes.
	for _, base := range []string{e.private.URL, e.public.URL} {
		hdr := map[string]string{"Cookie": "__Host-folio_session=abc; folio_session=abc", "Origin": base}
		if r := call(t, base, "", "GET", "/api/v1/artifacts", nil, hdr); r.status != 401 {
			t.Errorf("cookie GET on %s: %d", base, r.status)
		}
		if r := call(t, base, "", "POST", "/api/v1/artifacts", map[string]any{"title": "x", "html": page("x")}, hdr); r.status != 401 {
			t.Errorf("cookie POST on %s: %d", base, r.status)
		}
	}
}

// S55: users keep their limits through the API.
func TestS55_UserLimits(t *testing.T) {
	e := newEnv(t)
	a := e.member("a@example.com", "aa", 0)
	b := e.member("b@example.com", "bb", 0)
	pub := e.public.URL

	r := call(t, pub, b, "POST", "/api/v1/artifacts", map[string]any{"title": "B's", "html": page("b")}, nil)
	if r.status != 201 {
		t.Fatalf("publish: %d %s", r.status, r.raw)
	}
	slug := r.body["slug"].(string)
	p := "/api/v1/artifacts/" + slug
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", p, nil},
		{"PATCH", p, map[string]any{"title": "mine now"}},
		{"DELETE", p, nil},
		{"GET", p + "/shares", nil},
		{"POST", p + "/shares", map[string]any{"email": "x@example.com"}},
		{"DELETE", p + "/shares/x@example.com", nil},
	} {
		if r := call(t, pub, a, tc.method, tc.path, tc.body, nil); r.status != 404 {
			t.Errorf("A %s %s: %d %s, want 404", tc.method, tc.path, r.status, r.raw)
		}
	}
	if l := call(t, pub, a, "GET", "/api/v1/artifacts", nil, nil); len(l.body["artifacts"].([]any)) != 0 {
		t.Errorf("A lists B's artifacts: %s", l.raw)
	}
	if r := call(t, pub, b, "GET", p, nil, nil); r.status != 200 {
		t.Errorf("B lost access: %d", r.status)
	}

	r = call(t, pub, a, "POST", "/api/v1/artifacts", map[string]any{"title": "pub", "html": page("p"), "public": true}, nil)
	if r.status != 403 || !strings.Contains(r.raw, "only you can make an artifact public") {
		t.Errorf("public publish: %d %s", r.status, r.raw)
	}
	mine := call(t, pub, a, "POST", "/api/v1/artifacts", map[string]any{"title": "mine", "html": page("m")}, nil).body["slug"].(string)
	r = call(t, pub, a, "PATCH", "/api/v1/artifacts/"+mine, map[string]any{"public": true}, nil)
	if r.status != 403 || !strings.Contains(r.raw, "only you can make an artifact public") {
		t.Errorf("public update: %d %s", r.status, r.raw)
	}

	small := e.member("s@example.com", "ss", 1000)
	r = call(t, pub, small, "POST", "/api/v1/artifacts", map[string]any{"title": "big", "html": page(strings.Repeat("x", 2000))}, nil)
	if r.status != 413 || !strings.Contains(r.raw, "storage quota exceeded") {
		t.Errorf("quota: %d %s", r.status, r.raw)
	}
}

func TestS55_WriteLimitSharedWithMCP(t *testing.T) {
	e := newEnv(t)
	tok := e.member("l@example.com", "ll", 0)
	other := e.member("o@example.com", "oo", 0)
	pub := e.public.URL
	c := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil)
	sess, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint: pub + "/mcp", DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: roundTrip(func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) })},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	// 30 writes through MCP and 30 through the API share one bucket.
	for i := 0; i < 30; i++ {
		res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: "publish_artifact", Arguments: map[string]any{"title": "m", "html": page("m")}})
		if err != nil || res.IsError {
			t.Fatalf("mcp write %d: %v %v", i, err, res)
		}
	}
	for i := 0; i < 30; i++ {
		if r := call(t, pub, tok, "POST", "/api/v1/artifacts", map[string]any{"title": "a", "html": page("a")}, nil); r.status != 201 {
			t.Fatalf("api write %d: %d %s", i, r.status, r.raw)
		}
	}
	if r := call(t, pub, tok, "POST", "/api/v1/artifacts", map[string]any{"title": "a", "html": page("a")}, nil); r.status != 429 {
		t.Errorf("61st API write: %d, want 429", r.status)
	}
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{Name: "publish_artifact", Arguments: map[string]any{"title": "m", "html": page("m")}})
	if err == nil && !res.IsError {
		t.Error("61st write over MCP succeeded")
	}
	// Reads are not limited; other tokens have their own bucket; the window slides.
	if r := call(t, pub, tok, "GET", "/api/v1/artifacts", nil, nil); r.status != 200 {
		t.Errorf("read after limit: %d", r.status)
	}
	if r := call(t, pub, other, "POST", "/api/v1/artifacts", map[string]any{"title": "o", "html": page("o")}, nil); r.status != 201 {
		t.Errorf("other token: %d", r.status)
	}
	e.advance(61 * time.Second)
	if r := call(t, pub, tok, "POST", "/api/v1/artifacts", map[string]any{"title": "a", "html": page("a")}, nil); r.status != 201 {
		t.Errorf("after the window: %d", r.status)
	}
}

func TestBodyLimitAndBadInput(t *testing.T) {
	e := newEnv(t)
	r := call(t, e.private.URL, opToken, "POST", "/api/v1/artifacts", map[string]any{"title": "x", "html": page("x"), "bogus": 1}, nil)
	if r.status != 400 {
		t.Errorf("unknown field: %d", r.status)
	}
	r = call(t, e.private.URL, opToken, "POST", "/api/v1/artifacts", map[string]any{"title": "x", "html": page("x"), "description": strings.Repeat("d", 301)}, nil)
	if r.status != 400 || !strings.Contains(r.raw, "300") {
		t.Errorf("long description: %d %s", r.status, r.raw)
	}
	if r := call(t, e.private.URL, opToken, "GET", "/api/v1/nothing", nil, nil); r.status != 404 {
		t.Errorf("unknown endpoint: %d", r.status)
	}
}
