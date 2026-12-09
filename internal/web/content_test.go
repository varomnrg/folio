package web_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

const mdSample = "# Trip plan\n\nDays in Kyoto.\n\n| Day | Where |\n|---|---|\n| 1 | Kyoto |\n\n- [x] book\n- [ ] pack\n\n```go\nfunc main() {}\n```\n\n<script>alert(1)</script>\n"

// S60: Markdown publishes and renders as a document.
func TestS60_MarkdownRenders(t *testing.T) {
	e := newEnv(t)
	out := e.call("publish_artifact", map[string]any{"markdown": mdSample})
	if out["slug"] != "trip-plan" || out["title"] != "Trip plan" || out["format"] != "markdown" {
		t.Fatalf("publish markdown: %v", out)
	}
	r := get(t, e.private.URL+"/a/trip-plan/raw")
	for _, want := range []string{"<td>Kyoto</td>", `type="checkbox"`, `class="chroma"`, "&lt;script&gt;alert(1)", "<title>Trip plan</title>"} {
		if !strings.Contains(r.body, want) {
			t.Fatalf("rendered document lacks %q", want)
		}
	}
	if strings.Count(r.body, "<script>") != 1 || strings.Contains(r.body, "<script>alert(1)") || !strings.Contains(r.body, "window.open(u.href") {
		t.Fatal("Markdown must contain only folio's navigation script, not source scripts")
	}
	g := e.call("get_artifact", map[string]any{"slug": "trip-plan"})
	if g["markdown"] != mdSample || !strings.Contains(g["html"].(string), "<table>") {
		t.Fatal("get_artifact does not return both source and rendering")
	}
	// Both html and markdown is an error; markdown updates become new versions.
	res, _ := callAs(t, e.client(), "publish_artifact", map[string]any{"title": "x", "html": "<p>x</p>", "markdown": "x"})
	if res != nil {
		t.Fatal("html and markdown together accepted")
	}
	e.call("update_artifact", map[string]any{"slug": "trip-plan", "markdown": "# Trip plan\n\nversion two\n"})
	if r := get(t, e.private.URL+"/a/trip-plan/raw"); !strings.Contains(r.body, "version two") {
		t.Fatal("markdown update not rendered")
	}
	if r := get(t, e.private.URL+"/a/trip-plan/v/1/raw"); !strings.Contains(r.body, "Kyoto") {
		t.Fatal("version 1 lost")
	}
	// Web form: a .md upload is Markdown.
	b := e.member("a@example.test", "andi")
	if r := b.postMultipart("/me/publish", map[string]string{"slug": "notes"}, "notes.md", "# Notes\n\n- one\n"); r.status != 303 {
		t.Fatalf("web publish md: %d", r.status)
	}
	if r := b.get("/a/notes/raw"); !strings.Contains(r.body, "<li>one</li>") || !strings.Contains(r.body, "<title>Notes</title>") {
		t.Fatal("web .md upload not rendered as Markdown")
	}
}

// S61: download gives one file, only to those who may view it.
func TestS61_Download(t *testing.T) {
	e := newEnv(t)
	e.call("publish_artifact", map[string]any{"markdown": mdSample, "public": true})
	e.publish(map[string]any{"slug": "page", "html": "<!doctype html><p>page</p>", "password": "pw-123456"})
	r := get(t, e.public.URL+"/a/trip-plan/download")
	if r.status != 200 || r.header.Get("Content-Disposition") != `attachment; filename="trip-plan.html"` || !strings.Contains(r.body, "<table>") {
		t.Fatalf("download: %d %q", r.status, r.header.Get("Content-Disposition"))
	}
	if strings.Contains(r.body, "<script") || strings.Contains(r.body, "Bearer") {
		t.Fatal("download carries the saved-data script")
	}
	if !strings.Contains(r.header.Get("Content-Security-Policy"), "sandbox") {
		t.Fatal("download is served without the sandbox CSP")
	}
	e.publish(map[string]any{"slug": "scripted", "html": "<!doctype html><script>1</script>"})
	if r := get(t, e.private.URL+"/a/scripted/download"); strings.Count(r.body, "<script") != 1 || strings.Contains(r.body, `"k":`) {
		t.Fatal("HTML download is not the stored document")
	}
	if r := get(t, e.public.URL+"/a/trip-plan/download.md"); r.body != mdSample || !strings.Contains(r.header.Get("Content-Disposition"), "trip-plan.md") {
		t.Fatal("download.md is not the exact source")
	}
	if r := get(t, e.private.URL+"/a/page/download"); r.status != 401 || strings.Contains(r.body, "<p>page</p>") {
		t.Fatalf("password download without unlock: %d", r.status)
	}
	if r := get(t, e.private.URL+"/a/page/download.md"); r.status == 200 {
		t.Fatal("download.md of an HTML artifact")
	}
	if r := get(t, e.public.URL+"/a/page/download"); r.status != 404 {
		t.Fatalf("private download on public site: %d", r.status)
	}
	// D29: the operator cannot download a member's private artifact.
	b := e.member("a@example.test", "andi")
	b.post("/me/publish", url.Values{"title": {"Mine"}, "html": {"<p>mine</p>"}, "slug": {"mine"}})
	if r := get(t, e.private.URL+"/a/mine/download"); r.status != 404 {
		t.Fatalf("operator download of member content: %d", r.status)
	}
	if r := b.get("/a/mine/download"); r.status != 200 || !strings.Contains(r.body, "<p>mine</p>") {
		t.Fatalf("owner download: %d", r.status)
	}
}

