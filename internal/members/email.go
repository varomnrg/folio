package members

import (
	"html"
	"strings"
)

// letter is one message in folio's email design: a centred card with a heading, a short paragraph,
// an optional artifact box, one centred button and a line after it; then a quiet footer with
// optional unsubscribe links and the storage note. Light palette only, inline styles, because mail
// clients ignore stylesheets and dark-mode tokens.
type letter struct {
	Heading string
	Lead    string
	BoxT    string // artifact title (optional)
	BoxM    string // artifact meta line
	Link    string
	Button  string
	After   string // small line under the button
	Extra   string // optional second link line, e.g. "Open from anywhere: <url>"
	Unsubs  []unsub
	Foot    string
}

type unsub struct{ Label, URL string }

const (
	sans   = `Geist,-apple-system,system-ui,'Segoe UI',Roboto,sans-serif`
	cInk   = "#111111"
	cMuted = "#6f6f6a"
	cLine  = "#e5e5df"
	cBg    = "#eeeee8"
)

func (e letter) HTML() string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<div style="background:` + cBg + `;padding:32px 12px;font-family:` + sans + `;font-size:14px;line-height:1.55;color:` + cInk + `">`)
	b.WriteString(`<div style="max-width:480px;margin:0 auto;background:#ffffff;border:1px solid ` + cLine + `;border-radius:12px;padding:32px 24px;text-align:center">`)
	b.WriteString(`<div style="font-weight:700;font-size:17px;letter-spacing:-0.03em;margin:0 0 24px">folio</div>`)
	b.WriteString(`<h1 style="font-size:17px;font-weight:600;margin:0 0 8px">` + esc(e.Heading) + `</h1>`)
	if e.Lead != "" {
		b.WriteString(`<p style="color:` + cMuted + `;margin:0 0 24px">` + esc(e.Lead) + `</p>`)
	}
	if e.BoxT != "" {
		b.WriteString(`<div style="text-align:left;border:1px solid ` + cLine + `;border-radius:8px;padding:12px 16px;margin:0 0 24px">`)
		b.WriteString(`<div style="font-weight:600">` + esc(e.BoxT) + `</div>`)
		if e.BoxM != "" {
			b.WriteString(`<div style="color:` + cMuted + `;font-size:12px">` + esc(e.BoxM) + `</div>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`<a href="` + esc(e.Link) + `" style="display:inline-block;padding:9px 18px;border-radius:8px;background:#2f6fec;color:#ffffff;text-decoration:none;font-weight:500">` + esc(e.Button) + `</a>`)
	if e.Extra != "" {
		b.WriteString(`<p style="color:` + cMuted + `;font-size:12px;margin:16px 0 0;word-break:break-all">` + esc(e.Extra) + `</p>`)
	}
	if e.After != "" {
		b.WriteString(`<p style="color:` + cMuted + `;font-size:12px;margin:24px 0 0">` + esc(e.After) + `</p>`)
	}
	b.WriteString(`</div>`)
	b.WriteString(`<div style="max-width:480px;margin:16px auto 0;text-align:center;font-size:11px;line-height:1.7;color:` + cMuted + `">`)
	for i, u := range e.Unsubs {
		if i > 0 {
			b.WriteString(" · ")
		}
		b.WriteString(`<a href="` + esc(u.URL) + `" style="color:` + cMuted + `">` + esc(u.Label) + `</a>`)
	}
	if len(e.Unsubs) > 0 && e.Foot != "" {
		b.WriteString("<br>")
	}
	b.WriteString(esc(e.Foot))
	b.WriteString(`</div></div>`)
	return b.String()
}

// Text is the plain-text part, in the same order as the HTML.
func (e letter) Text() string {
	var b strings.Builder
	b.WriteString(e.Heading + "\n\n")
	if e.Lead != "" {
		b.WriteString(e.Lead + "\n\n")
	}
	if e.BoxT != "" {
		b.WriteString(e.BoxT)
		if e.BoxM != "" {
			b.WriteString(" (" + e.BoxM + ")")
		}
		b.WriteString("\n\n")
	}
	b.WriteString(e.Button + ": " + e.Link + "\n\n")
	if e.Extra != "" {
		b.WriteString(e.Extra + "\n\n")
	}
	if e.After != "" {
		b.WriteString(e.After + "\n\n")
	}
	b.WriteString("--\n")
	for _, u := range e.Unsubs {
		b.WriteString(u.Label + ": " + u.URL + "\n")
	}
	if e.Foot != "" {
		b.WriteString(e.Foot + "\n")
	}
	return b.String()
}
