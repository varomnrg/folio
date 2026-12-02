package web

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/members"
	"github.com/varomnrg/folio/internal/store"
)

const sessionCookieSecure = "__Host-folio_s"
const sessionCookiePlain = "folio_s" // http (local development): __Host- requires Secure

func sessionCookieName(secure bool) string {
	if secure {
		return sessionCookieSecure
	}
	return sessionCookiePlain
}

// sessionUser returns the signed-in user on the public site, or the zero User. Over https only the
// __Host- cookie counts, so a sibling subdomain cannot plant a session.
func (a *App) sessionUser(r *http.Request) store.User {
	if !a.membersOn() {
		return store.User{}
	}
	if c, err := r.Cookie(sessionCookieName(a.publicSecure)); err == nil {
		if u, err := a.Accounts.Session(r.Context(), c.Value); err == nil {
			return u
		}
	}
	return store.User{}
}

func (a *App) setSession(w http.ResponseWriter, s surface, secret string) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName(s.secure), Value: secret, Path: "/", MaxAge: int(members.SessionTTL / time.Second),
		HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode,
	})
}

func (a *App) clearSession(w http.ResponseWriter, s surface) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName(s.secure), Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.secure, SameSite: http.SameSiteLaxMode})
}

type member struct {
	app    *App
	s      surface
	origin string
}

// sameOrigin rejects public-site state changes not coming from the public site itself.
func (m *member) sameOrigin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != m.origin {
			m.app.page(w, http.StatusForbidden, "message", msg("Forbidden", "This request did not come from folio."))
			return
		}
		next(w, r)
	}
}