// postMultipart posts a form with one file upload, as the web publish form does.
func (b *browser) postMultipart(path string, fields map[string]string, filename, content string) resp {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile("file", filename)
	fw.Write([]byte(content))
	mw.Close()
	req, _ := http.NewRequest("POST", b.e.public.URL+path, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", b.e.public.URL)
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return resp{status: res.StatusCode, body: string(body), header: res.Header}
}

var keyRE = regexp.MustCompile(`"k":"([^"]+)"`)
var endpointRE = regexp.MustCompile(`"u":"([^"]+)"`)

// dataKeyOf fetches /raw with c and returns the minted key, endpoint and write flag.
func dataKeyOf(t *testing.T, c *http.Client, rawURL string) (key, endpoint string, write bool) {
	t.Helper()
	r := do(t, c, "GET", rawURL, nil, nil)
	k, u := keyRE.FindStringSubmatch(r.body), endpointRE.FindStringSubmatch(r.body)
	if r.status != 200 || k == nil || u == nil {
		t.Fatalf("no data key in %s: %d", rawURL, r.status)
	}
	return k[1], u[1], strings.Contains(r.body, `"w":true`)
}

func dataReq(t *testing.T, method, endpoint, key, dkey, body string) resp {
	t.Helper()
	u := endpoint
	if dkey != "" {
		u += "?key=" + url.QueryEscape(dkey)
	}
	req, _ := http.NewRequest(method, u, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{status: res.StatusCode, body: string(b), header: res.Header}
}

// S62: who can write saved data.
func TestS62_SavedDataWriters(t *testing.T) {
	e := newEnv(t)
	a := e.member("a@example.test", "andi")
	a.post("/me/publish", url.Values{"title": {"List"}, "html": {"<!doctype html><html><head></head><body>x</body></html>"}, "slug": {"list"}})
	a.post("/me/publish", url.Values{"title": {"Other"}, "html": {"<p>o</p>"}, "slug": {"other"}})
	if r := a.share("list", "b@example.test"); r.status != 303 {
		t.Fatalf("share: %d %s", r.status, r.body)
	}
	a.post("/me/a/list", url.Values{"action": {"publish"}})
	bb := e.signIn("b@example.test")

	ak, ep, aw := dataKeyOf(t, a.c, e.public.URL+"/a/list/raw")
	bk, _, bw := dataKeyOf(t, bb.c, e.public.URL+"/a/list/raw")
	ck, _, cw := dataKeyOf(t, nil, e.public.URL+"/a/list/raw")
	if !aw || !bw || cw {
		t.Fatalf("write flags owner=%v recipient=%v anon=%v", aw, bw, cw)
	}
	if ep != e.public.URL+"/a/list/data" {
		t.Fatalf("endpoint %q", ep)
	}
	if r := dataReq(t, "PUT", ep, ak, "ticks", `[1,2]`); r.status != 200 || r.header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("owner write: %d %s", r.status, r.body)
	}
	if r := dataReq(t, "PUT", ep, bk, "note", `"hi"`); r.status != 200 {
		t.Fatalf("recipient write: %d %s", r.status, r.body)
	}
	if r := dataReq(t, "GET", ep, ck, "ticks", ""); r.status != 200 || !strings.Contains(r.body, `"value":[1,2]`) {
		t.Fatalf("anonymous read: %d %s", r.status, r.body)
	}
	if r := dataReq(t, "PUT", ep, ck, "x", `1`); r.status != 403 {
		t.Fatalf("anonymous write: %d", r.status)
	}
	if r := dataReq(t, "PUT", e.public.URL+"/a/other/data", ak, "x", `1`); r.status != 403 {
		t.Fatalf("key on another artifact: %d", r.status)
	}
	if r := dataReq(t, "GET", ep, ak[:len(ak)-2]+"xx", "ticks", ""); r.status != 401 {
		t.Fatalf("altered key: %d", r.status)
	}
	if r := dataReq(t, "GET", ep, "", "ticks", ""); r.status != 401 {
		t.Fatalf("no key: %d", r.status)
	}
	// Cookies alone never authorize.
	if r := do(t, a.c, "PUT", ep+"?key=x", url.Values{}, nil); r.status != 401 {
		t.Fatalf("cookie-only write: %d", r.status)
	}
	// A read key stops working once the artifact is no longer public.
	a.post("/me/a/list", url.Values{"action": {"unpublish"}})
	if r := dataReq(t, "GET", ep, ck, "ticks", ""); r.status != 403 {
		t.Fatalf("read key after unpublish: %d", r.status)
	}
	a.post("/me/a/list", url.Values{"action": {"publish"}})
	// A signed-in stranger (not owner, no share) on the public page only reads.
	stranger := e.member("c@example.test", "cora")
	if _, _, w := dataKeyOf(t, stranger.c, e.public.URL+"/a/list/raw"); w {
		t.Fatal("signed-in stranger got a write key")
	}
	// Unsharing ends B's writes at once, with the same key.
	a.post("/me/a/list", url.Values{"action": {"unshare"}, "email": {"b@example.test"}})
	if r := dataReq(t, "PUT", ep, bk, "note", `"again"`); r.status != 403 {
		t.Fatalf("write after unshare: %d", r.status)
	}
	// Making it private and locked by the operator ends the owner's writes too; reads with a write
	// key follow the same rule.
	if r := e.friendAction("a@example.test", "disable", nil); r.status != 303 {
		t.Fatalf("disable: %d", r.status)
	}
	if r := dataReq(t, "PUT", ep, ak, "ticks", `[3]`); r.status != 403 {
		t.Fatalf("write after the owner was disabled: %d", r.status)
	}
	e.friendAction("a@example.test", "enable", nil)
	// Keys expire.
	e.clock.add(13 * time.Hour)
	if r := dataReq(t, "GET", ep, ak, "ticks", ""); r.status != 401 {
		t.Fatalf("expired key: %d", r.status)
	}
	// Private-site: the operator writes their own artifacts; members' private ones get no write key.
	e.publish(map[string]any{"slug": "op", "html": "<p>op</p>"})
	if _, _, w := dataKeyOf(t, nil, e.private.URL+"/a/op/raw"); !w {
		t.Fatal("operator has no write key on their own artifact")
	}
	// Markdown gets navigation, but no saved-data script or authority.
	e.call("publish_artifact", map[string]any{"markdown": "# M\n"})
	if r := get(t, e.private.URL+"/a/m/raw"); r.status != 200 || strings.Contains(r.body, "folio.data") || strings.Contains(r.body, `"k":`) {
		t.Fatalf("Markdown document carries the data script: %d", r.status)
	}
}

// S63: saved data limits and lifecycle.
func TestS63_SavedDataLimits(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "d", "html": "<p>d</p>"})
	k, ep, _ := dataKeyOf(t, nil, e.private.URL+"/a/d/raw")
	if r := dataReq(t, "PUT", ep, k, "big", `"`+strings.Repeat("x", 17<<10)+`"`); r.status != 413 {
		t.Fatalf("17 KiB value: %d", r.status)
	}
	if r := dataReq(t, "PUT", ep, k, "bad", `{nope`); r.status != 413 || !strings.Contains(r.body, "JSON") {
		t.Fatalf("invalid JSON: %d %s", r.status, r.body)
	}
	for i := 0; i < 5; i++ {
		if r := dataReq(t, "PUT", ep, k, "v"+itoa(int64(i)), `"`+strings.Repeat("y", 15<<10)+`"`); i < 4 && r.status != 200 {
			t.Fatalf("value %d: %d %s", i, r.status, r.body)
		} else if i == 4 && r.status != 413 {
			t.Fatalf("total over 64 KiB: %d", r.status)
		}
	}
	e.clock.add(2 * time.Minute)
	dataReq(t, "DELETE", ep, k, "v0", "")
	n := 0
	for i := 0; i < 70; i++ {
		if r := dataReq(t, "PUT", ep, k, "n", `1`); r.status == 429 {
			n = i
			break
		}
	}
	if n != 59 { // one DELETE already used a write this minute
		t.Fatalf("rate limit hit after %d writes", n)
	}
	e.clock.add(2 * time.Minute)
	for i := 0; i < 210; i++ {
		e.store.SetData(t.Context(), "d", "k"+itoa(int64(i)), []byte("1"), 0)
	}
	if keys, _, _ := e.store.DataUsage(t.Context(), "d"); keys > 200 {
		t.Fatalf("%d keys stored", keys)
	}
	if r := e.dash("d", url.Values{"action": {"clear-data"}}); r.status != 303 {
		t.Fatalf("clear: %d", r.status)
	}
	if keys, _, _ := e.store.DataUsage(t.Context(), "d"); keys != 0 {
		t.Fatal("clear left data")
	}
	e.store.SetData(t.Context(), "d", "x", []byte("1"), 0)
	e.dash("d", url.Values{"action": {"delete"}})
	var left int
	e.store.DB().QueryRow("SELECT count(*) FROM artifact_data").Scan(&left)
	if left != 0 {
		t.Fatal("deleting the artifact left its data")
	}
}

