package web

import (
	"bytes"
	"html"
	"net/http"
	"regexp"
	"strings"

	"github.com/varomnrg/folio/internal/store"
)

var metaTag = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
var metaName = regexp.MustCompile(`(?is)\bname\s*=\s*["']?description["']?`)
var metaContent = regexp.MustCompile(`(?is)\bcontent\s*=\s*(?:"([^"]*)"|'([^']*)')`)

// metaDescription returns the document's <meta name="description"> text, or "".
func metaDescription(doc []byte) string {
	if len(doc) > 64<<10 {
		doc = doc[:64<<10]
	}
	for _, tag := range metaTag.FindAll(doc, -1) {
		if !metaName.Match(tag) {
			continue
		}
		if m := metaContent.FindSubmatch(tag); m != nil {
			s := string(m[1]) + string(m[2])
			s = strings.Join(strings.Fields(html.UnescapeString(s)), " ")
			if r := []rune(s); len(r) > 300 {
				s = string(r[:300])
			}
			return s
		}
	}
	return ""
}

// previewable reports whether art may carry link-preview tags: public, no password, not locked
// private. Nothing else ever does, so pasting a private or shared link reveals nothing.
func previewable(art store.Artifact) bool {
	return art.Public && !art.HasPassword() && !art.OperatorLocked
}

// previewTags returns the og:/twitter: tags for a public artifact page, or "".
func (a *App) previewTags(art store.Artifact, version int, doc []byte) string {
	if version > 0 || !previewable(art) || a.Svc.PublicBase == "" {
		return ""
	}
	desc := art.Description
	if desc == "" {
		desc = metaDescription(doc)
	}
	var b bytes.Buffer
	err := templates.ExecuteTemplate(&b, "og", map[string]any{
		"Title": art.Title, "Description": desc,
		"URL":   a.Svc.PublicBase + "/a/" + art.Slug + "/",
		"Image": a.Svc.PublicBase + assetURL("og.png"),
	})
	if err != nil {
		return ""
	}
	return b.String()
}

// renderWithHead renders a page like render, adding extra markup just before </head>.
func (a *App) renderWithHead(w http.ResponseWriter, status int, name string, data any, extra string) {
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, name+".html", data); err != nil {
		a.Log.Error("render", "template", name, "err", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	out := b.Bytes()
	if extra != "" {
		out = bytes.Replace(out, []byte("</head>"), []byte(extra+"</head>"), 1)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(out)
}
