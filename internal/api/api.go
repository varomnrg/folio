// Package api is folio's JSON HTTP API under /api/v1. It is the MCP tool set over plain HTTP: the
// same operations (mcpserver.Ops), the same structs and the same errors. Authentication is a bearer
// token only (no cookies, so no CSRF surface; no CORS): the operator token on the private site, a
// member's agent token on the public site.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/mcpserver"
	"github.com/varomnrg/folio/internal/members"
)

// Prefix is where the API is mounted on both routers.
const Prefix = "/api/v1/"

// authFunc identifies the caller from a bearer token: the actor and its rate-limit key.
type authFunc func(ctx context.Context, token string) (artifacts.Actor, string, bool)

// Private serves the API for the private site: only operator tokens (the startup token or one made
// on the dashboard) are admitted.
func Private(svc *artifacts.Service, acc *members.Accounts, operatorToken string, maxBody int64) http.Handler {
	check := mcpserver.OperatorCheck(svc.Store, operatorToken)
	return noStore(routes(svc, acc, maxBody, func(ctx context.Context, token string) (artifacts.Actor, string, bool) {
		key, ok := check(ctx, token)
		return artifacts.Operator, key, ok
	}))
}

// Public serves the API for the public site: only live member agent tokens are admitted.
func Public(svc *artifacts.Service, acc *members.Accounts, maxBody int64) http.Handler {
	return noStore(routes(svc, acc, maxBody, func(ctx context.Context, token string) (artifacts.Actor, string, bool) {
		u, err := acc.TokenUser(ctx, token)
		if err != nil {
			return artifacts.Actor{}, "", false
		}
		return members.ActorOf(u), artifacts.TokenKey(token), true
	}))
}

