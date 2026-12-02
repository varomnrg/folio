// Package mcpserver exposes artifact operations as MCP tools over streamable HTTP. The operator
// endpoint (private site, operator token) and the member endpoint (public site, member agent tokens)
// share the tools but differ in scope: members see only their own artifacts and cannot make one
// public; the operator never reads or changes members' private content.
package mcpserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/members"
	"github.com/varomnrg/folio/internal/store"
)

// Version is reported to MCP clients.
var Version = "dev"

type publishIn struct {
	Title         string `json:"title,omitempty" jsonschema:"Short human title; also used to derive the slug. Required for html; for markdown it defaults to the first # heading"`
	HTML          string `json:"html,omitempty" jsonschema:"One complete, self-contained HTML document (inline CSS and JS; no local files). Its scripts can keep small JSON values with window.folio.data (see the server instructions). Give html or markdown"`
	Markdown      string `json:"markdown,omitempty" jsonschema:"Markdown source instead of html (GitHub-flavoured: tables, task lists, code). folio renders it as a readable document; raw HTML inside it is shown as text"`
	Slug          string `json:"slug,omitempty" jsonschema:"Optional readable slug; a taken slug gets -2, -3, ..."`
	Public        bool   `json:"public,omitempty" jsonschema:"Make it readable by anyone on the internet. Default false. Only when the user asks to share it publicly"`
	Password      string `json:"password,omitempty" jsonschema:"Optional password viewers must enter"`
	ExpiresInDays int    `json:"expires_in_days,omitempty" jsonschema:"Optional lifetime in days (for example 7, 30 or 90); by default it is kept forever. If the user stars it, the expiry is removed"`
	Description   string `json:"description,omitempty" jsonschema:"Optional one-sentence summary (at most 300 characters) shown in link previews of public artifacts"`
}

type updateIn struct {
	Slug          string  `json:"slug" jsonschema:"Slug of an existing artifact"`
	HTML          *string `json:"html,omitempty" jsonschema:"New full HTML document; becomes the next version"`
	Markdown      *string `json:"markdown,omitempty" jsonschema:"New Markdown source instead of html; becomes the next version"`
	Title         *string `json:"title,omitempty" jsonschema:"New title"`
	Public        *bool   `json:"public,omitempty" jsonschema:"true to publish on the public site, false to make it private"`
	Password      *string `json:"password,omitempty" jsonschema:"New password; empty string removes the password"`
	ExpiresInDays *int    `json:"expires_in_days,omitempty" jsonschema:"New lifetime in days from now; 0 removes the expiry"`
	ShareHistory  *bool   `json:"share_history,omitempty" jsonschema:"Whether people it is shared with may also open earlier versions"`
	Description   *string `json:"description,omitempty" jsonschema:"New description (at most 300 characters); empty string removes it"`
}

type slugIn struct {
	Slug string `json:"slug" jsonschema:"Artifact slug"`
}

type getIn struct {
	Slug    string `json:"slug" jsonschema:"Artifact slug"`
	Version int    `json:"version,omitempty" jsonschema:"Version number; default is the current version"`
}

type getOut struct {
	artifacts.Info
	ShownVersion int    `json:"shown_version"`
	HTML         string `json:"html"`               // the served document (Markdown rendered)
	Markdown     string `json:"markdown,omitempty"` // the source, for Markdown versions
}

type dataOut struct {
	Entries []dataEntry `json:"entries"`
}

type dataEntry struct {
	Key       string `json:"key"`
	Value     any    `json:"value" jsonschema:"The stored JSON value"`
	UpdatedAt string `json:"updated_at"`
}

type listIn struct {
	Query       string `json:"query,omitempty" jsonschema:"Optional case-insensitive filter on title or slug"`
	StarredOnly bool   `json:"starred_only,omitempty" jsonschema:"Only artifacts the user starred"`
}

type listOut struct {
	Artifacts []artifacts.Info `json:"artifacts"`
}

type deleteOut struct {
	Deleted bool `json:"deleted"`
}

type shareIn struct {
	Slug  string `json:"slug" jsonschema:"Slug of one of your private artifacts"`
	Email string `json:"email" jsonschema:"Email address to share with; they are notified and sign in with it to view"`
}

type shareOut struct {
	Shared bool `json:"shared"`
}

type sharesOut struct {
	Recipients []recipient `json:"recipients"`
}

type recipient struct {
	Email    string `json:"email"`
	SharedAt string `json:"shared_at"`
	Opened   bool   `json:"opened"`
}

type membersOut struct {
	Members []memberInfo `json:"members"`
}

type memberInfo struct {
	Handle     string `json:"handle"`
	Status     string `json:"status"`
	UsedBytes  int64  `json:"used_bytes"`
	QuotaBytes int64  `json:"quota_bytes"`
	Artifacts  int    `json:"artifacts"`
}

// NoArtifactError is the not-found error agents see; it is also what the HTTP API maps to 404.
type NoArtifactError struct{ Slug string }

