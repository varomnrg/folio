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
	Title         string `json:"title" jsonschema:"Short human title; also used to derive the slug"`
	HTML          string `json:"html" jsonschema:"One complete, self-contained HTML document (inline CSS and JS; no local files)"`
	Slug          string `json:"slug,omitempty" jsonschema:"Optional readable slug; a taken slug gets -2, -3, ..."`
	Public        bool   `json:"public,omitempty" jsonschema:"Make it readable by anyone on the internet. Default false. Only when the user asks to share it publicly"`
	Password      string `json:"password,omitempty" jsonschema:"Optional password viewers must enter"`
	ExpiresInDays int    `json:"expires_in_days,omitempty" jsonschema:"Optional lifetime in days; default keeps it forever"`
}

type updateIn struct {
	Slug          string  `json:"slug" jsonschema:"Slug of an existing artifact"`
	HTML          *string `json:"html,omitempty" jsonschema:"New full HTML document; becomes the next version"`
	Title         *string `json:"title,omitempty" jsonschema:"New title"`
	Public        *bool   `json:"public,omitempty" jsonschema:"true to publish on the public site, false to make it private"`
	Password      *string `json:"password,omitempty" jsonschema:"New password; empty string removes the password"`
	ExpiresInDays *int    `json:"expires_in_days,omitempty" jsonschema:"New lifetime in days from now; 0 removes the expiry"`
	ShareHistory  *bool   `json:"share_history,omitempty" jsonschema:"Whether people it is shared with may also open earlier versions"`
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
	HTML         string `json:"html"`
}

