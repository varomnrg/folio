package web

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/store"
)

// Stars are personal: the operator's are user 0, a member's their user ID. Lists put starred
// artifacts first; ?starred=1 keeps only them.

// pinStarred moves starred items first (stable) and, when only is set, drops the rest.
func pinStarred[T any](items []T, starred func(T) bool, only bool) []T {
	out := make([]T, 0, len(items))
	var rest []T
	for _, it := range items {
		switch {
		case starred(it):
			out = append(out, it)
		case !only:
			rest = append(rest, it)
		}
	}
	return append(out, rest...)
}

// onlyPublic keeps the public artifacts when only is set (the "Public" filter chip).
func onlyPublic(list []store.Artifact, only bool) []store.Artifact {
	if !only {
		return list
	}
	out := list[:0:0]
	for _, a := range list {
		if a.Public {
			out = append(out, a)
		}
	}
	return out
}

// starAction stars or unstars for actor and redirects to a safe local back path. A star by the
// owner that removed an expiry adds ?kept=1 so the page can say so.
func (a *App) starAction(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, slug string, on bool, fallback string, notFound func()) {
	cleared, err := a.Svc.StarFor(r.Context(), actor, slug, on)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, artifacts.ErrNotOwner) {
			notFound()
			return
		}
		a.Log.Error("star", "err", err)
		a.page(w, http.StatusInternalServerError, "message", msg("Something went wrong", "Try again in a moment."))
		return
	}
	back := r.PostFormValue("back")
	if !localPath(back) {
		back = fallback
	}
	if cleared {
		u, _ := url.Parse(back)
		q := u.Query()
		q.Set("kept", "1")
		u.RawQuery = q.Encode()
		back = u.String()
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// localPath accepts only same-site absolute paths ("/x", not "//host" or "/\host").
func localPath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.HasPrefix(p, "/\\") && !strings.ContainsAny(p, "\r\n")
}

type expiryNote struct {
	Text string
	Soon bool
}

// expiryNoteFor describes when an artifact is deleted, for detail pages.
func expiryNoteFor(a store.Artifact, now time.Time, kept bool) *expiryNote {
	if kept && a.ExpiresAt.IsZero() {
		return &expiryNote{Text: "Starred: kept forever. Its expiry was removed."}
	}
	if a.ExpiresAt.IsZero() {
		return nil
	}
	if a.Expired(now) {
		left := daysLeft(now, a.ExpiresAt.Add(7*24*time.Hour))
		return &expiryNote{Text: fmt.Sprintf("Expired. It will be removed %s. Set a new expiry or keep it forever to restore it.", inDays(left)), Soon: true}
	}
	left := daysLeft(now, a.ExpiresAt)
	return &expiryNote{Text: fmt.Sprintf("Deletes %s (%s UTC). Star it or choose Keep forever to keep it.", inDays(left), a.ExpiresAt.UTC().Format("2 Jan 15:04")), Soon: left <= 7}
}

// expiresSoon is the list note for artifacts deleting within 7 days ("expires in 3d").
func expiresSoon(a store.Artifact, now time.Time) string {
	if a.ExpiresAt.IsZero() || a.Expired(now) || a.ExpiresAt.Sub(now) > 7*24*time.Hour {
		return ""
	}
	return fmt.Sprintf("expires in %dd", daysLeft(now, a.ExpiresAt))
}

// daysLeft rounds up, so anything under a day is 1.
func daysLeft(now, t time.Time) int {
	d := t.Sub(now)
	if d <= 0 {
		return 0
	}
	return int((d + 24*time.Hour - 1) / (24 * time.Hour))
}

func inDays(n int) string {
	switch n {
	case 0:
		return "today"
	case 1:
		return "in 1 day"
	}
	return fmt.Sprintf("in %d days", n)
}