// S64: agents read saved data and are told about it.
func TestS64_AgentsReadSavedData(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "d", "html": "<p>d</p>"})
	k, ep, _ := dataKeyOf(t, nil, e.private.URL+"/a/d/raw")
	dataReq(t, "PUT", ep, k, "answer", `{"q1":"yes"}`)
	out := e.call("get_artifact_data", map[string]any{"slug": "d"})
	entries, _ := out["entries"].([]any)
	if len(entries) != 1 || entries[0].(map[string]any)["key"] != "answer" {
		t.Fatalf("get_artifact_data: %v", out)
	}
	// D29: the operator never reads a member's saved data, even of a public artifact.
	a := e.member("a@example.test", "andi")
	a.post("/me/publish", url.Values{"title": {"M"}, "html": {"<p>m</p>"}, "slug": {"m"}})
	a.post("/me/a/m", url.Values{"action": {"publish"}})
	if res, _ := callAs(t, e.client(), "get_artifact_data", map[string]any{"slug": "m"}); res != nil {
		t.Fatal("operator read a member's saved data")
	}
	if r := do(t, nil, "GET", e.private.URL+"/api/v1/artifacts/m/data", nil, map[string]string{"Authorization": "Bearer " + token}); r.status != 404 {
		t.Fatalf("operator API read of member data: %d", r.status)
	}
	if r := get(t, e.private.URL+"/manage/m"); strings.Contains(r.body, "Saved data") {
		t.Fatal("operator detail page shows a member's saved data section")
	}
	tok := a.token("agent", "0")
	if r := do(t, nil, "GET", e.public.URL+"/api/v1/artifacts/m/data", nil, map[string]string{"Authorization": "Bearer " + tok}); r.status != 200 {
		t.Fatalf("owner API read: %d", r.status)
	}
	// Told: instructions and the html parameter.
	init := e.client().InitializeResult()
	if !strings.Contains(init.Instructions, "window.folio.data") || !strings.Contains(init.Instructions, "get_artifact_data") {
		t.Fatal("server instructions do not explain saved data")
	}
	tools, _ := e.client().ListTools(t.Context(), nil)
	for _, tl := range tools.Tools {
		if tl.Name == "publish_artifact" {
			sb, _ := json.Marshal(tl.InputSchema)
			if s := string(sb); !strings.Contains(s, "window.folio.data") || !strings.Contains(s, "markdown") {
				t.Fatal("publish_artifact parameters do not mention saved data and markdown")
			}
		}
	}
	if r := a.get("/me/tokens"); !strings.Contains(r.body, "folio.data") {
		t.Fatal("connect guide does not mention saved data")
	}
}
