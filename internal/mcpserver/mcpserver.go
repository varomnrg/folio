// Package mcpserver exposes artifact operations as MCP tools over streamable HTTP.
package mcpserver

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/varomnrg/folio/internal/artifacts"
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

func notFound(err error, slug string) error {
	if errors.Is(err, store.ErrNotFound) {
		return errors.New("no artifact with slug " + slug)
	}
	return err
}

// NewServer builds the MCP server with folio's five tools.
func NewServer(svc *artifacts.Service) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "folio", Version: Version}, &mcp.ServerOptions{
		Instructions: "folio hosts single-file HTML artifacts and returns links. Artifacts are private by default " +
			"(reachable only on the operator's network). Set public only when the user asks to share an artifact publicly.",
	})
	mcp.AddTool(s, &mcp.Tool{Name: "publish_artifact", Description: "Publish a new self-contained HTML artifact and get its link. Private unless public is true; " +
		"make it public only when the user asks to share it."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in publishIn) (*mcp.CallToolResult, artifacts.Info, error) {
			info, err := svc.Publish(ctx, artifacts.PublishInput(in))
			return nil, info, err
		})
	mcp.AddTool(s, &mcp.Tool{Name: "update_artifact", Description: "Change an existing artifact. New html becomes the next version (older versions stay viewable privately)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in updateIn) (*mcp.CallToolResult, artifacts.Info, error) {
			info, err := svc.Update(ctx, in.Slug, artifacts.UpdateInput{
				HTML: in.HTML, Title: in.Title, Public: in.Public, Password: in.Password, ExpiresInDays: in.ExpiresInDays,
			})
			return nil, info, notFound(err, in.Slug)
		})
	mcp.AddTool(s, &mcp.Tool{Name: "get_artifact", Description: "Read an artifact's metadata and HTML (current or a given version)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in getIn) (*mcp.CallToolResult, getOut, error) {
			a, err := svc.Store.Get(ctx, in.Slug)
			if err != nil {
				return nil, getOut{}, notFound(err, in.Slug)
			}
			html, n, err := svc.Store.HTML(ctx, in.Slug, in.Version)
			if err != nil {
				return nil, getOut{}, notFound(err, in.Slug)
			}
			return nil, getOut{Info: svc.InfoOf(a), ShownVersion: n, HTML: string(html)}, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "list_artifacts", Description: "List artifacts, newest first, optionally filtered by title or slug."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in listIn) (*mcp.CallToolResult, listOut, error) {
			list, err := svc.Store.List(ctx, in.Query)
			if err != nil {
				return nil, listOut{}, err
			}
			out := listOut{Artifacts: make([]artifacts.Info, 0, len(list))}
			for _, a := range list {
				out.Artifacts = append(out.Artifacts, svc.InfoOf(a))
			}
			return nil, out, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "delete_artifact", Description: "Delete an artifact and all its versions permanently."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in slugIn) (*mcp.CallToolResult, deleteOut, error) {
			if err := svc.Store.Delete(ctx, in.Slug); err != nil {
				return nil, deleteOut{}, notFound(err, in.Slug)
			}
			return nil, deleteOut{Deleted: true}, nil
		})
	return s
}

// Handler serves MCP at any path, admitting only requests bearing token.
func Handler(svc *artifacts.Service, token string, maxBody int64) http.Handler {
	server := NewServer(svc)
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{
		Stateless:    true,
		JSONResponse: true,
		// The bearer token is the boundary; folio normally sits behind a reverse proxy whose Host
		// header is not localhost.
		DisableLocalhostProtection: true,
		MaxRequestBodyBytes:        maxBody,
	})
	want := sha256.Sum256([]byte(token))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		sum := sha256.Sum256([]byte(got))
		if !ok || subtle.ConstantTimeCompare(sum[:], want[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="folio"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}
