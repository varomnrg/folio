package web

import (
	"net/http"
	"strconv"

	"github.com/varomnrg/folio/internal/stats"
	"github.com/varomnrg/folio/internal/store"
)

// The analytics overview (D69): totals across artifacts for the operator (all owners, or one) and
// for each member (their own only). Counts and titles only, never content.

func overviewData(o stats.Overview, base string, extra string) map[string]any {
	type rng struct {
		Days    int
		Href    string
		Current bool
	}
	var ranges []rng
	for _, d := range stats.OverviewRanges {
		ranges = append(ranges, rng{d, base + "?days=" + strconv.Itoa(d) + extra, d == o.Range})
	}
	return map[string]any{"O": o, "Ranges": ranges}
}

func (d *dashboard) analytics(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	owner, ownerParam := store.AllOwners, r.URL.Query().Get("owner")
	switch ownerParam {
	case "":
	case "me":
		owner = store.OperatorOwner
	default:
		if u, err := d.app.Svc.Store.UserByHandle(r.Context(), ownerParam); err == nil {
			owner = u.ID
		} else {
			owner = -2 // unknown handle: nothing
		}
	}
	o, err := stats.For(d.app.Svc.Store).Overview(r.Context(), owner, days)
	if err != nil {
		d.app.Log.Error("overview", "err", err)
		d.app.page(w, http.StatusInternalServerError, "message", msg("Something went wrong", "Try again in a moment."))
		return
	}
	extra := ""
	if ownerParam != "" {
		extra = "&owner=" + ownerParam
	}
	data := overviewData(o, "/analytics", extra)
	data["Title"], data["Owner"], data["Operator"] = "Analytics", ownerParam, true
	data["DetailBase"] = "/manage/"
	if d.app.membersOn() {
		if list, err := d.app.Svc.Store.Members(r.Context()); err == nil {
			data["Handles"] = list
		}
	}
	d.app.privatePage(w, http.StatusOK, "analytics", d.shell(r, "analytics", data))
}

func (m *member) analytics(w http.ResponseWriter, r *http.Request, u store.User) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	// Always the member's own artifacts: any owner= parameter is ignored.
	o, err := stats.For(m.app.Svc.Store).Overview(r.Context(), u.ID, days)
	if err != nil {
		m.fail(w, err)
		return
	}
	d := m.pageData(r, u, "Analytics", "analytics")
	for k, v := range overviewData(o, "/me/analytics", "") {
		d[k] = v
	}
	d["DetailBase"] = "/me/a/"
	m.app.privatePage(w, http.StatusOK, "analytics", d)
}
