package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/mcpserver"
	"github.com/varomnrg/folio/internal/members"
	"github.com/varomnrg/folio/internal/store"
)

type dashboard struct {
	app    *App
	origin string // exact scheme://host[:port] of the private site
}

// sameOrigin rejects state changes whose Origin is not exactly the private site. Sandboxed
// artifacts send "Origin: null", so they can never drive the dashboard.
func (d *dashboard) sameOrigin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != d.origin {
			d.app.page(w, http.StatusForbidden, "message", msg("Forbidden", "This request did not come from the folio dashboard."))
			return
		}
		next(w, r)
	}
}

// maxOwnerLinks caps the owner shortcuts in the operator's sidebar.
const maxOwnerLinks = 8

// shell adds what the operator's sidebar needs: the current section, the user count and up to
// maxOwnerLinks owner shortcuts (members with a handle).
func (d *dashboard) shell(r *http.Request, tab string, data map[string]any) map[string]any {
	data["Tab"] = tab
	data["Members"] = d.app.membersOn()
	if d.app.membersOn() {
		if list, err := d.app.Svc.Store.Members(r.Context()); err == nil {
			data["UserCount"] = len(list)
			var owners []string
			for _, u := range list {
				if u.Handle != "" && len(owners) < maxOwnerLinks {
					owners = append(owners, u.Handle)
				}
			}
			data["Owners"] = owners
		}
	}
	return data
}

// connect shows how to add folio to an agent (MCP) and the CLI, with the private site's address.
func (d *dashboard) connect(w http.ResponseWriter, r *http.Request) {
	d.renderConnect(w, r, "", "")
}

// renderConnect shows the Connect page: the operator's agent tokens and the guide. A new secret is
// shown only on the response that created it.
func (d *dashboard) renderConnect(w http.ResponseWriter, r *http.Request, newName, newSecret string) {
	list, err := d.app.Svc.Store.OperatorTokens(r.Context())
	if err != nil {
		d.app.Log.Error("operator tokens", "err", err)
	}
	d.app.privatePage(w, http.StatusOK, "connect", d.shell(r, "connect", map[string]any{
		"Title": "Connect your agent", "Guide": guideData(d.origin, newSecret, true),
		"Tokens": list, "Now": d.app.now(), "NewName": newName, "NewSecret": newSecret, "Max": store.MaxAPITokens,
	}))
}

func (d *dashboard) tokenAction(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	failed := func(err error) {
		d.app.page(w, http.StatusBadRequest, "message", map[string]any{"Title": "Could not save", "Heading": "Could not save", "Text": err.Error(), "Back": "/connect"})
	}
	switch r.PostFormValue("action") {
	case "create":
		name := strings.TrimSpace(r.PostFormValue("name"))
		days, _ := strconv.Atoi(r.PostFormValue("days"))
		secret, err := createOperatorToken(r.Context(), d.app.Svc, name, days)
		if err != nil {
			failed(err)
			return
		}
		d.renderConnect(w, r, name, secret)
	case "regenerate":
		secret := mcpserver.OperatorTokenPrefix + members.Secret()
		if err := d.app.Svc.Store.RegenerateOperatorToken(r.Context(), id, secret); err != nil {
			failed(errors.New("no such token"))
			return
		}
		d.renderConnect(w, r, r.PostFormValue("name"), secret)
	case "revoke":
		_ = d.app.Svc.Store.RevokeOperatorToken(r.Context(), id)
		http.Redirect(w, r, "/connect", http.StatusSeeOther)
	default:
		failed(errors.New("unknown action"))
	}
}

func createOperatorToken(ctx context.Context, svc *artifacts.Service, name string, days int) (string, error) {
	if name == "" || len([]rune(name)) > 40 {
		return "", errors.New("give the token a name of up to 40 characters")
	}
	var exp time.Time
	switch days {
	case 0:
	case 30, 90, 365:
		exp = svc.Now().Add(time.Duration(days) * 24 * time.Hour)
	default:
		return "", errors.New("expiry is 30, 90 or 365 days, or none")
	}
	secret := mcpserver.OperatorTokenPrefix + members.Secret()
	switch err := svc.Store.AddOperatorToken(ctx, name, secret, exp); {
	case errors.Is(err, store.ErrTooMany):
		return "", fmt.Errorf("you can have at most %d tokens; revoke one first", store.MaxAPITokens)
	case errors.Is(err, store.ErrExists):
		return "", errors.New("you already have a token with that name")
	case err != nil:
		return "", err
	}
	return secret, nil
}