// signedIn wraps handlers that need a session; members=true also requires a member (not a recipient).
func (m *member) signedIn(membersOnly bool, next func(http.ResponseWriter, *http.Request, store.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := m.app.sessionUser(r)
		if u.ID == 0 {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if membersOnly && !u.Member() {
			http.Redirect(w, r, "/me/shared", http.StatusSeeOther)
			return
		}
		next(w, r, u)
	}
}

func (a *App) memberRoutes(mux *http.ServeMux, s surface, origin string) {
	m := &member{app: a, s: s, origin: origin}
	mux.HandleFunc("GET /login", m.loginForm)
	mux.HandleFunc("POST /login", m.sameOrigin(m.login))
	mux.HandleFunc("GET /auth/{token}", m.confirmPage("auth"))
	mux.HandleFunc("POST /auth/{token}", m.sameOrigin(m.consume("auth")))
	mux.HandleFunc("GET /invite/{token}", m.confirmPage("invite"))
	mux.HandleFunc("POST /invite/{token}", m.sameOrigin(m.consume("invite")))
	mux.HandleFunc("GET /stop/{token}", m.stopPage)
	mux.HandleFunc("POST /stop/{token}", m.sameOrigin(m.stop))
	mux.HandleFunc("POST /logout", m.sameOrigin(m.logout))
	mux.HandleFunc("GET /me", m.signedIn(true, m.dashboard))
	mux.HandleFunc("POST /me/publish", m.sameOrigin(m.signedIn(true, m.publish)))
	mux.HandleFunc("GET /me/a/{slug}", m.signedIn(true, m.detail))
	mux.HandleFunc("POST /me/a/{slug}", m.sameOrigin(m.signedIn(true, m.action)))
	mux.HandleFunc("GET /me/tokens", m.signedIn(true, m.tokens))
	mux.HandleFunc("POST /me/tokens", m.sameOrigin(m.signedIn(true, m.tokenAction)))
	mux.HandleFunc("GET /me/shared", m.signedIn(false, m.shared))
	// Stars: any signed-in user, on their own artifacts and those shared with them.
	mux.HandleFunc("POST /me/star/{slug}", m.sameOrigin(m.signedIn(false, m.star)))
	mux.HandleFunc("GET /me/analytics", m.signedIn(true, m.analytics))
	mux.HandleFunc("GET /me/settings", m.signedIn(false, m.settings))
	mux.HandleFunc("POST /me/settings", m.sameOrigin(m.signedIn(false, m.settingsAction)))
	if a.MemberMCP != nil {
		mux.Handle("/mcp", a.MemberMCP)
	}
}

// ---- Sign-in (script-free pages) ----

func (m *member) loginForm(w http.ResponseWriter, r *http.Request) {
	next := members.SafeNext(r.URL.Query().Get("next"))
	if u := m.app.sessionUser(r); u.ID != 0 {
		if next == "" {
			next = home(u)
		}
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	m.app.page(w, http.StatusOK, "login", map[string]any{"Title": "Sign in", "Next": next})
}

func home(u store.User) string {
	if u.Member() {
		return "/me"
	}
	return "/me/shared"
}

func (m *member) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	next := members.SafeNext(r.PostFormValue("next"))
	email := r.PostFormValue("email")
	m.app.Accounts.RequestLogin(r.Context(), email, clientIP(r, m.s.ipHeader), next)
	w.Header().Set("Cache-Control", "no-store")
	// The answer never depends on the address (no enumeration, nothing echoed).
	m.app.page(w, http.StatusOK, "login", map[string]any{"Title": "Check your email", "Sent": true, "Next": next})
}

// confirmPage shows a button; opening a link alone never consumes it (mail scanners open links).
func (m *member) confirmPage(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		purpose := "login"
		heading, button := "Sign in to folio", "Sign in"
		text, foot := "You'll stay signed in on this device for 30 days.", "Didn't ask for this? Close the page; nothing happens."
		if kind == "invite" {
			purpose = "invite"
			heading, button = m.app.Accounts.OperatorLabel()+" invited you to folio", "Accept and sign in"
			text = "Publish HTML pages from your AI agents and share them with others."
			foot = "Not for you? Ignore this page; the invite expires on its own."
		}
		id, _, err := m.app.Svc.Store.PeekAuthToken(r.Context(), r.PathValue("token"), purpose)
		if err != nil {
			m.expired(w)
			return
		}
		if u, err := m.app.Svc.Store.UserByID(r.Context(), id); err == nil {
			if kind == "invite" && u.Handle != "" {
				text += " You'll appear as " + u.Handle + "."
			} else if kind != "invite" {
				heading = "Sign in as " + u.Email + "?"
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		data := map[string]any{"Title": heading, "Heading": heading, "Text": text, "Foot": foot, "Button": button, "Action": "/" + kind + "/" + r.PathValue("token")}
		if kind == "invite" {
			data["Disclosure"] = members.Disclosure
		}
		m.app.page(w, http.StatusOK, "confirm", data)
	}
}

func (m *member) expired(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	mm := msg("This link has expired", "Links work once and for a limited time. Ask for a new one.")
	mm["SignIn"] = true
	m.app.page(w, http.StatusGone, "message", mm)
}

func (m *member) consume(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var u store.User
		var secret, next string
		var err error
		if kind == "invite" {
			u, secret, err = m.app.Accounts.AcceptInvite(r.Context(), r.PathValue("token"))
		} else {
			u, secret, next, err = m.app.Accounts.ConsumeLogin(r.Context(), r.PathValue("token"))
		}
		if err != nil {
			m.expired(w)
			return
		}
		m.app.setSession(w, m.s, secret)
		if next = members.SafeNext(next); next == "" {
			next = home(u)
		}
		http.Redirect(w, r, next, http.StatusSeeOther)
	}
}

func (m *member) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName(m.s.secure)); err == nil {
		_ = m.app.Svc.Store.DeleteSession(r.Context(), c.Value)
	}
	m.app.clearSession(w, m.s)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (m *member) stopPage(w http.ResponseWriter, r *http.Request) {
	all, err := m.app.Accounts.PeekStop(r.Context(), r.PathValue("token"))
	if err != nil {
		m.app.page(w, http.StatusGone, "message", msg("This link has already been used", "Your email settings are on your folio settings page after you sign in."))
		return
	}
	text := "Stop share emails from this sender. You can undo this in your folio settings."
	if all {
		text = "Stop all share emails from folio. You can undo this in your folio settings."
	}
	w.Header().Set("Cache-Control", "no-store")
	m.app.page(w, http.StatusOK, "confirm", map[string]any{"Title": "Stop emails", "Heading": "Stop emails", "Text": text,
		"Button": "Stop emails", "Action": "/stop/" + r.PathValue("token")})
}

func (m *member) stop(w http.ResponseWriter, r *http.Request) {
	if err := m.app.Accounts.Stop(r.Context(), r.PathValue("token")); err != nil {
		m.app.page(w, http.StatusGone, "message", msg("This link has already been used", "Your email settings are on your folio settings page after you sign in."))
		return
	}
	m.app.page(w, http.StatusOK, "message", msg("Emails stopped", "You won't get these emails any more. Shares still appear when you sign in."))
}

// ---- Signed-in pages (scripted, like the operator's) ----

