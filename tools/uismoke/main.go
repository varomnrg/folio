// Command uismoke drives a running folio instance in headless Chromium and checks the UI:
// no CSP violations or console errors, ui-sdk elements upgrade, the interactive controls work,
// and pages do not overflow on a phone-sized screen. It prints one line per check.
//
//	uismoke -private http://127.0.0.1:18090 -public http://127.0.0.1:18091 -token-file tok -out shots/
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

var (
	privateURL = flag.String("private", "", "private base URL")
	publicURL  = flag.String("public", "", "public base URL")
	tokenFile  = flag.String("token-file", "", "operator token file")
	outDir     = flag.String("out", "", "screenshot directory (optional)")
	chrome     = flag.String("chrome", "", "Chromium executable")
	logFile    = flag.String("log", "", "folio log (FOLIO_DEV=1) to read emailed links from; enables member checks")
)

// lastLink returns the newest link of kind (invite, auth) written to folio's dev mail log.
func lastLink(kind string) string {
	b, err := os.ReadFile(*logFile)
	if err != nil {
		return ""
	}
	re := regexp.MustCompile(`https?://[^\s"\\]+/` + kind + `/[A-Za-z0-9_-]+`)
	all := re.FindAllString(string(b), -1)
	if len(all) == 0 {
		return ""
	}
	return all[len(all)-1]
}

var failed bool

func check(name string, ok bool, detail string) {
	if ok {
		fmt.Printf("pass  %s\n", name)
		return
	}
	failed = true
	fmt.Printf("FAIL  %s: %s\n", name, detail)
}

func mcp(token, tool string, args map[string]any) map[string]any {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": tool, "arguments": args}})
	req, _ := http.NewRequest("POST", *privateURL+"/mcp", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		panic(err)
	}
	defer res.Body.Close()
	var out struct {
		Result struct {
			StructuredContent map[string]any `json:"structuredContent"`
			IsError           bool           `json:"isError"`
		} `json:"result"`
	}
	json.NewDecoder(res.Body).Decode(&out)
	if out.Result.IsError || out.Result.StructuredContent == nil {
		panic("mcp " + tool + " failed")
	}
	return out.Result.StructuredContent
}

// problems collects CSP violations, console errors and exceptions per page.
type problems struct {
	mu    sync.Mutex
	items []string
}

func (p *problems) add(s string) { p.mu.Lock(); p.items = append(p.items, s); p.mu.Unlock() }
func (p *problems) take() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.items
	p.items = nil
	return out
}

type act = chromedp.Action[chromedp.Void]

func call[P any](cmd cdp.Command[P, cdp.Empty], p P) act {
	return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := cdp.Call(ctx, t, cmd, p)
		return err
	})
}

func grant(name, origin string) act {
	return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		_, err := chromedp.CallBrowser(ctx, browser.SetPermission, browser.SetPermissionParams{
			Permission: &browser.PermissionDescriptor{Name: name}, Setting: browser.PermissionSettingGranted, Origin: origin})
		return err
	})
}

func metrics(w, h int64, mobile bool) act {
	return call(emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{Width: w, Height: h, DeviceScaleFactor: 1, Mobile: mobile})
}

func media(scheme string) act {
	return call(emulation.SetEmulatedMedia, emulation.SetEmulatedMediaParams{Features: []*emulation.MediaFeature{{Name: "prefers-color-scheme", Value: scheme}}})
}

func eval[T any](dst *T, expr string) act {
	return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
		v, err := chromedp.Evaluate[T](expr)(ctx, t)
		*dst = v
		return err
	})
}

// expected drops the browser's "Failed to load resource" line for the page itself (the locked
// and not-found pages answer 401/404 on purpose) and for the favicon request.
func expected(items []string, pageURL string) []string {
	var out []string
	for _, it := range items {
		if strings.Contains(it, "Failed to load resource") && (strings.HasSuffix(it, "["+pageURL+"]") || strings.HasSuffix(it, "/favicon.ico]")) {
			continue
		}
		out = append(out, it)
	}
	return out
}