func (d *dashboard) index(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	owner := store.AllOwners
	switch o := r.URL.Query().Get("owner"); o {
	case "":
	case "me":
		owner = store.OperatorOwner
	default:
		if u, err := d.app.Svc.Store.UserByHandle(r.Context(), o); err == nil {
			owner = u.ID
		} else {
			owner = -2 // unknown handle: empty list
		}
	}
	list, err := d.app.Svc.Store.List(r.Context(), q, owner)
	if err != nil {
		d.app.Log.Error("list", "err", err)
		d.app.page(w, http.StatusInternalServerError, "message", msg("Something went wrong", "Try again in a moment."))
		return
	}
	now := d.app.now()
	type row struct {
		artifacts.Info
		Ago      string
		Readable bool // the operator may open it (own, or a member's public one)
		Disabled bool // owner disabled
		Views    int  // last 30 days
		Soon     string
	}
	views := d.app.viewTotals(r)
	stars, _ := d.app.Svc.Store.Starred(r.Context(), artifacts.Operator.UserID)
	onlyStarred := r.URL.Query().Get("starred") == "1"
	publicOnly := r.URL.Query().Get("public") == "1"
	list = pinStarred(onlyPublic(list, publicOnly), func(a store.Artifact) bool { return stars[a.Slug] }, onlyStarred)
	rows := make([]row, 0, len(list))
	public, expiring := 0, 0
	for _, a := range list {
		info := d.app.Svc.InfoOf(a)
		info.Starred = stars[a.Slug]
		rows = append(rows, row{Info: info, Ago: ago(now, a.UpdatedAt),
			Readable: artifacts.Operator.CanReadContent(a), Disabled: !a.OwnerActive, Views: views[a.Slug], Soon: expiresSoon(a, now)})
		if a.Public {
			public++
		}
		if !a.ExpiresAt.IsZero() && !a.Expired(now) && a.ExpiresAt.Sub(now) < 7*24*time.Hour {
			expiring++
		}
	}
	data := map[string]any{
		"Title": "Artifacts", "Rows": rows, "Query": q, "PublicEnabled": d.app.Svc.PublicBase != "",
		"Total": len(rows), "PublicCount": public, "ExpiringSoon": expiring,
		"Owner": r.URL.Query().Get("owner"), "OnlyStarred": onlyStarred, "OnlyPublic": publicOnly,
		"Back": r.URL.RequestURI(),
	}
	d.shell(r, "artifacts", data)
	if d.app.membersOn() {
		data["MailExhausted"] = d.app.Accounts.MailExhausted(r.Context())
		if shared, err := d.app.Accounts.SharedWithOperator(r.Context()); err == nil {
			data["Shared"] = shared
		}
	}
	d.app.privatePage(w, http.StatusOK, "dashboard", data)
}

func (d *dashboard) detail(w http.ResponseWriter, r *http.Request) {
	art, err := d.app.Svc.Store.Get(r.Context(), r.PathValue("slug"))
	if err != nil {
		d.app.notFound(w)
		return
	}
	versions, err := d.app.Svc.Store.Versions(r.Context(), art.Slug)
	if err != nil {
		d.app.Log.Error("versions", "err", err)
		d.app.page(w, http.StatusInternalServerError, "message", msg("Something went wrong", "Try again in a moment."))
		return
	}
	data := map[string]any{
		"Title": art.Title, "A": d.app.Svc.InfoOf(art), "Versions": versions, "PublicEnabled": d.app.Svc.PublicBase != "",
		"ConfirmDelete": r.URL.Query().Get("confirm") == "delete",
		"Member":        art.OwnerID != 0, "Readable": artifacts.Operator.CanReadContent(art), "OwnerActive": art.OwnerActive,
		"VersionCount": len(versions),
		"Starred":      d.app.Svc.Store.IsStarred(r.Context(), artifacts.Operator.UserID, art.Slug),
		"ExpiryNote":   expiryNoteFor(art, d.app.now(), r.URL.Query().Get("kept") == "1"),
		// The preview frames the content, so only where the operator may read it.
		"Frame": artifacts.Operator.CanReadContent(art) && !art.Expired(d.app.now()), "Sandbox": sandboxFlags,
	}
	d.shell(r, "artifacts", data)
	d.app.addStats(r, art.Slug, data)
	if art.OwnerID != 0 {
		// D29: a member's artifact shows metadata only; versions are listed only if it is public.
		if !artifacts.Operator.CanReadContent(art) {
			data["Versions"] = nil
		}
	} else {
		if d.app.membersOn() {
			data["Shares"], _ = d.app.Svc.Store.SharesOf(r.Context(), art.Slug)
		}
		// Saved data: only for the operator's own artifacts (D29).
		data["Data"], _ = d.app.Svc.DataFor(r.Context(), artifacts.Operator, art.Slug)
		data["DataAction"] = "/api/artifacts/" + art.Slug
	}
	d.app.privatePage(w, http.StatusOK, "detail", data)
}

