// Package web serves folio's two HTTP surfaces. The private router is the operator surface
// (dashboard, MCP, every artifact and version). The public router serves only artifacts marked
// public and has no operator routes at all.
package web

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/members"
	"github.com/varomnrg/folio/internal/password"
	"github.com/varomnrg/folio/internal/stats"
	"github.com/varomnrg/folio/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

var templates = template.Must(template.New("").Funcs(template.FuncMap{
	"date": func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format("2006-01-02 15:04")
	},
	// stamp shortens an RFC 3339 time (artifacts.Info) to the same form as date.
	"stamp": func(s string) string {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t.UTC().Format("2006-01-02 15:04")
		}
		return s
	},
	"size":  humanSize,
	"asset": assetURL,
	"dict": func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}
		return m
	},
	// initial is the avatar letter: the handle's first letter, else the email's.
	"initial": func(u store.User) string {
		for _, s := range []string{u.Handle, u.Email} {
			for _, r := range s {
				return strings.ToUpper(string(r))
			}
		}
		return "?"
	},
	"pct": func(used, quota int64) int64 {
		if quota <= 0 {
			return 0
		}
		return min(100, used*100/quota)
	},
}).ParseFS(templateFS, "templates/*.html"))

// App holds what both routers share.
type App struct {
	Svc            *artifacts.Service
	UnlockKey      []byte
	DataKey        []byte // signs saved-data keys
	Log            *slog.Logger
	MCP            http.Handler // nil disables /mcp
	MemberMCP      http.Handler // nil disables the public /mcp
	API            http.Handler // /api/v1 on the private site; nil disables it
	MemberAPI      http.Handler // /api/v1 on the public site; nil disables it
	Accounts       *members.Accounts
	PublicIPHeader string
	limiter        *limiter
	dataLimits     *artifacts.Limiter
	publicSecure   bool // the public site is https (set by PublicHandler)
}

// NewApp prepares the shared state. acc may be nil (no member features).
func NewApp(ctx context.Context, svc *artifacts.Service, acc *members.Accounts, mcpHandler, memberMCP http.Handler, publicIPHeader string, log *slog.Logger) (*App, error) {
	key, err := svc.Store.UnlockKey(ctx)
	if err != nil {
		return nil, err
	}
	dataKey, err := svc.Store.Secret(ctx, "data_key")
	if err != nil {
		return nil, err
	}
	return &App{Svc: svc, Accounts: acc, UnlockKey: key, DataKey: dataKey, Log: log, MCP: mcpHandler, MemberMCP: memberMCP, PublicIPHeader: publicIPHeader,
		limiter: newLimiter(10, time.Minute), dataLimits: &artifacts.Limiter{Max: 60, Window: time.Minute, Now: svc.Now}}, nil
}

func (a *App) membersOn() bool { return a.Accounts.Enabled() }

func (a *App) now() time.Time { return a.Svc.Now() }

// surface distinguishes the two routers for viewing rules.
type surface struct {
	public   bool
	ipHeader string
	secure   bool
}

func (a *App) common(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /robots.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("User-agent: *\nDisallow: /\n"))
	})
	mux.HandleFunc("GET /static/{version}/{path...}", serveStatic)
}

// PublicHandler serves only public, unexpired artifacts.
func (a *App) PublicHandler(baseURL string) http.Handler {
	s := surface{public: true, ipHeader: a.PublicIPHeader, secure: strings.HasPrefix(baseURL, "https://")}
	a.publicSecure = s.secure
	stats.For(a.Svc.Store).OwnSite(baseURL)
	mux := http.NewServeMux()
	a.common(mux)
	mux.HandleFunc("GET /a/{slug}/{$}", func(w http.ResponseWriter, r *http.Request) { a.view(w, r, s, 0, false) })
	mux.HandleFunc("GET /a/{slug}/raw", func(w http.ResponseWriter, r *http.Request) { a.view(w, r, s, 0, true) })
	mux.HandleFunc("POST /a/{slug}/unlock", func(w http.ResponseWriter, r *http.Request) { a.unlock(w, r, s) })
	mux.HandleFunc("GET /a/{slug}", redirectSlash)
	a.contentRoutes(mux, s)
	mux.HandleFunc("GET /{$}", a.landing(baseURL))
	mux.HandleFunc("GET "+AgentGuidePath, agentGuideHandler(baseURL, true))
	if a.membersOn() {
		// Versions on the public site: owners, and recipients the owner allowed (accessFor decides).
		mux.HandleFunc("GET /a/{slug}/v/{n}/{$}", func(w http.ResponseWriter, r *http.Request) { a.viewVersion(w, r, s, false) })
		mux.HandleFunc("GET /a/{slug}/v/{n}/raw", func(w http.ResponseWriter, r *http.Request) { a.viewVersion(w, r, s, true) })
		a.memberRoutes(mux, s, baseURL)
	}
	if a.MemberAPI != nil {
		mux.Handle("/api/v1/", a.MemberAPI)
	}
	return a.wrap(mux, "public")
}

