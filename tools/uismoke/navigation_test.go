package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
)

// Run against a throwaway folio only, never production.
func TestExternalNavigation(t *testing.T) {
	base := os.Getenv("FOLIO_NAV_TEST_URL")
	if base == "" {
		t.Skip("set FOLIO_NAV_TEST_URL to throwaway folio")
	}
	privateURL = &base
	tokenBytes, err := os.ReadFile(os.Getenv("FOLIO_NAV_TEST_TOKEN_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(tokenBytes))
	ready := make(chan bool, 4)
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ready" {
			ready <- r.URL.Query().Get("ok") == "true"
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<title>External destination</title><body>Destination<script>localStorage.setItem('navigation','works');fetch('/ready?ok='+String(window.opener===null && localStorage.getItem('navigation')==='works'))</script>`))
	}))
	defer dest.Close()
	for _, format := range []string{"html", "markdown"} {
		t.Run(format, func(t *testing.T) {
			slug := "nav-test-" + format
			content := `<a id="external" href="` + dest.URL + `" target="_self">External</a><a id="anchor" href="#section">Anchor</a><h2 id="section">Section</h2><a id="download" download href="` + dest.URL + `">Download</a><a id="mail" href="mailto:test@example.test">Email</a>`
			if format == "markdown" {
				content = "[External](" + dest.URL + ")\n\n[Anchor](#section)\n\n## Section"
			}
			mcp(token, "publish_artifact", map[string]any{"slug": slug, "title": "Navigation fixture", format: content})
			defer mcp(token, "delete_artifact", map[string]any{"slug": slug})
			opts := []chromedp.ExecAllocatorOption{chromedp.NoFirstRun, chromedp.NoDefaultBrowserCheck, chromedp.Flag("headless", "new"), chromedp.Flag("disable-dev-shm-usage", true), chromedp.Flag("disable-site-isolation-trials", true)}
			if c := os.Getenv("CHROME"); c != "" {
				opts = append(opts, chromedp.ExecPath(c))
			}
			alloc, stop := chromedp.NewExecAllocator(context.Background(), opts...)
			defer stop()
			ctx, cancel := chromedp.NewContext(alloc)
			defer cancel()
			ctx, cancel = context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if err := chromedp.Do(ctx, chromedp.Navigate(base+"/a/"+slug+"/"), chromedp.WaitVisible("iframe"), chromedp.Sleep(300*time.Millisecond)); err != nil {
				t.Fatal(err)
			}
			// CDP isolated world lets the test inspect the opaque-origin sandbox without granting same-origin.
			frameEval := func(expr string) string {
				tree, err := chromedp.Call(ctx, page.GetFrameTree, cdp.Empty{})
				if err != nil {
					t.Fatal(err)
				}
				if len(tree.FrameTree.ChildFrames) != 1 {
					t.Fatalf("missing artifact frame: root=%s children=%d", tree.FrameTree.Frame.URL, len(tree.FrameTree.ChildFrames))
				}
				world, err := chromedp.Call(ctx, page.CreateIsolatedWorld, page.CreateIsolatedWorldParams{FrameID: tree.FrameTree.ChildFrames[0].Frame.ID})
				if err != nil {
					t.Fatal(err)
				}
				res, err := chromedp.Call(ctx, runtime.Evaluate, runtime.EvaluateParams{Expression: expr, ContextID: world.ExecutionContextID, ReturnByValue: new(true), UserGesture: new(true)})
				if err != nil {
					t.Fatal(err)
				}
				if res.ExceptionDetails != nil {
					t.Fatal("frame script failed")
				}
				var s string
				json.Unmarshal(res.Result.Value, &s)
				return s
			}
			for _, dynamic := range []bool{false, true} {
				expr := `document.querySelector('a').click();'clicked'`
				if dynamic {
					expr = `(()=>{let a=document.createElement('a');a.href='` + dest.URL + `/dynamic';a.textContent='dynamic';document.body.append(a);a.click();return 'clicked'})()`
				}
				frameEval(expr)
				targets, err := chromedp.CallBrowser(ctx, target.GetTargets, target.GetTargetsParams{})
				if err != nil {
					t.Fatal(err)
				}
				var id target.ID
				for _, info := range targets.TargetInfos {
					if strings.HasPrefix(info.URL, dest.URL) {
						id = info.TargetID
					}
				}
				if id == "" {
					t.Fatal("click did not open an external tab (iframe navigation is broken)")
				}
				select {
				case ok := <-ready:
					if !ok {
						t.Fatal("external tab has opener or sandboxed storage")
					}
				case <-ctx.Done():
					t.Fatal("external tab did not report independent operation")
				}
				if _, err := chromedp.CallBrowser(ctx, target.CloseTarget, target.CloseTargetParams{TargetID: id}); err != nil {
					t.Fatal(err)
				}
				if got := frameEval(`location.pathname`); got != "/a/"+slug+"/raw" {
					t.Fatalf("artifact frame navigated: %s", got)
				}
			}
			if got := frameEval(`document.querySelector('a[href="#section"]').click();location.hash`); got != "#section" {
				t.Fatalf("anchor broken: %s", got)
			}
			if format == "html" {
				if got := frameEval(`(()=>{let blocked=false;function stop(e){blocked=blocked||e.defaultPrevented;e.preventDefault()}document.addEventListener('click',stop);for(const id of ['download','mail']){document.querySelector('#'+id).dispatchEvent(new MouseEvent('click',{bubbles:true,cancelable:true}))}document.querySelector('#external').dispatchEvent(new MouseEvent('click',{bubbles:true,cancelable:true,ctrlKey:true}));document.removeEventListener('click',stop);return String(!blocked)})()`); got != "true" {
					t.Fatal("native link actions intercepted")
				}
				if got := frameEval(`String(document.querySelector('#download').hasAttribute('download') && document.querySelector('#mail').getAttribute('href').startsWith('mailto:'))`); got != "true" {
					t.Fatal("special links changed")
				}
			}
		})
	}
}
