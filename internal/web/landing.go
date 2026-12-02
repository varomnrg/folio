package web

import "net/http"

// landing is the public site's "/": a script-free explainer for invited team members. It shows no
// artifact or account data; only whether the visitor is signed in changes the buttons.
func (a *App) landing(base string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		a.page(w, http.StatusOK, "landing", map[string]any{
			"Title":    "What is folio?",
			"Members":  a.membersOn(),
			"SignedIn": a.sessionUser(r).ID != 0,
			"Base":     base,
		})
	}
}
