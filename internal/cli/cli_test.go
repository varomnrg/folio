package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varomnrg/folio/internal/api"
	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/cli"
	"github.com/varomnrg/folio/internal/mcpserver"
	"github.com/varomnrg/folio/internal/members"
	"github.com/varomnrg/folio/internal/store"
	"github.com/varomnrg/folio/internal/web"
)

const opToken = "test-operator-token-0123456789abcdef"

func server(t *testing.T) *httptest.Server {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var h http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	svc := &artifacts.Service{Store: st, MaxBytes: 5 << 20, Now: time.Now, PrivateBase: srv.URL, WriteLimits: artifacts.NewWriteLimiter()}
	acc := &members.Accounts{Store: st, Svc: svc, PrivateBase: srv.URL}
	app, err := web.NewApp(context.Background(), svc, acc, mcpserver.Handler(svc, acc, opToken, 16<<20), nil, "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	app.API = api.Private(svc, acc, opToken, 16<<20)
	h = app.PrivateHandler(srv.URL)
	return srv
}

type run struct {
	out, err string
	code     int
}

func folio(env map[string]string, stdin string, args ...string) run {
	var out, errb bytes.Buffer
	code := cli.Run(args, "v-test", strings.NewReader(stdin), &out, &errb, func(k string) string { return env[k] })
	return run{out.String(), errb.String(), code}
}

// S56: login stores the credentials; later commands need no environment.
func TestS56_LoginThenWorkWithoutEnv(t *testing.T) {
	srv := server(t)
	home := t.TempDir()
	env := map[string]string{"HOME": home}

	if r := folio(env, "", "list"); r.code == 0 || !strings.Contains(r.err, "folio login") {
		t.Fatalf("list before login: %+v", r)
	}
	if r := folio(env, "wrong-token\n", "login", "--url", srv.URL); r.code == 0 {
		t.Fatalf("login with a wrong token succeeded: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(home, ".config", "folio", "config")); err == nil {
		t.Fatal("config written for a rejected token")
	}
	r := folio(env, opToken+"\n", "login", srv.URL) // the URL as an argument, as the guides show
	if r.code != 0 {
		t.Fatalf("login: %+v", r)
	}
	if strings.Contains(r.out+r.err, opToken) {
		t.Fatal("login printed the token")
	}
	fi, err := os.Stat(filepath.Join(home, ".config", "folio", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("config mode %v, want 0600", fi.Mode().Perm())
	}

	r = folio(env, "<!doctype html><title>From stdin</title><p>hi</p>", "publish", "-", "--description", "stdin page")
	if r.code != 0 || !strings.HasPrefix(strings.TrimSpace(r.out), srv.URL+"/a/from-stdin") {
		t.Fatalf("publish -: %+v", r)
	}
	r = folio(env, "", "list", "--json")
	var list struct {
		Artifacts []struct{ Slug, Title, Description string }
	}
	if r.code != 0 || json.Unmarshal([]byte(r.out), &list) != nil || len(list.Artifacts) != 1 {
		t.Fatalf("list --json: %+v", r)
	}
	if list.Artifacts[0].Description != "stdin page" || list.Artifacts[0].Title != "From stdin" {
		t.Fatalf("listed: %+v", list.Artifacts[0])
	}
}

// S53 through the CLI: every command against the operator site.
func TestS53_CLICommands(t *testing.T) {
	srv := server(t)
	env := map[string]string{"FOLIO_URL": srv.URL + "/", "FOLIO_TOKEN": opToken}
	dir := t.TempDir()
	file := filepath.Join(dir, "page.html")
	os.WriteFile(file, []byte("<!doctype html><title>Page</title><p>one</p>"), 0o644)

	r := folio(env, "", "publish", file, "--slug", "page", "--public", "--expires", "7d")
	if r.code != 0 {
		t.Fatalf("publish: %+v", r)
	}
	r = folio(env, "", "publish", file, "--json", "--slug", "page")
	var info map[string]any
	if json.Unmarshal([]byte(r.out), &info) != nil || info["slug"] != "page-2" || info["public"] == true {
		t.Fatalf("publish --json: %+v", r)
	}
	os.WriteFile(file, []byte("<!doctype html><title>Page</title><p>two</p>"), 0o644)
	if r = folio(env, "", "update", "page", file, "--title", "Renamed"); r.code != 0 {
		t.Fatalf("update: %+v", r)
	}
	r = folio(env, "", "get", "page", "--html")
	if !strings.Contains(r.out, "<p>two</p>") {
		t.Fatalf("get --html: %+v", r)
	}
	if r = folio(env, "", "list", "renamed"); !strings.Contains(r.out, "page\tpublic\tv2\tRenamed") {
		t.Fatalf("list: %+v", r)
	}
	if r = folio(env, "", "update", "page", "--public=false"); r.code != 0 || !strings.Contains(folio(env, "", "list").out, "page\tprivate") {
		t.Fatalf("update --public=false: %+v", r)
	}
	if r = folio(env, "", "update", "page", "--public"); r.code != 0 || !strings.Contains(folio(env, "", "list").out, "page\tpublic") {
		t.Fatalf("update --public: %+v", r)
	}
	if r = folio(env, "", "delete", "page-2"); r.code == 0 {
		t.Fatalf("delete without confirmation succeeded: %+v", r)
	}
	if r = folio(env, "y\n", "delete", "page-2"); r.code != 0 {
		t.Fatalf("delete with y: %+v", r)
	}
	if r = folio(env, "", "get", "page-2"); r.code == 0 || !strings.Contains(r.err, "no artifact with slug page-2") {
		t.Fatalf("get deleted: %+v", r)
	}
	if r = folio(env, "", "delete", "page", "--yes"); r.code != 0 {
		t.Fatalf("delete --yes: %+v", r)
	}
	// Sharing needs email on, which this server does not have: a clear error, not a crash.
	if r = folio(env, "", "share", "x", "a@example.com"); r.code == 0 {
		t.Fatalf("share without email support: %+v", r)
	}
	if r = folio(env, "", "version"); strings.TrimSpace(r.out) != "v-test" {
		t.Fatalf("version: %+v", r)
	}
	if r = folio(map[string]string{"FOLIO_URL": srv.URL, "FOLIO_TOKEN": "bad"}, "", "list"); r.code == 0 || !strings.Contains(r.err, "401") {
		t.Fatalf("bad token: %+v", r)
	}
}