func (e NoArtifactError) Error() string { return "no artifact with slug " + e.Slug }

func notFound(err error, slug string) error {
	if errors.Is(err, store.ErrNotFound) {
		return NoArtifactError{slug}
	}
	return err
}

// actorFrom returns the request's actor: the member from the verified token, or the operator.
func actorFrom(ctx context.Context, req *mcp.CallToolRequest) artifacts.Actor {
	if req != nil && req.Extra != nil && req.Extra.TokenInfo != nil {
		if a, ok := req.Extra.TokenInfo.Extra["actor"].(artifacts.Actor); ok {
			return a
		}
	}
	return artifacts.Operator
}

// limitKey names the rate-limit bucket of a tool call: the verified member token, else the operator.
func limitKey(req *mcp.CallToolRequest) string {
	if req != nil && req.Extra != nil && req.Extra.TokenInfo != nil {
		if k, ok := req.Extra.TokenInfo.Extra["limit"].(string); ok {
			return k
		}
	}
	return artifacts.OperatorKey
}

// NewServer builds the MCP server. member selects the member tool set.
func NewServer(svc *artifacts.Service, acc *members.Accounts, member bool) *mcp.Server {
	instructions := "folio hosts single-file HTML or Markdown artifacts and returns links. Artifacts are private by default " +
		"(reachable only on the operator's network). Set public only when the user asks to share an artifact publicly. " +
		"get_artifact_stats shows how often an artifact was viewed."
	if member {
		instructions = "folio hosts single-file HTML or Markdown artifacts and returns links. Artifacts you publish are private to " +
			"your account; only you can make one public, on your folio dashboard. You can share a private artifact with an email address. " +
			"get_artifact_stats shows how often one of your artifacts was viewed."
	}
	instructions += "\n\n" + SavedDataHelp
	s := mcp.NewServer(&mcp.Implementation{Name: "folio", Version: Version}, &mcp.ServerOptions{Instructions: instructions})
	publicDesc := "Publish a new self-contained HTML artifact and get its link. Private unless public is true; make it public only when the user asks to share it."
	if member {
		publicDesc = "Publish a new self-contained HTML artifact and get its link. It is private; the user can make it public on their dashboard."
	}
	ops := Ops{Svc: svc, Acc: acc}
	mcp.AddTool(s, &mcp.Tool{Name: "publish_artifact", Description: publicDesc},
		func(ctx context.Context, req *mcp.CallToolRequest, in publishIn) (*mcp.CallToolResult, artifacts.Info, error) {
			if err := ops.Allow(limitKey(req)); err != nil {
				return nil, artifacts.Info{}, err
			}
			info, err := ops.Publish(ctx, actorFrom(ctx, req), in)
			return nil, info, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "update_artifact", Description: "Change one of your artifacts. New html becomes the next version (older versions stay viewable to you)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, artifacts.Info, error) {
			if err := ops.Allow(limitKey(req)); err != nil {
				return nil, artifacts.Info{}, err
			}
			info, err := ops.Update(ctx, actorFrom(ctx, req), in)
			return nil, info, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "get_artifact", Description: "Read one of your artifacts' metadata and HTML (current or a given version)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
			out, err := ops.Get(ctx, actorFrom(ctx, req), in)
			return nil, out, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "get_artifact_data", Description: "Read the saved data of one of your artifacts: the JSON values its page stored with window.folio.data (for example checklist ticks or form answers people entered)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in slugIn) (*mcp.CallToolResult, dataOut, error) {
			out, err := ops.Data(ctx, actorFrom(ctx, req), in.Slug)
			return nil, out, err
		})
	listDesc := "List your artifacts, starred first then newest, optionally filtered by title or slug or to starred ones. `starred` shows the user's own stars; only the user stars or unstars, on the folio dashboard."
	if !member {
		listDesc = "List artifacts, starred first then newest, optionally filtered by title or slug or to starred ones. Members' artifacts carry an owner handle (metadata only). `starred` shows the user's own stars; only the user stars or unstars, on the folio dashboard."
	}
	mcp.AddTool(s, &mcp.Tool{Name: "list_artifacts", Description: listDesc},
		func(ctx context.Context, req *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
			out, err := ops.List(ctx, actorFrom(ctx, req), in.Query, in.StarredOnly)
			return nil, out, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "delete_artifact", Description: "Delete one of your artifacts and all its versions permanently."},
		func(ctx context.Context, req *mcp.CallToolRequest, in slugIn) (*mcp.CallToolResult, deleteOut, error) {
			if err := ops.Allow(limitKey(req)); err != nil {
				return nil, deleteOut{}, err
			}
			out, err := ops.Delete(ctx, actorFrom(ctx, req), in.Slug)
			return nil, out, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "get_artifact_stats", Description: "View counts for an artifact over the last 30 days: daily views and approximate unique visitors, referring domains, phone/desktop split. Counts only; owners see their own, the operator also sees members'."},
		func(ctx context.Context, req *mcp.CallToolRequest, in slugIn) (*mcp.CallToolResult, StatsOut, error) {
			out, err := ops.Stats(ctx, actorFrom(ctx, req), in.Slug)
			return nil, out, err
		})
	if acc.Enabled() {
		mcp.AddTool(s, &mcp.Tool{Name: "share_artifact", Description: "Share one of your private artifacts with an email address. They get one email and sign in with that address to view it."},
			func(ctx context.Context, req *mcp.CallToolRequest, in shareIn) (*mcp.CallToolResult, shareOut, error) {
				if err := ops.Allow(limitKey(req)); err != nil {
					return nil, shareOut{}, err
				}
				out, err := ops.Share(ctx, actorFrom(ctx, req), in.Slug, in.Email)
				return nil, out, err
			})
		mcp.AddTool(s, &mcp.Tool{Name: "unshare_artifact", Description: "Stop sharing one of your artifacts with an email address."},
			func(ctx context.Context, req *mcp.CallToolRequest, in shareIn) (*mcp.CallToolResult, shareOut, error) {
				if err := ops.Allow(limitKey(req)); err != nil {
					return nil, shareOut{}, err
				}
				out, err := ops.Unshare(ctx, actorFrom(ctx, req), in.Slug, in.Email)
				return nil, out, err
			})
		mcp.AddTool(s, &mcp.Tool{Name: "list_shares", Description: "List who one of your artifacts is shared with."},
			func(ctx context.Context, req *mcp.CallToolRequest, in slugIn) (*mcp.CallToolResult, sharesOut, error) {
				out, err := ops.Shares(ctx, actorFrom(ctx, req), in.Slug)
				return nil, out, err
			})
	}
	if !member && acc.Enabled() {
		mcp.AddTool(s, &mcp.Tool{Name: "list_members", Description: "List invited users with status and storage use. Changes are made on the dashboard."},
			func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, membersOut, error) {
				list, err := svc.Store.Members(ctx)
				if err != nil {
					return nil, membersOut{}, err
				}
				out := membersOut{Members: []memberInfo{}}
				for _, u := range list {
					used, _ := svc.Store.Usage(ctx, u.ID)
					arts, _ := svc.Store.List(ctx, "", u.ID)
					out.Members = append(out.Members, memberInfo{Handle: u.Handle, Status: u.Status, UsedBytes: used, QuotaBytes: u.QuotaBytes, Artifacts: len(arts)})
				}
				return nil, out, nil
			})
	}
	return s
}