// savedDataPage ticks a checkbox through folio.data and shows #ready once loaded, #saved after a write.
const savedDataPage = `<!doctype html><html><head><title>Saved data</title></head><body>
<label><input type="checkbox" id="box"> packed</label>
<script>
const box = document.getElementById("box");
function mark(id) { const s = document.createElement("span"); s.id = id; s.textContent = id; document.body.append(s); }
folio.data.get("packed").then(v => { box.checked = v === true; document.body.dataset.can = String(folio.data.canWrite); mark("ready"); });
box.addEventListener("change", () => folio.data.set("packed", box.checked).then(() => mark("saved")));
</script></body></html>`

func main() {
	flag.Parse()
	tok, err := os.ReadFile(*tokenFile)
	if err != nil {
		panic("token file")
	}
	token := strings.TrimSpace(string(tok))

	html := `<!doctype html><title>Smoke</title><h1>smoke test artifact</h1>`
	mcp(token, "publish_artifact", map[string]any{"title": "Smoke test — public", "slug": "smoke-public", "html": html, "public": true})
	mcp(token, "publish_artifact", map[string]any{"title": "Smoke test — private", "slug": "smoke-private", "html": html})
	mcp(token, "update_artifact", map[string]any{"slug": "smoke-private", "html": html + "<p>v2</p>"})
	mcp(token, "publish_artifact", map[string]any{"title": "Smoke test — locked", "slug": "smoke-locked", "html": html, "public": true, "password": "smoke-password"})
	mcp(token, "publish_artifact", map[string]any{"title": "Saved data", "slug": "smoke-data", "html": savedDataPage})
	mcp(token, "publish_artifact", map[string]any{"slug": "smoke-md", "markdown": "# Smoke Markdown\n\nA paragraph with `code`.\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n- [x] done\n\n```go\nfunc main() {}\n```\n"})
	mcp(token, "publish_artifact", map[string]any{"title": "A rather long artifact title that should wrap nicely on a narrow phone screen", "slug": "smoke-long", "html": html, "expires_in_days": 3})

	// Chromium 158 aborts with chromedp's stale default flags (NetworkServiceInProcess etc.),
	// so use a minimal set.
	opts := []chromedp.ExecAllocatorOption{
		chromedp.NoFirstRun, chromedp.NoDefaultBrowserCheck,
		chromedp.Flag("headless", "new"), chromedp.Flag("hide-scrollbars", true), chromedp.Flag("mute-audio", true),
		chromedp.Flag("disable-gpu", true), chromedp.Flag("disable-dev-shm-usage", true),
		chromedp.Flag("force-color-profile", "srgb"), chromedp.Flag("password-store", "basic"),
	}
	if *chrome != "" {
		opts = append(opts, chromedp.ExecPath(*chrome))
	}
	actx, cancel := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancel()
	ctx, cancel := chromedp.NewContext(actx)
	defer cancel()
	ctx, cancel = context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	var p problems
	chromedp.Listen(ctx, func(ev any) {
		switch e := ev.(type) {
		case *log.EventEntryAdded:
			if e.Entry.Level == log.EntryLevelError || strings.Contains(strings.ToLower(e.Entry.Text), "content security policy") {
				p.add("log: " + e.Entry.Text + " [" + e.Entry.URL + "]")
			}
		case *runtime.EventConsoleAPICalled:
			if e.Type == runtime.ConsoleAPICalledTypeError {
				p.add("console.error")
			}
		case *runtime.EventExceptionThrown:
			p.add("exception: " + e.ExceptionDetails.Text)
		}
	})
	must := func(name string, actions ...act) bool {
		if err := chromedp.Do(ctx, actions...); err != nil {
			check(name, false, err.Error())
			return false
		}
		return true
	}
	must("browser start", call(log.Enable, cdp.Empty{}), call(runtime.Enable, cdp.Empty{}),
		grant("clipboard-read", *privateURL), grant("clipboard-write", *privateURL))

	shot := func(name string) act {
		return chromedp.Func(func(ctx context.Context, t *chromedp.Target) error {
			if *outDir == "" {
				return nil
			}
			buf, err := chromedp.FullScreenshot(80)(ctx, t)
			if err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(*outDir, name+".jpg"), buf, 0o644)
		})
	}
	settle := act(chromedp.Sleep(400 * time.Millisecond))

	// Members: invite a user from the Users page and accept in the same browser; the session
	// cookie lives on the public origin, so private and public pages both stay reachable.
	memberPages := []struct{ name, url string }{}
	if *logFile != "" {
		var invited string
		must("invite", chromedp.Navigate(*privateURL+"/users"), settle,
			chromedp.SetValue(chromedp.CSS(`input[name="email"]`), "smoke@example.test"),
			chromedp.SetValue(chromedp.CSS(`input[name="handle"]`), "smoke"),
			chromedp.Click(chromedp.CSS(`button[value="invite"]`)), chromedp.Sleep(800*time.Millisecond),
			eval(&invited, `location.pathname + location.search`))
		link := lastLink("invite")
		check("invite sends a link", strings.HasPrefix(invited, "/users?n=invited") && link != "", invited)
		var at string
		must("accept", chromedp.Navigate(link), settle, chromedp.Click(chromedp.CSS(`form button.primary`)),
			chromedp.Sleep(800*time.Millisecond), eval(&at, `location.pathname`))
		check("accepting the invite signs in to /me", at == "/me", at)
		var opened bool
		must("member publish", eval(&opened, `(document.querySelector("details.publish").open = true)`),
			chromedp.SetValue(chromedp.CSS(`input[name="title"]`), "Smoke member page"),
			chromedp.SetValue(chromedp.CSS(`textarea[name="html"]`), html),
			chromedp.Click(chromedp.CSS(`details.publish button.primary`)), chromedp.Sleep(800*time.Millisecond),
			eval(&at, `location.pathname`))
		check("member publishes from the web", at == "/me/a/smoke-member-page", at)
		memberPages = []struct{ name, url string }{
			{"me", *publicURL + "/me"},
			{"me-detail", *publicURL + "/me/a/smoke-member-page"},
			{"me-tokens", *publicURL + "/me/tokens"},
			{"me-shared", *publicURL + "/me/shared"},
			{"me-settings", *publicURL + "/me/settings"},
			{"users", *privateURL + "/users"},
			{"connect", *privateURL + "/connect"},
			{"login", *publicURL + "/login"},
			{"me-analytics", *publicURL + "/me/analytics"},
		}
	}

	pages := []struct{ name, url string }{
		{"viewer-public", *publicURL + "/a/smoke-public/"}, // first: registers views for the detail page's chart
		{"dashboard", *privateURL + "/"},
		{"detail", *privateURL + "/manage/smoke-private"},
		{"detail-public", *privateURL + "/manage/smoke-public"},
		{"viewer-private", *privateURL + "/a/smoke-private/"},
		{"viewer-markdown", *privateURL + "/a/smoke-md/"},
		{"locked-public", *publicURL + "/a/smoke-locked/"},
		{"notfound-public", *publicURL + "/a/nothing/"},
		{"landing", *publicURL + "/"},
		{"analytics", *privateURL + "/analytics"},
	}
	pages = append(pages, memberPages...)
	for _, scheme := range []string{"light", "dark"} {
		for _, size := range []struct {
			name string
			w, h int64
		}{{"desktop", 1280, 900}, {"phone", 390, 844}} {
			must("viewport", metrics(size.w, size.h, size.name == "phone"), media(scheme))
			for _, pg := range pages {
				label := fmt.Sprintf("%s %s %s", pg.name, scheme, size.name)
				var overflow bool
				if !must(label+" load", chromedp.Navigate(pg.url), settle,
					eval(&overflow, `document.documentElement.scrollWidth > window.innerWidth + 1`),
					shot(strings.ReplaceAll(label, " ", "-"))) {
					continue
				}
				issues := expected(p.take(), pg.url)
				check(label+": no CSP violations or errors", len(issues) == 0, strings.Join(issues, "; "))
				if pg.name == "landing" {
					var signIn bool
					must(label+" sign in", eval(&signIn, `!!document.querySelector('header a[href="/login"], header a[href="/me"]') && document.scripts.length === 0 && (document.querySelector('h1') || {}).textContent === 'A page for whateveryour agent makes.' && document.images.length === 4 && [...document.images].every(i => i.complete && i.naturalWidth > 0)`))
					check(label+": headline, Sign in link, no script, images loaded", signIn, "landing page content missing")
				}
				if size.name == "phone" {
					check(label+": no horizontal overflow", !overflow, "page wider than the screen")
				}
			}
		}
	}

	// Interactions on desktop, light.
	must("reset viewport", metrics(1280, 900, false), media("light"))

	var defined bool
	must("dashboard", chromedp.Navigate(*privateURL+"/"), settle,
		eval(&defined, `["ui-menu","ui-alert-dialog","ui-switch","ui-tabs","ui-toast-region"].every(t => customElements.get(t))`))
	check("ui-sdk elements are defined", defined, "custom elements missing")

	// Theme: the header switch is shown, stores the choice, and drives color-scheme before paint.
	var themeRes string
	must("theme", chromedp.Navigate(*privateURL+"/"), settle,
		eval(&themeRes, `(() => {
  const out = [];
  const scheme = () => getComputedStyle(document.documentElement).colorScheme;
  const ts = document.querySelector(".sidebar [data-theme-switch]");
  out.push(document.documentElement.dataset.theme === undefined && !!ts && !ts.hidden && ts.offsetParent !== null);
  document.querySelector('[data-theme-choice="dark"]').click();
  out.push(document.documentElement.dataset.theme === "dark" && scheme() === "dark" && localStorage.getItem("folio.theme") === "dark");
  document.querySelector('[data-theme-choice="light"]').click();
  out.push(document.documentElement.dataset.theme === "light" && scheme() === "light");
  return out.join(",");
})()`))
	check("theme: choices set data-theme and color-scheme", themeRes == "true,true,true", themeRes)
	var persisted string
	must("theme reload", chromedp.Navigate(*privateURL+"/"),
		eval(&persisted, `document.documentElement.dataset.theme + "|" + getComputedStyle(document.documentElement).colorScheme`))
	check("theme: choice survives reload", persisted == "light|light", persisted)
	var publicTheme string
	must("theme public", chromedp.Navigate(*publicURL+"/a/smoke-public/"), settle,
		eval(&publicTheme, `String(document.documentElement.dataset.theme) + "|" + document.scripts.length`))
	check("theme: public page ignores it and has no script", publicTheme == "undefined|0", publicTheme)
	must("theme reset", chromedp.Navigate(*privateURL+"/"), eval(&themeRes, `(localStorage.removeItem("folio.theme"), "")`))

	// Row menu opens by keyboard and offers copy.
	var menuOpen bool
	must("menu", chromedp.Focus(chromedp.CSS(`.rows .row:first-child ui-menu-trigger button`)), chromedp.KeyEvent(kb.Enter), settle,
		eval(&menuOpen, `!!document.querySelector('[data-slot="menu-content"]:not([hidden])')`))
	check("row menu opens from the keyboard", menuOpen, "menu content not shown")
	must("menu close", chromedp.KeyEvent(kb.Escape))

	// Detail page: copy shows a toast.
	var toastText string
	must("copy", chromedp.Navigate(*privateURL+"/manage/smoke-private"), settle,
		chromedp.Click(chromedp.CSS(`button[data-copy]`)), chromedp.Sleep(600*time.Millisecond),
		eval(&toastText, `(document.querySelector('ui-toast-region') || {}).textContent || ""`))
	check("copy shows the toast", strings.Contains(toastText, "Link copied"), fmt.Sprintf("toast %q", toastText))

	// Tabs switch by keyboard (Settings → the next tab: Sharing when members are on, else Versions).
	var versionsShown bool
	next := "versions"
	if *logFile != "" {
		next = "sharing"
	}
	must("tabs", chromedp.Focus(chromedp.CSS(`ui-tabs-tab[value="settings"] button`)), chromedp.KeyEvent(kb.ArrowRight), settle,
		eval(&versionsShown, `(() => { const p = document.querySelector('ui-tabs-panel[value="`+next+`"]'); return !!p && !p.hidden && p.offsetParent !== null })()`))
	check("tabs switch with arrow keys", versionsShown, next+" panel not shown")

	// Delete opens the confirm dialog; cancel keeps the artifact.
	var dialogOpen bool
	must("dialog", chromedp.Click(chromedp.CSS(`ui-alert-dialog-trigger button`)), settle,
		eval(&dialogOpen, `(() => { const c = document.querySelector('ui-alert-dialog-content'); return !!c && !c.hidden })()`),
		shot("dialog-light-desktop"), chromedp.KeyEvent(kb.Escape), settle)
	check("delete opens the confirm dialog", dialogOpen, "dialog not shown")

	// The public/private switch submits its form.
	var label string
	must("switch", chromedp.Click(chromedp.CSS(`ui-tabs-tab[value="settings"] button`)), settle,
		chromedp.Click(chromedp.CSS(`ui-switch`)), chromedp.Sleep(1500*time.Millisecond),
		eval(&label, `location.pathname + " | " + (document.querySelector('.switch-label') || {}).textContent`))
	check("switch makes the artifact public", strings.Contains(label, "/manage/smoke-private") && strings.Contains(label, "Public: anyone"), fmt.Sprintf("%q", label))

	// Confirming delete removes it.
	var path string
	must("delete", chromedp.Click(chromedp.CSS(`ui-alert-dialog-trigger button`)), settle,
		chromedp.Click(chromedp.CSS(`ui-alert-dialog-close[value="confirm"] button`)), chromedp.Sleep(1200*time.Millisecond),
		eval(&path, `location.pathname`))
	check("confirming delete returns to the dashboard", path == "/", fmt.Sprintf("at %q", path))
	// UI-S10: a page keeps a tick through folio.data across a reload (the raw page, where it runs).
	var ticked, state string
	must("saved data", chromedp.Navigate(*privateURL+"/a/smoke-data/raw"), chromedp.WaitVisible("#ready"),
		chromedp.Click(chromedp.CSS(`#box`)), chromedp.WaitVisible("#saved"),
		chromedp.Navigate(*privateURL+"/a/smoke-data/raw"), chromedp.WaitVisible("#ready"),
		eval(&ticked, `String(document.querySelector("#box").checked)`), eval(&state, `document.body.dataset.can`))
	check("saved data: a tick survives a reload", ticked == "true" && state == "true", ticked+" "+state)
	// UI-S11: starring pins the row first and survives a reload.
	var firstStarred string
	must("star", chromedp.Navigate(*privateURL+"/"), settle,
		chromedp.Click(chromedp.CSS(`.rows .row:last-child button.star`)), chromedp.Sleep(800*time.Millisecond),
		chromedp.Navigate(*privateURL+"/"), settle,
		eval(&firstStarred, `(() => { const r = document.querySelector(".rows .row"); return r && r.classList.contains("starred") && !!r.querySelector("button.star.on") ? "yes" : "no" })()`),
		shot("starred-light-desktop"))
	check("stars: a starred row is pinned first after reload", firstStarred == "yes", firstStarred)
	var mdOK bool
	must("markdown", chromedp.Navigate(*privateURL+"/a/smoke-md/raw"), settle,
		eval(&mdOK, `!!document.querySelector("table") && !!document.querySelector("pre.chroma") && [...document.scripts].some(s => s.textContent.includes("window.open(u.href"))`))
	check("markdown renders as a document with external navigation", mdOK, "table, code or navigation check failed")

	issues := p.take()
	check("interactions: no CSP violations or errors", len(issues) == 0, strings.Join(issues, "; "))
	for _, s := range []string{"smoke-data", "smoke-md"} {
		mcp(token, "delete_artifact", map[string]any{"slug": s})
	}

	for _, s := range []string{"smoke-public", "smoke-locked", "smoke-long"} {
		mcp(token, "delete_artifact", map[string]any{"slug": s})
	}
	if failed {
		os.Exit(1)
	}
}