func (m *member) pageData(r *http.Request, u store.User, title, tab string) map[string]any {
	unseen := 0
	if shared, err := m.app.Svc.Store.SharedWith(r.Context(), u.ID); err == nil {
		for _, s := range shared {
			if !s.Seen {
				unseen++
			}
		}
	}
	return map[string]any{"Title": title, "User": u, "Member": u.Member(), "Tab": tab, "Unseen": unseen}
}

func (m *member) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		m.app.notFoundFor(w, m.s)
	default:
		m.app.page(w, http.StatusBadRequest, "message", map[string]any{"Title": "Could not save", "Heading": "Could not save", "Text": err.Error(), "Back": "/me"})
	}
}

func (m *member) dashboard(w http.ResponseWriter, r *http.Request, u store.User) {
	list, err := m.app.Svc.Store.List(r.Context(), strings.TrimSpace(r.URL.Query().Get("q")), u.ID)
	if err != nil {
		m.fail(w, err)
		return
	}
	used, _ := m.app.Svc.Store.Usage(r.Context(), u.ID)
	now := m.app.now()
	type row struct {
		artifacts.Info
		Ago   string
		Views int
		Soon  string
	}
	views := m.app.viewTotals(r)
	stars, _ := m.app.Svc.Store.Starred(r.Context(), u.ID)
	onlyStarred := r.URL.Query().Get("starred") == "1"
	publicOnly := r.URL.Query().Get("public") == "1"
	list = pinStarred(onlyPublic(list, publicOnly), func(a store.Artifact) bool { return stars[a.Slug] }, onlyStarred)
	rows := make([]row, 0, len(list))
	for _, a := range list {
		info := m.memberInfo(a)
		info.Starred = stars[a.Slug]
		rows = append(rows, row{Info: info, Ago: ago(now, a.UpdatedAt), Views: views[a.Slug], Soon: expiresSoon(a, now)})
	}
	d := m.pageData(r, u, "Your artifacts", "artifacts")
	d["Rows"], d["Used"], d["Quota"], d["Query"] = rows, used, u.QuotaBytes, r.URL.Query().Get("q")
	d["OnlyStarred"], d["OnlyPublic"], d["Back"] = onlyStarred, publicOnly, r.URL.RequestURI()
	m.app.privatePage(w, http.StatusOK, "me", d)
}

// memberInfo returns Info with public links only (members have no private-site access).
func (m *member) memberInfo(a store.Artifact) artifacts.Info {
	i := m.app.Svc.InfoOf(a)
	i.URL = m.origin + "/a/" + a.Slug + "/"
	return i
}

func (m *member) publish(w http.ResponseWriter, r *http.Request, u store.User) {
	r.Body = http.MaxBytesReader(w, r.Body, m.app.Svc.MaxBytes+64<<10)
	if err := r.ParseMultipartForm(m.app.Svc.MaxBytes + 32<<10); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		m.fail(w, errors.New("the upload is too large"))
		return
	}
	body := r.FormValue("html")
	markdown := r.FormValue("format") == "markdown"
	if f, h, err := r.FormFile("file"); err == nil {
		b, _ := io.ReadAll(io.LimitReader(f, m.app.Svc.MaxBytes+1))
		f.Close()
		if len(b) > 0 {
			body = string(b)
			name := strings.ToLower(h.Filename)
			markdown = strings.HasSuffix(name, ".md") || strings.HasSuffix(name, ".markdown")
		}
	}
	in := artifacts.PublishInput{Title: r.FormValue("title"), Slug: r.FormValue("slug")}
	// Delete after: never by default; only 7, 30 or 90 days are offered.
	switch days, _ := strconv.Atoi(r.FormValue("days")); days {
	case 7, 30, 90:
		in.ExpiresInDays = days
	}
	if markdown {
		in.Markdown = body
	} else {
		in.HTML = body
	}
	info, err := m.app.Svc.PublishAs(r.Context(), members.ActorOf(u), false, in)
	if err != nil {
		m.fail(w, err)
		return
	}
	http.Redirect(w, r, "/me/a/"+info.Slug, http.StatusSeeOther)
}

