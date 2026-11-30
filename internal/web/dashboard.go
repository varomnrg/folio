package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/varomnrg/folio/internal/artifacts"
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

func (d *dashboard) index(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	list, err := d.app.Svc.Store.List(r.Context(), q)
	if err != nil {
		d.app.Log.Error("list", "err", err)
		d.app.page(w, http.StatusInternalServerError, "message", msg("Something went wrong", "Try again in a moment."))
		return
	}
	now := d.app.now()
	type row struct {
		artifacts.Info
		Ago string
	}
	rows := make([]row, 0, len(list))
	public, expiring := 0, 0
	for _, a := range list {
		rows = append(rows, row{Info: d.app.Svc.InfoOf(a), Ago: ago(now, a.UpdatedAt)})
		if a.Public {
			public++
		}
		if !a.ExpiresAt.IsZero() && !a.Expired(now) && a.ExpiresAt.Sub(now) < 7*24*time.Hour {
			expiring++
		}
	}
	d.app.privatePage(w, http.StatusOK, "dashboard", map[string]any{
		"Title": "Artifacts", "Rows": rows, "Query": q, "PublicEnabled": d.app.Svc.PublicBase != "",
		"Total": len(rows), "PublicCount": public, "ExpiringSoon": expiring,
	})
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
	d.app.privatePage(w, http.StatusOK, "detail", map[string]any{
		"Title": art.Title, "A": d.app.Svc.InfoOf(art), "Versions": versions, "PublicEnabled": d.app.Svc.PublicBase != "",
		"ConfirmDelete": r.URL.Query().Get("confirm") == "delete",
	})
}

func (d *dashboard) action(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	t, f := true, false
	var in artifacts.UpdateInput
	switch r.PostFormValue("action") {
	case "publish":
		in.Public = &t
	case "unpublish":
		in.Public = &f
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
