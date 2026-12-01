package web_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/varomnrg/folio/internal/stats"
)

const (
	phoneUA   = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) Mobile/15E148"
	desktopUA = "Mozilla/5.0 (X11; Linux x86_64) Firefox/130.0"
)

func (e *env) visit(base, path, ua, referer string) resp {
	h := map[string]string{"User-Agent": ua}
	if referer != "" {
		h["Referer"] = referer
	}
	return do(e.t, nil, "GET", base+path, nil, h)
}

func (e *env) apiStats(base, tok, slug string) (int, map[string]any) {
	r := do(e.t, nil, "GET", base+"/api/v1/artifacts/"+slug+"/stats", nil, map[string]string{"Authorization": "Bearer " + tok})
	var out map[string]any
	_ = json.Unmarshal([]byte(r.body), &out)
	return r.status, out
}

func num(m map[string]any, k string) int { f, _ := m[k].(float64); return int(f) }

func TestS65_WhatIsCounted(t *testing.T) {
	e := newEnv(t)
	slug := e.publish(map[string]any{"public": true})["slug"].(string)

	e.visit(e.public.URL, "/a/"+slug+"/", phoneUA, "https://www.example.com/page")
	e.visit(e.public.URL, "/a/"+slug+"/", phoneUA, "https://www.example.com/page")
	e.visit(e.public.URL, "/a/"+slug+"/", desktopUA, e.public.URL+"/somewhere")
	// Counted too: the owner (operator on the private site, same visitor as above: no new visitor).
	e.visit(e.private.URL, "/a/"+slug+"/", desktopUA, "")
	// Not counted: bots, /raw.
	e.visit(e.public.URL, "/a/"+slug+"/", "Mozilla/5.0 (compatible; Googlebot/2.1)", "")
	e.visit(e.public.URL, "/a/"+slug+"/", "Slackbot-LinkExpanding 1.0", "")
	e.visit(e.public.URL, "/a/"+slug+"/raw", desktopUA, "")

	code, out := e.apiStats(e.private.URL, token, slug)
	if code != 200 {
		t.Fatalf("stats: %d", code)
	}
	if num(out, "views_30d") != 4 || num(out, "visitors_30d") != 2 || num(out, "phone_30d") != 2 || num(out, "desktop_30d") != 2 {
		t.Fatalf("totals: %v", out)
	}
	refs, _ := out["referrers"].([]any)
	if len(refs) != 1 || refs[0].(map[string]any)["domain"] != "example.com" || num(refs[0].(map[string]any), "views") != 2 {
		t.Fatalf("referrers: %v", out["referrers"])
	}
	if days, _ := out["days"].([]any); len(days) != 30 {
		t.Fatalf("days: %d", len(days))
	}
}

// D66: the owner's own views count (Timothy, 2026-12-01: "B").
func TestS65_OwnerViewsCounted(t *testing.T) {
	e := newEnv(t)
	b := e.member("m@example.test", "mia")
	tok := b.token("agent", "30")
	res, msg := callAs(t, e.memberMCP(tok), "publish_artifact", map[string]any{"title": "T", "html": "<!doctype html><p>x</p>"})
	if msg != "" {
		t.Fatal(msg)
	}
	slug := res["slug"].(string)
	if r := b.post("/me/a/"+slug, url.Values{"action": {"publish"}}); r.status != 303 {
		t.Fatalf("publish: %d", r.status)
	}
	if r := do(t, b.c, "GET", e.public.URL+"/a/"+slug+"/", nil, map[string]string{"User-Agent": desktopUA}); r.status != 200 {
		t.Fatalf("owner view: %d", r.status)
	}
	e.visit(e.public.URL, "/a/"+slug+"/", desktopUA, "")
	_, out := e.apiStats(e.public.URL, tok, slug)
	if num(out, "views_30d") != 2 {
		t.Fatalf("owner view not counted: %v", out)
	}
}

func TestS66_NothingPersonalStored(t *testing.T) {
	e := newEnv(t)
	slug := e.publish(map[string]any{"public": true})["slug"].(string)
	ua := "Mozilla/5.0 UniqueAgentMarker/9.9"
	e.visit(e.public.URL, "/a/"+slug+"/", ua, "https://ref.example.org/x?secret=1")
	if err := stats.For(e.store).Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	db := e.store.DB()
	tables, err := db.Query("SELECT name FROM sqlite_master WHERE type = 'table' AND name IN ('views_daily', 'referrers_daily')")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tables.Next() {
		var n string
		tables.Scan(&n)
		names = append(names, n)
	}
	tables.Close()
	if len(names) != 2 {
		t.Fatalf("tables: %v", names)
	}
	// Dump every table in the database and look for the visitor's address and User-Agent.
	all, _ := db.Query("SELECT name FROM sqlite_master WHERE type = 'table'")
	var tbls []string
	for all.Next() {
		var n string
		all.Scan(&n)
		tbls = append(tbls, n)
	}
	all.Close()
	for _, tb := range tbls {
		rows, err := db.Query("SELECT * FROM " + tb)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			rows.Scan(ptrs...)
			line := fmt.Sprint(vals...) + fmt.Sprintf("%s", vals)
			for _, bad := range []string{"127.0.0.1", "UniqueAgentMarker", "secret=1", "::1"} {
				if strings.Contains(line, bad) {
					t.Fatalf("table %s contains %q", tb, bad)
				}
			}
		}
		rows.Close()
	}
}