func (m *member) detail(w http.ResponseWriter, r *http.Request, u store.User) {
	art, err := m.app.Svc.GetFor(r.Context(), members.ActorOf(u), r.PathValue("slug"))
	if err != nil {
		m.fail(w, err)
		return
	}
	versions, _ := m.app.Svc.Store.Versions(r.Context(), art.Slug)
	shares, _ := m.app.Svc.Store.SharesOf(r.Context(), art.Slug)
	d := m.pageData(r, u, art.Title, "artifacts")
	d["A"], d["Versions"], d["Shares"], d["ConfirmDelete"] = m.memberInfo(art), versions, shares, r.URL.Query().Get("confirm") == "delete"
	d["Data"], _ = m.app.Svc.DataFor(r.Context(), members.ActorOf(u), art.Slug)
	d["DataAction"] = "/me/a/" + art.Slug
	d["Starred"] = m.app.Svc.Store.IsStarred(r.Context(), u.ID, art.Slug)
	d["ExpiryNote"] = expiryNoteFor(art, m.app.now(), r.URL.Query().Get("kept") == "1")
	d["Frame"], d["Sandbox"] = !art.Expired(m.app.now()), sandboxFlags
	m.app.addStats(r, art.Slug, d)
	m.app.privatePage(w, http.StatusOK, "me_detail", d)
}

func (m *member) action(w http.ResponseWriter, r *http.Request, u store.User) {
	slug := r.PathValue("slug")
	actor := members.ActorOf(u)
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	t, f := true, false
	var in artifacts.UpdateInput
	switch r.PostFormValue("action") {
	case "clear-data":
		if err := m.app.Svc.ClearDataFor(r.Context(), actor, slug); err != nil {
			m.fail(w, err)
			return
		}
		http.Redirect(w, r, "/me/a/"+slug, http.StatusSeeOther)
		return
	case "publish":
		in.Public = &t
	case "unpublish":
		in.Public = &f
	case "set-password":
		pw := r.PostFormValue("password")
		if pw == "" {
			m.fail(w, errors.New("enter a password, or use Remove password"))
			return
		}
		in.Password = &pw
	case "clear-password":
		empty := ""
		in.Password = &empty
	case "set-expiry":
		days, err := strconv.Atoi(r.PostFormValue("days"))
		if err != nil || days < 1 {
			m.fail(w, errors.New("enter a whole number of days, 1 or more"))
			return
		}
		in.ExpiresInDays = &days
	case "clear-expiry":
		zero := 0
		in.ExpiresInDays = &zero
	case "set-description":
		desc := r.PostFormValue("description")
		in.Description = &desc
	case "history-on":
		in.ShareHistory = &t
	case "history-off":
		in.ShareHistory = &f
	case "share":
		if err := m.app.Accounts.Share(r.Context(), actor, slug, r.PostFormValue("email")); err != nil {
			m.fail(w, err)
			return
		}
		http.Redirect(w, r, "/me/a/"+slug, http.StatusSeeOther)
		return
	case "unshare":
		if err := m.app.Accounts.Unshare(r.Context(), actor, slug, r.PostFormValue("email")); err != nil {
			m.fail(w, err)
			return
		}
		http.Redirect(w, r, "/me/a/"+slug, http.StatusSeeOther)
		return
	case "delete":
		if err := m.app.Svc.DeleteAs(r.Context(), actor, false, slug); err != nil && !errors.Is(err, store.ErrNotFound) {
			m.fail(w, err)
			return
		}
		http.Redirect(w, r, "/me", http.StatusSeeOther)
		return
	default:
		m.fail(w, errors.New("unknown action"))
		return
	}
	if _, err := m.app.Svc.UpdateAs(r.Context(), actor, false, slug, in); err != nil {
		m.fail(w, err)
		return
	}
	if r.PostFormValue("back") == "/me" {
		http.Redirect(w, r, "/me", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/me/a/"+slug, http.StatusSeeOther)
}

func (m *member) tokens(w http.ResponseWriter, r *http.Request, u store.User) {
	m.renderTokens(w, r, u, "", "")
}

func (m *member) renderTokens(w http.ResponseWriter, r *http.Request, u store.User, newName, newSecret string) {
	list, err := m.app.Svc.Store.APITokens(r.Context(), u.ID)
	if err != nil {
		m.fail(w, err)
		return
	}
	d := m.pageData(r, u, "Agent tokens", "tokens")
	d["Tokens"], d["Now"], d["NewName"], d["NewSecret"], d["Max"] = list, m.app.now(), newName, newSecret, store.MaxAPITokens
	d["Guide"] = guideData(m.origin, newSecret, false)
	m.app.privatePage(w, http.StatusOK, "me_tokens", d)
}

func (m *member) tokenAction(w http.ResponseWriter, r *http.Request, u store.User) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	switch r.PostFormValue("action") {
	case "create":
		days, _ := strconv.Atoi(r.PostFormValue("days"))
		secret, err := m.app.Accounts.CreateToken(r.Context(), u, r.PostFormValue("name"), days)
		if err != nil {
			m.fail(w, err)
			return
		}
		m.renderTokens(w, r, u, strings.TrimSpace(r.PostFormValue("name")), secret)
	case "regenerate":
		secret, err := m.app.Accounts.RegenerateToken(r.Context(), u, id)
		if err != nil {
			m.fail(w, err)
			return
		}
		m.renderTokens(w, r, u, r.PostFormValue("name"), secret)
	case "revoke":
		if err := m.app.Svc.Store.RevokeAPIToken(r.Context(), u.ID, id); err != nil {
			m.fail(w, err)
			return
		}
		http.Redirect(w, r, "/me/tokens", http.StatusSeeOther)
	default:
		m.fail(w, errors.New("unknown action"))
	}
}

type sharedRow struct {
	store.Shared
	From    string
	Ago     string
	Key     string
	Starred bool
}

func (m *member) star(w http.ResponseWriter, r *http.Request, u store.User) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	slug := r.PathValue("slug")
	act := r.PostFormValue("action")
	if act != "star" && act != "unstar" {
		m.fail(w, errors.New("unknown action"))
		return
	}
	m.app.starAction(w, r, members.ActorOf(u), slug, act == "star", "/me", func() { m.app.notFoundFor(w, m.s) })
}

