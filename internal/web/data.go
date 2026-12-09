package web

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/varomnrg/folio/internal/store"
)

// Saved data. An artifact's page reaches its store at /a/<slug>/data with a key folio puts into
// /raw. The key is the only authority (no cookies, CORS "*"), is scoped to one artifact and one
// user, expires, and every request re-checks that its holder may still read or write.

const dataKeyTTL = 12 * time.Hour

// dataKey is a decoded saved-data key.
type dataKey struct {
	slug  string
	write bool
	user  int64 // writer: 0 is the operator; readers: 0 is anonymous
	exp   int64
}

func (a *App) dataMAC(payload string) []byte {
	m := hmac.New(sha256.New, a.DataKey)
	m.Write([]byte(payload))
	return m.Sum(nil)
}

func (a *App) mintDataKey(slug string, write bool, user int64) string {
	mode := "r"
	if write {
		mode = "rw"
	}
	payload := slug + "|" + mode + "|" + strconv.FormatInt(user, 10) + "|" + strconv.FormatInt(a.now().Add(dataKeyTTL).Unix(), 10)
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + base64.RawURLEncoding.EncodeToString(a.dataMAC(payload))
}

func (a *App) parseDataKey(s string) (dataKey, bool) {
	p, m, ok := strings.Cut(s, ".")
	if !ok {
		return dataKey{}, false
	}
	payload, err1 := base64.RawURLEncoding.DecodeString(p)
	mac, err2 := base64.RawURLEncoding.DecodeString(m)
	if err1 != nil || err2 != nil || !hmac.Equal(mac, a.dataMAC(string(payload))) {
		return dataKey{}, false
	}
	f := strings.Split(string(payload), "|")
	if len(f) != 4 || (f[1] != "r" && f[1] != "rw") {
		return dataKey{}, false
	}
	user, err1 := strconv.ParseInt(f[2], 10, 64)
	exp, err2 := strconv.ParseInt(f[3], 10, 64)
	if err1 != nil || err2 != nil || a.now().Unix() >= exp {
		return dataKey{}, false
	}
	return dataKey{slug: f[0], write: f[1] == "rw", user: user, exp: exp}, true
}

// dataWriter returns who may write art's saved data from this request (ok=false: read only).
func (a *App) dataWriter(r *http.Request, s surface, art store.Artifact, acc access) (int64, bool) {
	switch {
	case acc.sharedTo != 0:
		return acc.sharedTo, true
	case !s.public && art.OwnerID == 0:
		return 0, true
	case s.public && acc.ownerOrShare:
		if u := a.sessionUser(r); u.ID != 0 && u.ID == art.OwnerID {
			return u.ID, true
		}
	}
	return 0, false
}

// mayWrite re-checks a write key against the current state: the artifact exists, is live and not
// locked, and the holder still owns it or still has an active share.
func (a *App) mayWrite(r *http.Request, art store.Artifact, user int64) bool {
	if art.Expired(a.now()) || art.OperatorLocked {
		return false
	}
	if user == 0 {
		return art.OwnerID == 0
	}
	u, err := a.Svc.Store.UserByID(r.Context(), user)
	if err != nil || u.Status != "active" {
		return false
	}
	return a.Accounts.CanView(r.Context(), u, art, false)
}

// mayRead re-checks a read key: a public artifact, or a holder who could still write.
func (a *App) mayRead(r *http.Request, art store.Artifact, k dataKey) bool {
	if art.Expired(a.now()) {
		return false
	}
	if k.write {
		return a.mayWrite(r, art, k.user)
	}
	return art.Public && art.OwnerActive
}

var headTag = regexp.MustCompile(`(?i)<head(\s[^>]*)?>`)
var htmlTag = regexp.MustCompile(`(?i)<html(\s[^>]*)?>`)
var doctype = regexp.MustCompile(`(?i)^\s*<!doctype[^>]*>`)

// withDataScript returns doc with folio's saved-data script inserted early in the document.
func withDataScript(doc []byte, endpoint, key string, write bool) []byte {
	cfg, _ := json.Marshal(map[string]any{"u": endpoint, "k": key, "w": write}) // escapes < > &
	script := []byte("<script>" + strings.Replace(dataScript, "__CFG__", string(cfg), 1) + "</script>")
	return injectScript(doc, script)
}

func injectScript(doc, script []byte) []byte {
	for _, re := range []*regexp.Regexp{headTag, htmlTag, doctype} {
		if loc := re.FindIndex(doc); loc != nil {
			out := make([]byte, 0, len(doc)+len(script))
			out = append(out, doc[:loc[1]]...)
			out = append(out, script...)
			return append(out, doc[loc[1]:]...)
		}
	}
	return append(script, doc...)
}

// dataScript defines window.folio.data. Kept small and dependency-free; values are JSON.
const dataScript = `(function(){var c=__CFG__;function q(m,key,body){var o={method:m,headers:{Authorization:"Bearer "+c.k}};` +
	`if(body!==undefined){o.headers["Content-Type"]="application/json";o.body=JSON.stringify(body)}` +
	`return fetch(c.u+(key===undefined?"":"?key="+encodeURIComponent(key)),o).then(function(r){return r.json().then(function(j){` +
	`if(!r.ok)throw new Error(j.error||"folio data: "+r.status);return j})})}` +
	`var d={canWrite:c.w,get:function(k){return q("GET",String(k)).then(function(j){return j.value===undefined?null:j.value})},` +
	`set:function(k,v){return q("PUT",String(k),v===undefined?null:v).then(function(){})},` +
	`delete:function(k){return q("DELETE",String(k)).then(function(){})},` +
	`all:function(){return q("GET").then(function(j){return j.data})}};` +
	`window.folio=Object.freeze({data:Object.freeze(d)})})();`