type listIn struct {
	Query string `json:"query,omitempty" jsonschema:"Optional case-insensitive filter on title or slug"`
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

func notFound(err error, slug string) error {
	if errors.Is(err, store.ErrNotFound) {
		return errors.New("no artifact with slug " + slug)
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

// NewServer builds the MCP server. member selects the member tool set.
func NewServer(svc *artifacts.Service, acc *members.Accounts, member bool) *mcp.Server {
	instructions := "folio hosts single-file HTML artifacts and returns links. Artifacts are private by default " +
		"(reachable only on the operator's network). Set public only when the user asks to share an artifact publicly."
	if member {
		instructions = "folio hosts single-file HTML artifacts and returns links. Artifacts you publish are private to " +
			"your account; only you can make one public, on your folio dashboard. You can share a private artifact with an email address."
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "folio", Version: Version}, &mcp.ServerOptions{Instructions: instructions})
	publicDesc := "Publish a new self-contained HTML artifact and get its link. Private unless public is true; make it public only when the user asks to share it."
	if member {
		publicDesc = "Publish a new self-contained HTML artifact and get its link. It is private; the user can make it public on their dashboard."
	}
	mcp.AddTool(s, &mcp.Tool{Name: "publish_artifact", Description: publicDesc},
		func(ctx context.Context, req *mcp.CallToolRequest, in publishIn) (*mcp.CallToolResult, artifacts.Info, error) {
			info, err := svc.PublishAs(ctx, actorFrom(ctx, req), true, artifacts.PublishInput(in))
			return nil, info, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "update_artifact", Description: "Change one of your artifacts. New html becomes the next version (older versions stay viewable to you)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, artifacts.Info, error) {
			info, err := svc.UpdateAs(ctx, actorFrom(ctx, req), true, in.Slug, artifacts.UpdateInput{
				HTML: in.HTML, Title: in.Title, Public: in.Public, Password: in.Password, ExpiresInDays: in.ExpiresInDays, ShareHistory: in.ShareHistory,
			})
			return nil, info, notFound(err, in.Slug)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "get_artifact", Description: "Read one of your artifacts' metadata and HTML (current or a given version)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
			actor := actorFrom(ctx, req)
			a, err := svc.Store.Get(ctx, in.Slug)
			if err != nil || !actor.CanReadContent(a) {
				return nil, getOut{}, notFound(store.ErrNotFound, in.Slug)
			}
			html, n, err := svc.Store.HTML(ctx, in.Slug, in.Version)
			if err != nil {
				return nil, getOut{}, notFound(err, in.Slug)
			}
			return nil, getOut{Info: svc.InfoOf(a), ShownVersion: n, HTML: string(html)}, nil
		})
	listDesc := "List your artifacts, newest first, optionally filtered by title or slug."
	if !member {
		listDesc = "List artifacts, newest first, optionally filtered by title or slug. Members' artifacts carry an owner handle (metadata only)."
	}
	mcp.AddTool(s, &mcp.Tool{Name: "list_artifacts", Description: listDesc},
		func(ctx context.Context, req *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
			actor := actorFrom(ctx, req)
			owner := store.AllOwners
			if !actor.IsOperator() {
				owner = actor.UserID
			}
			list, err := svc.Store.List(ctx, in.Query, owner)
			if err != nil {
				return nil, listOut{}, err
			}
			out := listOut{Artifacts: make([]artifacts.Info, 0, len(list))}
			for _, a := range list {
				out.Artifacts = append(out.Artifacts, svc.InfoOf(a))
			}
			return nil, out, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "delete_artifact", Description: "Delete one of your artifacts and all its versions permanently."},
		func(ctx context.Context, req *mcp.CallToolRequest, in slugIn) (*mcp.CallToolResult, deleteOut, error) {
			if err := svc.DeleteAs(ctx, actorFrom(ctx, req), false, in.Slug); err != nil {
				return nil, deleteOut{}, notFound(err, in.Slug)
			}
			return nil, deleteOut{Deleted: true}, nil
		})
	if acc.Enabled() {
		mcp.AddTool(s, &mcp.Tool{Name: "share_artifact", Description: "Share one of your private artifacts with an email address. They get one email and sign in with that address to view it."},
			func(ctx context.Context, req *mcp.CallToolRequest, in shareIn) (*mcp.CallToolResult, shareOut, error) {
				if err := acc.Share(ctx, actorFrom(ctx, req), in.Slug, in.Email); err != nil {
					return nil, shareOut{}, notFound(err, in.Slug)
				}
				return nil, shareOut{Shared: true}, nil
			})
		mcp.AddTool(s, &mcp.Tool{Name: "unshare_artifact", Description: "Stop sharing one of your artifacts with an email address."},
			func(ctx context.Context, req *mcp.CallToolRequest, in shareIn) (*mcp.CallToolResult, shareOut, error) {
				if err := acc.Unshare(ctx, actorFrom(ctx, req), in.Slug, in.Email); err != nil {
					return nil, shareOut{}, notFound(err, in.Slug)
				}
				return nil, shareOut{Shared: false}, nil
			})
		mcp.AddTool(s, &mcp.Tool{Name: "list_shares", Description: "List who one of your artifacts is shared with."},
			func(ctx context.Context, req *mcp.CallToolRequest, in slugIn) (*mcp.CallToolResult, sharesOut, error) {
				list, err := acc.Shares(ctx, actorFrom(ctx, req), in.Slug)
				if err != nil {
					return nil, sharesOut{}, notFound(err, in.Slug)
				}
				out := sharesOut{Recipients: []recipient{}}
				for _, e := range list {
					out.Recipients = append(out.Recipients, recipient{Email: e.Email, SharedAt: e.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"), Opened: e.Seen})
				}
				return nil, out, nil
			})
	}
	if !member && acc.Enabled() {
		mcp.AddTool(s, &mcp.Tool{Name: "list_members", Description: "List invited members (friends) with status and storage use. Changes are made on the dashboard."},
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
	h := streamable(NewServer(svc, acc, false), maxBody)
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sum := sha256.Sum256([]byte(got))
		if !ok || subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
			unauthorized(w)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// MemberHandler serves the member MCP, admitting only live member agent tokens.
func MemberHandler(svc *artifacts.Service, acc *members.Accounts, maxBody int64) http.Handler {
	h := streamable(NewServer(svc, acc, true), maxBody)
	verify := func(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		u, err := acc.TokenUser(ctx, token)
		if err != nil {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{UserID: strconv.FormatInt(u.ID, 10), Extra: map[string]any{"actor": members.ActorOf(u)}}, nil
	}
	return auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(h)
}