func (d *dashboard) action(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	t, f := true, false
	var in artifacts.UpdateInput
	art, err := d.app.Svc.Store.Get(r.Context(), slug)
	if err != nil {
		d.app.notFound(w)
		return
	}
	if act := r.PostFormValue("action"); act == "star" || act == "unstar" {
		d.app.starAction(w, r, artifacts.Operator, slug, act == "star", "/manage/"+slug, func() { d.app.notFound(w) })
		return
	}
	if art.OwnerID != 0 {
		d.moderate(w, r, art)
		return
	}
	switch r.PostFormValue("action") {
	case "clear-data":
		if err := d.app.Svc.ClearDataFor(r.Context(), artifacts.Operator, slug); err != nil {
			d.app.notFound(w)
			return
		}
		http.Redirect(w, r, "/manage/"+slug, http.StatusSeeOther)
		return
	case "publish":
		in.Public = &t
	case "unpublish":
		in.Public = &f
	case "history-on":
		in.ShareHistory = &t
	case "history-off":
		in.ShareHistory = &f
	case "set-password":
		pw := r.PostFormValue("password")
		if pw == "" {
			d.app.page(w, http.StatusBadRequest, "message", msg("Password required", "Enter a password, or use Remove password."))
			return
		}
		in.Password = &pw
	case "clear-password":
		empty := ""
		in.Password = &empty
	case "set-expiry":
		days, err := strconv.Atoi(r.PostFormValue("days"))
		if err != nil || days < 1 {
			d.app.page(w, http.StatusBadRequest, "message", msg("Invalid expiry", "Enter a whole number of days, 1 or more."))
			return
		}
		in.ExpiresInDays = &days
	case "clear-expiry":
		zero := 0
		in.ExpiresInDays = &zero
	case "set-description":
		desc := r.PostFormValue("description")
		in.Description = &desc
	case "delete":
		if err := d.app.Svc.Store.Delete(r.Context(), slug); err != nil && !errors.Is(err, store.ErrNotFound) {
			d.app.Log.Error("delete", "err", err)
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	default:
		d.app.page(w, http.StatusBadRequest, "message", msg("Unknown action", "Go back and try again."))
		return
	}
	if _, err := d.app.Svc.Update(r.Context(), slug, in); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			d.app.notFound(w)
			return
		}
		d.app.page(w, http.StatusBadRequest, "message", msg("Could not save", err.Error()))
		return
	}
	// The dashboard's row menu asks to come back to the list; everything else returns to the detail page.
	if r.PostFormValue("back") == "/" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/manage/"+slug, http.StatusSeeOther)
}

// moderate applies the operator's controls on a member's artifact: make private (locked), release
// the lock, or delete. Content is never shown or changed (D29).
func (d *dashboard) moderate(w http.ResponseWriter, r *http.Request, art store.Artifact) {
	var err error
	switch r.PostFormValue("action") {
	case "unpublish", "lock":
		err = d.app.Svc.OperatorModerate(r.Context(), art.Slug, true)
	case "unlock":
		err = d.app.Svc.OperatorModerate(r.Context(), art.Slug, false)
	case "delete":
		err = d.app.Svc.DeleteAs(r.Context(), artifacts.Operator, true, art.Slug)
		if err == nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	default:
		d.app.page(w, http.StatusBadRequest, "message", msg("Not allowed", "Members' artifacts can only be made private, released, or deleted."))
		return
	}
	if err != nil {
		d.app.Log.Error("moderate", "err", err)
		d.app.page(w, http.StatusInternalServerError, "message", msg("Something went wrong", "Try again in a moment."))
		return
	}
	if r.PostFormValue("back") == "/" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/manage/"+art.Slug, http.StatusSeeOther)
}

// shareAction shares or unshares an operator artifact.
func (d *dashboard) shareAction(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	slug := r.PathValue("slug")
	var err error
	switch r.PostFormValue("action") {
	case "share":
		err = d.app.Accounts.Share(r.Context(), artifacts.Operator, slug, r.PostFormValue("email"))
	case "unshare":
		err = d.app.Accounts.Unshare(r.Context(), artifacts.Operator, slug, r.PostFormValue("email"))
	default:
		err = errors.New("unknown action")
	}
	if errors.Is(err, store.ErrNotFound) {
		d.app.notFound(w)
		return
	}
	if err != nil {
		d.app.page(w, http.StatusBadRequest, "message", map[string]any{"Title": "Could not share", "Heading": "Could not share", "Text": err.Error(), "Back": "/manage/" + slug})
		return
	}
	http.Redirect(w, r, "/manage/"+slug, http.StatusSeeOther)
}

