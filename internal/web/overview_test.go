package web_test

import (
	"net/url"
	"strings"
	"testing"

	"github.com/varomnrg/folio/internal/store"
)

func (e *env) seedViews(slug string, daysAgo, views int, ref string) {
	e.t.Helper()
	refs := map[string]int{}
	if ref != "" {
		refs[ref] = views
	}
	day := store.Day(e.store.Now().AddDate(0, 0, -daysAgo))
	if err := e.store.AddStats(e.t.Context(), slug, store.DayStats{Day: day, Views: views, Visitors: views, Desktop: views}, refs); err != nil {
		e.t.Fatal(err)
	}
}

func totalViews(body string) string {
	i := strings.Index(body, `<div class="micro">Views</div><div class="big">`)
	if i < 0 {
		return ""
	}
	rest := body[i+len(`<div class="micro">Views</div><div class="big">`):]
	return rest[:strings.Index(rest, "<")]
}

// S76: the overview totals, ranges and owner filter; members see only their own; no content.
func TestS76_AnalyticsOverview(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "op1", "title": "Operator page", "html": "<p>SECRET-OP-CONTENT</p>"})
	a := e.member("a@example.test", "andi")
	b := e.member("b@example.test", "budi")
	a.post("/me/publish", url.Values{"title": {"Andi page"}, "html": {"<p>SECRET-A</p>"}, "slug": {"a1"}})
	b.post("/me/publish", url.Values{"title": {"Budi page"}, "html": {"<p>SECRET-B</p>"}, "slug": {"b1"}})
	e.seedViews("op1", 0, 5, "news.example")
	e.seedViews("op1", 20, 3, "")
	e.seedViews("a1", 1, 4, "chat.example")
	e.seedViews("a1", 60, 10, "")
	e.seedViews("b1", 2, 2, "")

	r := get(t, e.private.URL+"/analytics")
	if r.status != 200 {
		t.Fatalf("operator overview: %d", r.status)
	}
	if got := totalViews(r.body); got != "14" { // 30 days: 5+3+4+2
		t.Fatalf("30-day total %q", got)
	}
	for _, want := range []string{`href="/manage/op1"`, `href="/manage/a1"`, "news.example", "chat.example", "by andi"} {
		if !strings.Contains(r.body, want) {
			t.Fatalf("overview lacks %q", want)
		}
	}
	if got := totalViews(get(t, e.private.URL+"/analytics?days=7").body); got != "11" { // 5+4+2
		t.Fatalf("7-day total %q", got)
	}
	if got := totalViews(get(t, e.private.URL+"/analytics?days=90").body); got != "24" {
		t.Fatalf("90-day total %q", got)
	}
	if got := totalViews(get(t, e.private.URL+"/analytics?days=12345").body); got != "14" {
		t.Fatalf("odd range total %q", got)
	}
	andi := get(t, e.private.URL+"/analytics?owner=andi").body
	if got := totalViews(andi); got != "4" || strings.Contains(andi, "/manage/op1") || strings.Contains(andi, "news.example") {
		t.Fatalf("owner filter: %q", got)
	}
	if got := totalViews(get(t, e.private.URL+"/analytics?owner=me").body); got != "8" {
		t.Fatalf("own filter: %q", got)
	}
	// Members: own artifacts only, whatever the query says.
	mine := a.get("/me/analytics?owner=budi&days=90")
	if mine.status != 200 {
		t.Fatalf("member overview: %d", mine.status)
	}
	if got := totalViews(mine.body); got != "14" || strings.Contains(mine.body, "b1") || strings.Contains(mine.body, "op1") || !strings.Contains(mine.body, `href="/me/a/a1"`) {
		t.Fatalf("member overview leaks or is wrong: %q", got)
	}
	// Never content.
	for _, body := range []string{r.body, andi, mine.body} {
		if strings.Contains(body, "SECRET") {
			t.Fatal("overview shows content")
		}
	}
	// Signed-out: no overview.
	if r := get(t, e.public.URL+"/me/analytics"); strings.Contains(r.body, "Views per day") {
		t.Fatalf("signed-out visitor sees an overview: %d", r.status)
	}
}