// data serves /a/{slug}/data for page scripts.
func (a *App) data(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "*")
	h.Set("Cache-Control", "no-store")
	if r.Method == http.MethodOptions {
		h.Set("Access-Control-Allow-Methods", "GET, PUT, DELETE")
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		h.Set("Access-Control-Max-Age", "600")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	slug := r.PathValue("slug")
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	k, ok := a.parseDataKey(tok)
	if !ok {
		dataFail(w, http.StatusUnauthorized, "missing, invalid or expired key; reload the page")
		return
	}
	if k.slug != slug {
		dataFail(w, http.StatusForbidden, "this key is for another artifact")
		return
	}
	art, err := a.Svc.Store.Get(r.Context(), slug)
	if err != nil || !a.mayRead(r, art, k) {
		dataFail(w, http.StatusForbidden, "no access to this artifact's data")
		return
	}
	key, hasKey := r.URL.Query()["key"]
	if r.Method == http.MethodGet {
		if !hasKey {
			entries, err := a.Svc.Store.Data(r.Context(), slug)
			if err != nil {
				dataFail(w, http.StatusInternalServerError, "could not read saved data")
				return
			}
			all := map[string]json.RawMessage{}
			for _, e := range entries {
				all[e.Key] = e.Value
			}
			dataReply(w, map[string]any{"data": all})
			return
		}
		v, err := a.Svc.Store.DataValue(r.Context(), slug, key[0])
		if errors.Is(err, store.ErrNotFound) {
			dataReply(w, map[string]any{"value": nil})
			return
		} else if err != nil {
			dataFail(w, http.StatusInternalServerError, "could not read saved data")
			return
		}
		dataReply(w, map[string]any{"value": v})
		return
	}
	// Writes.
	if !k.write || !a.mayWrite(r, art, k.user) {
		dataFail(w, http.StatusForbidden, "only the owner and people it is shared with can save data here")
		return
	}
	if !hasKey {
		dataFail(w, http.StatusBadRequest, "key is required")
		return
	}
	if !a.dataLimits.Allow(slug + "|" + strconv.FormatInt(k.user, 10)) {
		w.Header().Set("Retry-After", "60")
		dataFail(w, http.StatusTooManyRequests, "too many writes; at most 60 per minute")
		return
	}
	switch r.Method {
	case http.MethodPut:
		body, err := io.ReadAll(io.LimitReader(r.Body, store.DataMaxValueLen+1))
		if err != nil {
			dataFail(w, http.StatusBadRequest, "could not read the value")
			return
		}
		err = a.Svc.Store.SetData(r.Context(), slug, key[0], bytes.TrimSpace(body), k.user)
		var lim store.ErrDataLimit
		switch {
		case errors.As(err, &lim):
			dataFail(w, http.StatusRequestEntityTooLarge, lim.Error())
			return
		case err != nil:
			dataFail(w, http.StatusInternalServerError, "could not save")
			return
		}
	case http.MethodDelete:
		if err := a.Svc.Store.DeleteData(r.Context(), slug, key[0]); err != nil {
			dataFail(w, http.StatusInternalServerError, "could not delete")
			return
		}
	default:
		dataFail(w, http.StatusMethodNotAllowed, "use GET, PUT or DELETE")
		return
	}
	dataReply(w, map[string]any{"ok": true})
}

// dataEndpoint is the absolute URL of slug's data endpoint on the site serving r. Absolute because
// the page runs in an opaque origin.
func (a *App) dataEndpoint(r *http.Request, s surface, slug string) string {
	base := a.Svc.PrivateBase
	if s.public {
		base = a.Svc.PublicBase
	}
	if base == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + r.Host
	}
	return base + "/a/" + slug + "/data"
}

// contentRoutes adds downloads and the saved-data endpoint to a router.
func (a *App) contentRoutes(mux *http.ServeMux, s surface) {
	mux.HandleFunc("GET /a/{slug}/download", func(w http.ResponseWriter, r *http.Request) { a.download(w, r, s, 0, false) })
	mux.HandleFunc("GET /a/{slug}/download.md", func(w http.ResponseWriter, r *http.Request) { a.download(w, r, s, 0, true) })
	mux.HandleFunc("GET /a/{slug}/v/{n}/download", func(w http.ResponseWriter, r *http.Request) {
		if n, err := strconv.Atoi(r.PathValue("n")); err == nil && n > 0 {
			a.download(w, r, s, n, false)
			return
		}
		a.notFound(w)
	})
	mux.HandleFunc("/a/{slug}/data", a.data)
}

// download sends one version as a file, with the same access rules as viewing. It never carries
// the saved-data script or key.
func (a *App) download(w http.ResponseWriter, r *http.Request, s surface, n int, source bool) {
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
	doc, src, format, _, err := a.Svc.Document(r.Context(), art, n)
	if err != nil || (source && format != store.FormatMarkdown) {
		a.notFoundFor(w, s)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Security-Policy", rawCSP)
	if source {
		h.Set("Content-Type", "text/markdown; charset=utf-8")
		h.Set("Content-Disposition", `attachment; filename="`+art.Slug+`.md"`)
		w.Write(src)
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Disposition", `attachment; filename="`+art.Slug+`.html"`)
	w.Write(doc)
}

func dataReply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func dataFail(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
