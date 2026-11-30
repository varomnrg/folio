package web_test

import (
	"regexp"
	"strings"
	"testing"
)

var themeScript = regexp.MustCompile(`<script src="(/static/[0-9a-f]+/theme\.js)"></script>`)

func TestTheme_ScriptedPagesLoadThemeJSBeforeStyles(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "x"})
	for _, p := range []string{"/", "/manage/x"} {
		r := get(t, e.private.URL+p)
		m := themeScript.FindStringSubmatchIndex(r.body)
		if m == nil {
			t.Fatalf("%s does not load theme.js", p)
		}
		if css := strings.Index(r.body, `rel="stylesheet"`); css < m[0] {
			t.Fatalf("%s loads theme.js after the stylesheets", p)
		}
		js := get(t, e.private.URL+r.body[m[2]:m[3]])
		if js.status != 200 || !strings.Contains(js.body, "folio.theme") || !strings.Contains(js.header.Get("Content-Type"), "javascript") {
			t.Fatalf("theme.js served badly: %d %q", js.status, js.header.Get("Content-Type"))
		}
	}
}

func TestTheme_PublicPagesStayScriptFree(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "open", "public": true})
	for _, p := range []string{"/a/open/", "/a/missing/", "/"} {
		r := get(t, e.public.URL+p)
		if strings.Contains(r.body, "theme.js") || scriptTag.MatchString(r.body) {
			t.Fatalf("public %s references a script", p)
		}
	}
}

func TestTheme_StylesFollowChoice(t *testing.T) {
	e := newEnv(t)
	e.publish(map[string]any{"slug": "x"})
	r := get(t, e.private.URL+"/")
	css := regexp.MustCompile(`href="(/static/[0-9a-f]+/ui\.css)"`).FindStringSubmatch(r.body)
	if css == nil {
		t.Fatal("no ui.css link")
	}
	body := get(t, e.private.URL+css[1]).body
	for _, want := range []string{`[data-theme="light"] { color-scheme: light; }`, `[data-theme="dark"] { color-scheme: dark; }`} {
		if !strings.Contains(body, want) {
			t.Fatalf("ui.css lacks %q", want)
		}
	}
}
