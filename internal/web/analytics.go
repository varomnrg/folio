package web

import (
	"net/http"

	"github.com/varomnrg/folio/internal/stats"
	"github.com/varomnrg/folio/internal/store"
)

// viewTotals returns each artifact's views over the last 30 days, for list columns.
func (a *App) viewTotals(r *http.Request) map[string]int {
	c := stats.For(a.Svc.Store)
	_ = c.Flush(r.Context())
	out, err := a.Svc.Store.ViewTotalsSince(r.Context(), store.Day(a.Svc.Store.Now().AddDate(0, 0, -(stats.Window-1))))
	if err != nil {
		a.Log.Error("view totals", "err", err)
		return map[string]int{}
	}
	return out
}

// addStats puts slug's report in page data under "Stats". Callers have already checked access.
func (a *App) addStats(r *http.Request, slug string, data map[string]any) {
	rep, err := stats.For(a.Svc.Store).Report(r.Context(), slug)
	if err != nil {
		a.Log.Error("stats report", "err", err)
		return
	}
	data["Stats"] = rep
}