func (m *member) shared(w http.ResponseWriter, r *http.Request, u store.User) {
	list, err := m.app.Svc.Store.SharedWith(r.Context(), u.ID)
	if err != nil {
		m.fail(w, err)
		return
	}
	stars, _ := m.app.Svc.Store.Starred(r.Context(), u.ID)
	list = pinStarred(list, func(s store.Shared) bool { return stars[s.Slug] }, false)
	rows := make([]sharedRow, 0, len(list))
	for _, s := range list {
		key := store.SenderKey(s.SenderID)
		rows = append(rows, sharedRow{Shared: s, From: m.app.Accounts.SenderLabel(r.Context(), key), Ago: ago(m.app.now(), s.SharedAt), Key: key, Starred: stars[s.Slug]})
	}
	d := m.pageData(r, u, "Shared with me", "shared")
	d["Rows"] = rows
	m.app.privatePage(w, http.StatusOK, "me_shared", d)
}

func (m *member) settings(w http.ResponseWriter, r *http.Request, u store.User) {
	keys, err := m.app.Svc.Store.Blocks(r.Context(), u.ID)
	if err != nil {
		m.fail(w, err)
		return
	}
	type block struct{ Key, Label string }
	var blocks []block
	all := false
	for _, k := range keys {
		if k == "*" {
			all = true
			continue
		}
		blocks = append(blocks, block{k, m.app.Accounts.SenderLabel(r.Context(), k)})
	}
	d := m.pageData(r, u, "Settings", "settings")
	d["Blocks"], d["BlockAll"], d["Disclosure"] = blocks, all, members.Disclosure
	m.app.privatePage(w, http.StatusOK, "me_settings", d)
}

func (m *member) settingsAction(w http.ResponseWriter, r *http.Request, u store.User) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	ctx := r.Context()
	st := m.app.Svc.Store
	var err error
	switch r.PostFormValue("action") {
	case "notify-email":
		err = st.SetNotify(ctx, u.ID, "email")
	case "notify-app":
		err = st.SetNotify(ctx, u.ID, "app")
	case "block":
		key := r.PostFormValue("key")
		if key != "operator" && !strings.HasPrefix(key, "user:") {
			err = errors.New("unknown sender")
			break
		}
		err = st.Block(ctx, u.ID, key)
	case "block-all":
		err = st.Block(ctx, u.ID, "*")
	case "unblock":
		err = st.Unblock(ctx, u.ID, r.PostFormValue("key"))
	case "signout-all":
		if err = st.BumpEpoch(ctx, u.ID); err == nil {
			m.app.clearSession(w, m.s)
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
	case "delete-account":
		if err = m.app.Accounts.DeleteAccount(ctx, u, r.PostFormValue("confirm")); err == nil {
			m.app.clearSession(w, m.s)
			m.app.page(w, http.StatusOK, "message", msg("Deleted", "Your folio data has been deleted. Backups age out on their normal schedule."))
			return
		}
	default:
		err = errors.New("unknown action")
	}
	if err != nil {
		m.fail(w, err)
		return
	}
	back := r.PostFormValue("back")
	if back != "/me/shared" {
		back = "/me/settings"
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