// PrivateHandler serves the operator surface.
func (a *App) PrivateHandler(baseURL string) http.Handler {
	s := surface{public: false, secure: strings.HasPrefix(baseURL, "https://")}
	stats.For(a.Svc.Store).OwnSite(baseURL)
	mux := http.NewServeMux()
	a.common(mux)
	mux.HandleFunc("GET /a/{slug}/{$}", func(w http.ResponseWriter, r *http.Request) { a.view(w, r, s, 0, false) })
	mux.HandleFunc("GET /a/{slug}/raw", func(w http.ResponseWriter, r *http.Request) { a.view(w, r, s, 0, true) })
	mux.HandleFunc("GET /a/{slug}/v/{n}/{$}", func(w http.ResponseWriter, r *http.Request) { a.viewVersion(w, r, s, false) })
	mux.HandleFunc("GET /a/{slug}/v/{n}/raw", func(w http.ResponseWriter, r *http.Request) { a.viewVersion(w, r, s, true) })
	mux.HandleFunc("POST /a/{slug}/unlock", func(w http.ResponseWriter, r *http.Request) { a.unlock(w, r, s) })
	mux.HandleFunc("GET /a/{slug}", redirectSlash)
	a.contentRoutes(mux, s)
	d := &dashboard{app: a, origin: baseURL}
	mux.HandleFunc("GET /{$}", d.index)
	mux.HandleFunc("GET /manage/{slug}", d.detail)
	mux.HandleFunc("GET /connect", d.connect)
	mux.HandleFunc("GET /analytics", d.analytics)
	mux.HandleFunc("GET "+AgentGuidePath, agentGuideHandler(baseURL, false))
	mux.HandleFunc("POST /connect", d.sameOrigin(d.tokenAction))
	mux.HandleFunc("POST /api/artifacts/{slug}", d.sameOrigin(d.action))
	if a.membersOn() {
		mux.HandleFunc("GET /users", d.users)
		mux.HandleFunc("GET /friends", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/users", http.StatusMovedPermanently)
		})
		mux.HandleFunc("POST /api/users", d.sameOrigin(d.userAction))
		mux.HandleFunc("POST /api/shares/{slug}", d.sameOrigin(d.shareAction))
	}
	if a.MCP != nil {
		mux.Handle("/mcp", a.MCP)
	}
	if a.API != nil {
		mux.Handle("/api/v1/", a.API)
	}
	return a.wrap(mux, "private")
}

func redirectSlash(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/a/"+r.PathValue("slug")+"/", http.StatusMovedPermanently)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) { w.status = code; w.ResponseWriter.WriteHeader(code) }
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// wrap adds common headers and a request log line that never carries paths, slugs, queries,
// headers, cookies or bodies.
func (a *App) wrap(mux *http.ServeMux, name string) http.Handler {
	h := commonHeaders(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		h.ServeHTTP(sw, r)
		_, pattern := mux.Handler(r)
		a.Log.Info("request", "listener", name, "method", r.Method, "route", pattern, "status", sw.status, "ms", time.Since(start).Milliseconds())
	})
}

// access is what a request may do with an artifact.
type access struct {
	ok           bool
	versions     bool  // may open earlier versions
	ownerOrShare bool  // reached through ownership or a share (skip the password)
	sharedTo     int64 // recipient id when reached through a share
}

// accessFor decides whether the request may view art on surface s, and how.
func (a *App) accessFor(r *http.Request, s surface, art store.Artifact) access {
	if !s.public {
		if art.OwnerID == 0 {
			return access{ok: true, versions: true}
		}
		if !art.OwnerActive {
			return access{}
		}
		// A member's artifact: never its private content, unless shared with the operator email.
		if u, ok := a.Accounts.OperatorUser(r.Context()); ok && a.Accounts.CanView(r.Context(), u, art, false) {
			return access{ok: true, versions: art.ShareHistory, ownerOrShare: true, sharedTo: u.ID}
		}
		return access{ok: art.Public}
	}
	if !art.OwnerActive {
		return access{}
	}
	u := a.sessionUser(r)
	if u.ID != 0 && art.OwnerID == u.ID {
		return access{ok: true, versions: true, ownerOrShare: true}
	}
	if u.ID != 0 && a.Accounts.CanView(r.Context(), u, art, false) {
		return access{ok: true, versions: art.ShareHistory, ownerOrShare: true, sharedTo: u.ID}
	}
	return access{ok: art.Public}
}