func TestS67_WhoSeesCounts(t *testing.T) {
	e := newEnv(t)
	a := e.member("a@example.test", "ann")
	b := e.member("b@example.test", "bob")
	ta, tb := a.token("agent", "30"), b.token("agent", "30")
	res, msg := callAs(t, e.memberMCP(ta), "publish_artifact", map[string]any{"title": "Secret", "html": "<!doctype html><p>PRIVATE-CONTENT-MARK</p>"})
	if msg != "" {
		t.Fatal(msg)
	}
	slug := res["slug"].(string)
	// Make it public for a moment so a view exists, then private again.
	a.post("/me/a/"+slug, url.Values{"action": {"publish"}})
	e.visit(e.public.URL, "/a/"+slug+"/", desktopUA, "")
	a.post("/me/a/"+slug, url.Values{"action": {"unpublish"}})

	// The owner sees counts, API and page.
	if code, out := e.apiStats(e.public.URL, ta, slug); code != 200 || num(out, "views_30d") != 1 {
		t.Fatalf("owner api: %d %v", code, out)
	}
	if r := a.get("/me/a/" + slug); r.status != 200 || !strings.Contains(r.body, "Views") || strings.Contains(r.body, "style=") {
		t.Fatalf("owner page: %d", r.status)
	}
	// Another member gets 404 everywhere.
	if code, _ := e.apiStats(e.public.URL, tb, slug); code != 404 {
		t.Fatalf("other member api: %d", code)
	}
	if _, m := callAs(t, e.memberMCP(tb), "get_artifact_stats", map[string]any{"slug": slug}); m == "" {
		t.Fatal("other member mcp got stats")
	}
	if r := b.get("/me/a/" + slug); r.status != 404 {
		t.Fatalf("other member page: %d", r.status)
	}
	// The operator sees counts: detail page, MCP, API.
	if r := get(t, e.private.URL+"/manage/"+slug); r.status != 200 || !strings.Contains(r.body, "Views") {
		t.Fatalf("operator page: %d", r.status)
	}
	if code, out := e.apiStats(e.private.URL, token, slug); code != 200 || num(out, "views_30d") != 1 {
		t.Fatalf("operator api: %d %v", code, out)
	}
	if out := e.call("get_artifact_stats", map[string]any{"slug": slug}); num(out, "views_30d") != 1 {
		t.Fatalf("operator mcp: %v", out)
	}
	// ... but never the content (D29).
	if r := get(t, e.private.URL+"/a/"+slug+"/"); strings.Contains(r.body, "PRIVATE-CONTENT-MARK") || r.status == 200 {
		t.Fatalf("operator opened private content: %d", r.status)
	}
	if r := get(t, e.private.URL+"/manage/"+slug); strings.Contains(r.body, "PRIVATE-CONTENT-MARK") {
		t.Fatal("operator detail leaked content")
	}
	if _, m := callAsOperator(e, "get_artifact", map[string]any{"slug": slug}); m == "" {
		t.Fatal("operator get_artifact returned content")
	}
	// Members are told.
	if r := a.get("/me/settings"); !strings.Contains(r.body, "the folio operator can see the counts, never the content") {
		t.Fatal("settings line missing")
	}
}

func callAsOperator(e *env, name string, args map[string]any) (map[string]any, string) {
	return callAs(e.t, e.client(), name, args)
}

func TestS68_RetentionAndFlush(t *testing.T) {
	e := newEnv(t)
	slug := e.publish(map[string]any{"public": true})["slug"].(string)
	for i := 0; i < 25; i++ {
		e.visit(e.public.URL, "/a/"+slug+"/", desktopUA, fmt.Sprintf("https://site%02d.example/", i))
	}
	_, out := e.apiStats(e.private.URL, token, slug)
	refs, _ := out["referrers"].([]any)
	if num(out, "views_30d") != 25 || len(refs) == 0 {
		t.Fatalf("totals: %v", out)
	}
	var other int
	if err := e.store.DB().QueryRow("SELECT COUNT(*), COALESCE(SUM(views),0) FROM referrers_daily WHERE domain = 'other'").Scan(new(int), &other); err != nil || other != 5 {
		t.Fatalf("other: %d %v", other, err)
	}
	var n int
	e.store.DB().QueryRow("SELECT COUNT(*) FROM referrers_daily").Scan(&n)
	if n != stats.MaxDomains+1 {
		t.Fatalf("referrer rows: %d", n)
	}
	e.call("delete_artifact", map[string]any{"slug": slug})
	var v, r int
	e.store.DB().QueryRow("SELECT COUNT(*) FROM views_daily").Scan(&v)
	e.store.DB().QueryRow("SELECT COUNT(*) FROM referrers_daily").Scan(&r)
	if v != 0 || r != 0 {
		t.Fatalf("counts survived delete: %d %d", v, r)
	}
}
