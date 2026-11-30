package web

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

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
	rows := make([]artifacts.Info, 0, len(list))
	for _, a := range list {
		rows = append(rows, d.app.Svc.InfoOf(a))
	}
	d.app.page(w, http.StatusOK, "dashboard", map[string]any{"Rows": rows, "Query": q, "PublicEnabled": d.app.Svc.PublicBase != ""})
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
	d.app.page(w, http.StatusOK, "detail", map[string]any{
		"A": d.app.Svc.InfoOf(art), "Versions": versions, "PublicEnabled": d.app.Svc.PublicBase != "",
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
	http.Redirect(w, r, "/manage/"+slug, http.StatusSeeOther)
}