// load fetches an artifact visible on surface s, writing the error page when it is not.
func (a *App) load(w http.ResponseWriter, r *http.Request, s surface) (store.Artifact, bool) {
	art, _, ok := a.loadAccess(w, r, s)
	return art, ok
}

func (a *App) loadAccess(w http.ResponseWriter, r *http.Request, s surface) (store.Artifact, access, bool) {
	art, ok := a.loadRaw(w, r, s)
	if !ok {
		return art, access{}, false
	}
	acc := a.accessFor(r, s, art)
	if !acc.ok {
		a.notFoundAt(w, r, s)
		return art, acc, false
	}
	return art, acc, true
}

func (a *App) loadRaw(w http.ResponseWriter, r *http.Request, s surface) (store.Artifact, bool) {
	art, err := a.Svc.Store.Get(r.Context(), r.PathValue("slug"))
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			a.Log.Error("load artifact", "err", err)
			a.page(w, http.StatusInternalServerError, "message", msg("Something went wrong", "Try again in a moment."))
			return art, false
		}
		a.notFoundAt(w, r, s)
		return art, false
	}
	if art.Expired(a.now()) {
		if s.public || art.OwnerID != 0 {
			a.notFoundAt(w, r, s)
		} else {
			a.page(w, http.StatusGone, "message", msg("Expired", "This artifact has expired and will be deleted soon."))
		}
		return art, false
	}
	return art, true
}

func (a *App) unlocked(r *http.Request, art store.Artifact) bool {
	if !art.HasPassword() {
		return true
	}
	c, err := r.Cookie(cookieName(art.Slug))
	return err == nil && validUnlock(a.UnlockKey, art.Slug, art.SessionEpoch, c.Value, a.now())
}

func (a *App) view(w http.ResponseWriter, r *http.Request, s surface, n int, raw bool) {
	art, acc, ok := a.loadAccess(w, r, s)
	if !ok {
		return
	}
	if n > 0 && !acc.versions {
		a.notFoundFor(w, s)
		return
	}
	if !acc.ownerOrShare && !a.unlocked(r, art) {
		a.lockPage(w, s, art, "", http.StatusUnauthorized)
		return
	}
	html, _, format, shown, err := a.Svc.Document(r.Context(), art, n)
	if err != nil {
		a.notFoundFor(w, s)
		return
	}
	if acc.sharedTo != 0 && !raw {
		_ = a.Svc.Store.MarkSeen(r.Context(), art.Slug, acc.sharedTo)
	}
	if raw {
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Content-Security-Policy", rawCSP)
		h.Set("Cache-Control", "private, no-store")
		if format == store.FormatHTML {
			user, write := a.dataWriter(r, s, art, acc)
			html = withDataScript(html, a.dataEndpoint(r, s, art.Slug), a.mintDataKey(art.Slug, write, user), write)
		}
		html = withNavigationScript(html)
		w.Write(html)
		return
	}
	// Every human view counts, the owner's included (bots are filtered in Record).
	stats.For(a.Svc.Store).Record(art.Slug, clientIP(r, s.ipHeader), r.UserAgent(), r.Referer())
	data := map[string]any{
		"Title": art.Title, "Heading": art.Title, "Slug": art.Slug, "Version": shown, "Current": art.CurrentVer,
		"Sandbox": sandboxFlags, "Private": !s.public, "Owner": art.OwnerHandle, "Updated": art.UpdatedAt,
		"Markdown": format == store.FormatMarkdown,
	}
	// Who is credited in the bar: "Shared by" when it reached the viewer through a share, "by" for
	// another user's page, nothing for your own.
	switch {
	case acc.sharedTo != 0:
		data["SharedBy"] = art.OwnerHandle
		if art.OwnerID == 0 {
			data["SharedBy"] = a.Accounts.OperatorLabel()
		}
	case art.OwnerID != 0 && !(s.public && a.sessionUser(r).ID == art.OwnerID):
		data["By"] = art.OwnerHandle
	}
	if s.public && acc.versions && acc.ownerOrShare {
		// Owners (and recipients allowed history) get a script-free version list in the info menu.
		data["PublicVersions"], _ = a.Svc.Store.Versions(r.Context(), art.Slug)
	}
	if s.public {
		w.Header().Set("Content-Security-Policy", publicViewerCSP)
		w.Header().Set("Cache-Control", "private, no-store")
		a.renderWithHead(w, http.StatusOK, "viewer", data, a.previewTags(art, n, html))
		return
	}
	// Private viewer: version selector and copy link, so it loads folio's script.
	data["Link"] = a.Svc.InfoOf(art).URL
	data["Script"] = true
	if acc.versions {
		data["Versions"], _ = a.Svc.Store.Versions(r.Context(), art.Slug)
	}
	w.Header().Set("Content-Security-Policy", privateViewerCSP)
	w.Header().Set("Cache-Control", "private, no-store")
	a.render(w, http.StatusOK, "viewer", data)
}