// users lists invited users with usage and the invite form.
func (d *dashboard) users(w http.ResponseWriter, r *http.Request) {
	list, err := d.app.Svc.Store.Members(r.Context())
	if err != nil {
		d.app.Log.Error("members", "err", err)
		d.app.page(w, http.StatusInternalServerError, "message", msg("Something went wrong", "Try again in a moment."))
		return
	}
	type row struct {
		store.User
		Used      int64
		Artifacts int
		Login     string
	}
	rows := make([]row, 0, len(list))
	for _, u := range list {
		used, _ := d.app.Svc.Store.Usage(r.Context(), u.ID)
		arts, _ := d.app.Svc.Store.List(r.Context(), "", u.ID)
		login := "never"
		if !u.LastLoginAt.IsZero() {
			login = ago(d.app.now(), u.LastLoginAt)
		}
		rows = append(rows, row{User: u, Used: used, Artifacts: len(arts), Login: login})
	}
	pending := 0
	for _, u := range list {
		if u.Status == "invited" {
			pending++
		}
	}
	d.app.privatePage(w, http.StatusOK, "users", d.shell(r, "users", map[string]any{
		"Title": "Users", "Rows": rows, "DefaultQuotaMiB": d.app.Accounts.DefaultQuota >> 20,
		"MailExhausted": d.app.Accounts.MailExhausted(r.Context()), "Pending": pending,
		"Notice": r.URL.Query().Get("n"),
	}))
}

// userAction invites and manages users. There is no remove (users delete themselves).
func (d *dashboard) userAction(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	var err error
	notice := ""
	switch r.PostFormValue("action") {
	case "invite":
		quota := d.app.Accounts.DefaultQuota
		if v := strings.TrimSpace(r.PostFormValue("quota_mib")); v != "" {
			n, perr := strconv.ParseInt(v, 10, 64)
			if perr != nil || n < 1 {
				err = errors.New("storage must be a whole number of MiB, 1 or more")
				break
			}
			quota = n << 20
		}
		var sent bool
		_, sent, err = d.app.Accounts.Invite(ctx, r.PostFormValue("email"), r.PostFormValue("handle"), quota)
		notice = "invited"
		if err == nil && !sent {
			notice = "invited-unsent"
		}
	case "resend":
		var sent bool
		_, sent, err = d.app.Accounts.Resend(ctx, id, true)
		notice = "resent"
		if err == nil && !sent {
			notice = "invited-unsent"
		}
	case "copy-link":
		var link string
		if link, _, err = d.app.Accounts.Resend(ctx, id, false); err == nil {
			d.renderInviteLink(w, r, link)
			return
		}
	case "cancel":
		err = d.app.Accounts.CancelInvite(ctx, id)
		notice = "cancelled"
	case "disable":
		err = d.app.Accounts.SetEnabled(ctx, id, false)
		notice = "disabled"
	case "enable":
		err = d.app.Accounts.SetEnabled(ctx, id, true)
		notice = "enabled"
	case "quota":
		n, perr := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("quota_mib")), 10, 64)
		if perr != nil || n < 1 {
			err = errors.New("storage must be a whole number of MiB, 1 or more")
			break
		}
		err = d.app.Svc.Store.SetQuota(ctx, id, n<<20)
		notice = "saved"
	default:
		err = errors.New("unknown action")
	}
	if err != nil {
		d.app.page(w, http.StatusBadRequest, "message", map[string]any{"Title": "Could not save", "Heading": "Could not save", "Text": err.Error(), "Back": "/users"})
		return
	}
	http.Redirect(w, r, "/users?n="+notice, http.StatusSeeOther)
}

func (d *dashboard) renderInviteLink(w http.ResponseWriter, r *http.Request, link string) {
	d.app.privatePage(w, http.StatusOK, "invite_link", d.shell(r, "users", map[string]any{"Title": "Invite link", "Link": link}))
}

// ago renders a short relative time for the dashboard.
func ago(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + " min ago"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + " h ago"
	case d < 48*time.Hour:
		return "yesterday"
	case d < 30*24*time.Hour:
		return strconv.Itoa(int(d/(24*time.Hour))) + " days ago"
	default:
		return t.UTC().Format("2006-01-02")
	}
}