func streamable(server *mcp.Server, maxBody int64) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// The bearer token is the boundary; folio normally sits behind a reverse proxy whose Host
		// header is not localhost.
		DisableLocalhostProtection: true,
		MaxRequestBodyBytes:        maxBody,
	})
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="folio"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

// Handler serves the operator MCP, admitting only requests bearing the operator token.
func Handler(svc *artifacts.Service, acc *members.Accounts, token string, maxBody int64) http.Handler {
	check := OperatorCheck(svc.Store, token)
	h := streamable(NewServer(svc, acc, false), maxBody)
	verify := func(ctx context.Context, got string, _ *http.Request) (*auth.TokenInfo, error) {
		key, ok := check(ctx, got)
		if !ok {
			return nil, auth.ErrInvalidToken
		}
		// The same UserID for every operator token: they are one principal.
		return &auth.TokenInfo{UserID: "operator", Extra: map[string]any{"actor": artifacts.Operator, "limit": key}}, nil
	}
	return auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(h)
}

// OperatorCheck admits the startup operator token (FOLIO_OPERATOR_TOKEN, compared in constant
// time) or a live operator token created on the private dashboard. It returns the token's
// rate-limit key. Operator tokens are only ever checked by the private site's handlers.
func OperatorCheck(st *store.Store, token string) func(ctx context.Context, got string) (string, bool) {
	want := sha256.Sum256([]byte(token))
	return func(ctx context.Context, got string) (string, bool) {
		if got == "" {
			return "", false
		}
		sum := sha256.Sum256([]byte(got))
		if token != "" && subtle.ConstantTimeCompare(sum[:], want[:]) == 1 {
			return artifacts.OperatorKey, true
		}
		if strings.HasPrefix(got, OperatorTokenPrefix) && st.OperatorTokenValid(ctx, got) {
			return artifacts.TokenKey(got), true
		}
		return "", false
	}
}

// OperatorTokenPrefix marks operator dashboard tokens, so leaks are recognisable and a member token
// is never looked up as an operator token.
const OperatorTokenPrefix = "folio_op_"

// MemberHandler serves the member MCP, admitting only live member agent tokens.
func MemberHandler(svc *artifacts.Service, acc *members.Accounts, maxBody int64) http.Handler {
	h := streamable(NewServer(svc, acc, true), maxBody)
	verify := func(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		u, err := acc.TokenUser(ctx, token)
		if err != nil {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{UserID: strconv.FormatInt(u.ID, 10), Extra: map[string]any{"actor": members.ActorOf(u), "limit": artifacts.TokenKey(token)}}, nil
	}
	return auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(h)
}