func (a *App) viewVersion(w http.ResponseWriter, r *http.Request, s surface, raw bool) {
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n < 1 {
		a.notFound(w)
		return
	}
	a.view(w, r, s, n, raw)
}

func (a *App) unlock(w http.ResponseWriter, r *http.Request, s surface) {
	art, ok := a.load(w, r, s)
	if !ok {
		return
	}
	if !art.HasPassword() {
		http.Redirect(w, r, "/a/"+art.Slug+"/", http.StatusSeeOther)
		return
	}
	if !a.limiter.allow(art.Slug+"|"+clientIP(r, s.ipHeader), a.now()) {
		a.lockPage(w, s, art, "Too many attempts. Wait a minute and try again.", http.StatusTooManyRequests)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if !password.Verify(art.PasswordHash, r.PostFormValue("password")) {
		a.lockPage(w, s, art, "That password is not right.", http.StatusUnauthorized)
		return
	}
	value, _ := makeUnlock(a.UnlockKey, art.Slug, art.SessionEpoch, a.now())
	http.SetCookie(w, &http.Cookie{
		Name: cookieName(art.Slug), Value: value, Path: "/a/" + art.Slug + "/", MaxAge: int(unlockTTL / time.Second),
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode,
	})
	http.Redirect(w, r, "/a/"+art.Slug+"/", http.StatusSeeOther)
}

func (a *App) lockPage(w http.ResponseWriter, s surface, art store.Artifact, errText string, status int) {
	w.Header().Set("Content-Security-Policy", publicPageCSP)
	w.Header().Set("Cache-Control", "no-store")
	a.render(w, status, "locked", map[string]any{"Title": art.Title, "Heading": art.Title, "Slug": art.Slug, "Error": errText,
		"SignIn": s.public && a.membersOn()})
}

func (a *App) notFound(w http.ResponseWriter) {
	a.page(w, http.StatusNotFound, "message", msg("Not found", "There is nothing here."))
}

// notFoundFor is the 404 page; on the public site with members on, it offers sign-in to everyone
// (shown on every 404, so it reveals nothing).
func (a *App) notFoundFor(w http.ResponseWriter, s surface) {
	m := msg("Not found", "There is nothing here.")
	if s.public && a.membersOn() {
		m["SignIn"] = true
	}
	w.Header().Set("Cache-Control", "no-store")
	a.page(w, http.StatusNotFound, "message", m)
}

// notFoundAt is notFoundFor for artifact URLs. On the public site, a signed-out visitor opening
// /a/<slug>/ gets the "Sign in to open this" gate, which returns to that path after sign-in. The
// body depends only on the requested path, never on whether the artifact exists or is private.
func (a *App) notFoundAt(w http.ResponseWriter, r *http.Request, s surface) {
	slug := r.PathValue("slug")
	if !s.public || !a.membersOn() || !store.ValidSlug(slug) || r.URL.Path != "/a/"+slug+"/" || a.sessionUser(r).ID != 0 {
		a.notFoundFor(w, s)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	a.page(w, http.StatusNotFound, "login", map[string]any{"Title": "Sign in to open this", "Gate": true, "Next": r.URL.Path})
}

func msg(title, text string) map[string]any {
	return map[string]any{"Title": title, "Heading": title, "Text": text}
}

// page renders a script-free page (messages, errors): safe on both routers.
func (a *App) page(w http.ResponseWriter, status int, name string, data any) {
	w.Header().Set("Content-Security-Policy", publicPageCSP)
	a.render(w, status, name, data)
}

// privatePage renders a signed-in page that loads folio's own script. A page with "Frame" set
// (an artifact page with a preview) may also frame the sandboxed raw artifact from its own origin.
func (a *App) privatePage(w http.ResponseWriter, status int, name string, data map[string]any) {
	data["Script"] = true
	csp := privatePageCSP
	if data["Frame"] == true {
		csp = privateViewerCSP
	}
	w.Header().Set("Content-Security-Policy", csp)
	w.Header().Set("Cache-Control", "no-store")
	a.render(w, status, name, data)
}

func (a *App) render(w http.ResponseWriter, status int, name string, data any) {
	var b bytes.Buffer
	if err := templates.ExecuteTemplate(&b, name+".html", data); err != nil {
		a.Log.Error("render", "template", name, "err", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(b.Bytes())
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MiB"
	case n >= 1<<10:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KiB"
	default:
		return strconv.FormatInt(n, 10) + " B"
	}
}