func noStore(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

type handler struct {
	ops     mcpserver.Ops
	maxBody int64
	auth    authFunc
}

type authed func(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, key string)

func routes(svc *artifacts.Service, acc *members.Accounts, maxBody int64, auth authFunc) http.Handler {
	h := &handler{ops: mcpserver.Ops{Svc: svc, Acc: acc}, maxBody: maxBody, auth: auth}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/artifacts", h.wrap(false, h.list))
	mux.HandleFunc("POST /api/v1/artifacts", h.wrap(true, h.publish))
	mux.HandleFunc("GET /api/v1/artifacts/{slug}", h.wrap(false, h.get))
	mux.HandleFunc("GET /api/v1/artifacts/{slug}/stats", h.wrap(false, h.stats))
	mux.HandleFunc("PATCH /api/v1/artifacts/{slug}", h.wrap(true, h.update))
	mux.HandleFunc("DELETE /api/v1/artifacts/{slug}", h.wrap(true, h.delete))
	mux.HandleFunc("GET /api/v1/artifacts/{slug}/data", h.wrap(false, h.data))
	mux.HandleFunc("DELETE /api/v1/artifacts/{slug}/data", h.wrap(true, h.clearData))
	if acc.Enabled() {
		mux.HandleFunc("GET /api/v1/artifacts/{slug}/shares", h.wrap(false, h.shares))
		mux.HandleFunc("POST /api/v1/artifacts/{slug}/shares", h.wrap(true, h.share))
		mux.HandleFunc("DELETE /api/v1/artifacts/{slug}/shares/{email}", h.wrap(true, h.unshare))
	}
	mux.HandleFunc("/api/v1/", func(w http.ResponseWriter, r *http.Request) {
		fail(w, http.StatusNotFound, errors.New("no such endpoint"))
	})
	return mux
}

// wrap authenticates with the bearer token and, for writes, charges the shared rate limit.
func (h *handler) wrap(write bool, f authed) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || tok == "" {
			unauthorized(w)
			return
		}
		actor, key, ok := h.auth(r.Context(), tok)
		if !ok {
			unauthorized(w)
			return
		}
		if write {
			if err := h.ops.Allow(key); err != nil {
				w.Header().Set("Retry-After", "60")
				fail(w, http.StatusTooManyRequests, err)
				return
			}
		}
		f(w, r, actor, key)
	}
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="folio"`)
	fail(w, http.StatusUnauthorized, errors.New("unauthorized"))
}

type errorOut struct {
	Error string `json:"error"`
}

func fail(w http.ResponseWriter, status int, err error) {
	reply(w, status, errorOut{Error: err.Error()})
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// failErr maps the errors the shared operations return to a status.
func failErr(w http.ResponseWriter, err error) {
	var nf mcpserver.NoArtifactError
	var q artifacts.QuotaError
	switch {
	case errors.As(err, &nf):
		fail(w, http.StatusNotFound, err)
	case errors.Is(err, artifacts.ErrPublicNeedsPerson), errors.Is(err, artifacts.ErrLocked), errors.Is(err, artifacts.ErrOperatorReadOnly):
		fail(w, http.StatusForbidden, err)
	case errors.As(err, &q):
		fail(w, http.StatusRequestEntityTooLarge, err)
	default:
		fail(w, http.StatusBadRequest, err)
	}
}

func (h *handler) decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, h.maxBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		status := http.StatusBadRequest
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			status = http.StatusRequestEntityTooLarge
		}
		fail(w, status, errors.New("invalid JSON body: "+err.Error()))
		return false
	}
	return true
}

func (h *handler) list(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, _ string) {
	out, err := h.ops.List(r.Context(), actor, r.URL.Query().Get("q"), r.URL.Query().Get("starred") == "1")
	respond(w, http.StatusOK, out, err)
}

func (h *handler) publish(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, _ string) {
	var in mcpserver.PublishIn
	if !h.decode(w, r, &in) {
		return
	}
	out, err := h.ops.Publish(r.Context(), actor, in)
	respond(w, http.StatusCreated, out, err)
}

func (h *handler) get(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, _ string) {
	n := 0
	if v := r.URL.Query().Get("version"); v != "" {
		var err error
		if n, err = strconv.Atoi(v); err != nil || n < 1 {
			fail(w, http.StatusBadRequest, errors.New("version must be a positive number"))
			return
		}
	}
	out, err := h.ops.Get(r.Context(), actor, mcpserver.GetIn{Slug: r.PathValue("slug"), Version: n})
	respond(w, http.StatusOK, out, err)
}

func (h *handler) update(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, _ string) {
	var in mcpserver.UpdateIn
	if !h.decode(w, r, &in) {
		return
	}
	in.Slug = r.PathValue("slug")
	out, err := h.ops.Update(r.Context(), actor, in)
	respond(w, http.StatusOK, out, err)
}

func (h *handler) delete(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, _ string) {
	out, err := h.ops.Delete(r.Context(), actor, r.PathValue("slug"))
	respond(w, http.StatusOK, out, err)
}

func (h *handler) shares(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, _ string) {
	out, err := h.ops.Shares(r.Context(), actor, r.PathValue("slug"))
	respond(w, http.StatusOK, out, err)
}

func (h *handler) share(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, _ string) {
	var in struct {
		Email string `json:"email"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	out, err := h.ops.Share(r.Context(), actor, r.PathValue("slug"), in.Email)
	respond(w, http.StatusOK, out, err)
}

func (h *handler) unshare(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, _ string) {
	out, err := h.ops.Unshare(r.Context(), actor, r.PathValue("slug"), r.PathValue("email"))
	respond(w, http.StatusOK, out, err)
}

func (h *handler) data(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, _ string) {
	out, err := h.ops.Data(r.Context(), actor, r.PathValue("slug"))
	respond(w, http.StatusOK, out, err)
}

func (h *handler) clearData(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, _ string) {
	err := h.ops.ClearData(r.Context(), actor, r.PathValue("slug"))
	respond(w, http.StatusOK, map[string]bool{"cleared": true}, err)
}

func respond(w http.ResponseWriter, status int, v any, err error) {
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, status, v)
}

func (h *handler) stats(w http.ResponseWriter, r *http.Request, actor artifacts.Actor, _ string) {
	out, err := h.ops.Stats(r.Context(), actor, r.PathValue("slug"))
	respond(w, http.StatusOK, out, err)
}
