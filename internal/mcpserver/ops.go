package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/members"
	"github.com/varomnrg/folio/internal/stats"
	"github.com/varomnrg/folio/internal/store"
)

// Ops are the artifact operations behind both the MCP tools and the HTTP API. They take the actor
// explicitly, so each surface only has to authenticate; permissions live in artifacts and members.
type Ops struct {
	Svc *artifacts.Service
	Acc *members.Accounts
}

// The tool input and output structs, shared with the HTTP API.
type (
	PublishIn  = publishIn
	UpdateIn   = updateIn
	GetIn      = getIn
	GetOut     = getOut
	ListOut    = listOut
	DeleteOut  = deleteOut
	ShareOut   = shareOut
	SharesOut  = sharesOut
	ShareIn    = shareIn
	MembersOut = membersOut
	DataOut    = dataOut
)

// SavedDataHelp tells agents how artifact pages keep data; it is part of the server instructions.
const SavedDataHelp = "Saved data: an HTML artifact's scripts can keep small JSON values on folio with " +
	"window.folio.data: await folio.data.get(key), folio.data.set(key, value), folio.data.delete(key), " +
	"folio.data.all() (an object of every key), and folio.data.canWrite (true for the artifact's owner and " +
	"signed-in people it is shared with; everyone else can only read). There is one shared copy per artifact " +
	"(at most 200 keys, 16 KB per value, 64 KB in total). Use it for checklists, forms or small trackers, and " +
	"read what was entered with get_artifact_data. It is not available in downloaded copies, so pages should " +
	"still work without it (check window.folio)."

// ErrRateLimited means a token exceeded its write limit.
var ErrRateLimited = errors.New("too many writes; at most 60 per minute per token")

// NotFound turns a store miss into the error text agents see.
func NotFound(err error, slug string) error { return notFound(err, slug) }

// Allow charges one write to key, returning ErrRateLimited when over the limit.
func (o Ops) Allow(key string) error {
	if !o.Svc.WriteLimits.Allow(key) {
		return ErrRateLimited
	}
	return nil
}

func (o Ops) Publish(ctx context.Context, actor artifacts.Actor, in PublishIn) (artifacts.Info, error) {
	return o.Svc.PublishAs(ctx, actor, true, artifacts.PublishInput{
		Title: in.Title, HTML: in.HTML, Markdown: in.Markdown, Slug: in.Slug, Public: in.Public,
		Password: in.Password, ExpiresInDays: in.ExpiresInDays, Description: in.Description,
	})
}

// Data returns the saved data of one of actor's artifacts.
func (o Ops) Data(ctx context.Context, actor artifacts.Actor, slug string) (DataOut, error) {
	entries, err := o.Svc.DataFor(ctx, actor, slug)
	if err != nil {
		return DataOut{}, notFound(err, slug)
	}
	out := DataOut{Entries: make([]dataEntry, 0, len(entries))}
	for _, e := range entries {
		var v any
		_ = json.Unmarshal(e.Value, &v)
		out.Entries = append(out.Entries, dataEntry{Key: e.Key, Value: v, UpdatedAt: e.UpdatedAt.UTC().Format(time.RFC3339)})
	}
	return out, nil
}

// ClearData deletes the saved data of one of actor's artifacts.
func (o Ops) ClearData(ctx context.Context, actor artifacts.Actor, slug string) error {
	return notFound(o.Svc.ClearDataFor(ctx, actor, slug), slug)
}

func (o Ops) Update(ctx context.Context, actor artifacts.Actor, in UpdateIn) (artifacts.Info, error) {
	info, err := o.Svc.UpdateAs(ctx, actor, true, in.Slug, artifacts.UpdateInput{
		HTML: in.HTML, Markdown: in.Markdown, Title: in.Title, Public: in.Public, Password: in.Password, ExpiresInDays: in.ExpiresInDays,
		ShareHistory: in.ShareHistory, Description: in.Description,
	})
	return info, notFound(err, in.Slug)
}

func (o Ops) Get(ctx context.Context, actor artifacts.Actor, in GetIn) (GetOut, error) {
	a, err := o.Svc.Store.Get(ctx, in.Slug)
	if err != nil || !actor.CanReadContent(a) {
		return GetOut{}, notFound(store.ErrNotFound, in.Slug)
	}
	doc, src, format, n, err := o.Svc.Document(ctx, a, in.Version)
	if err != nil {
		return GetOut{}, notFound(err, in.Slug)
	}
	out := GetOut{Info: o.Svc.InfoOf(a), ShownVersion: n, HTML: string(doc)}
	if format == store.FormatMarkdown {
		out.Markdown = string(src)
	}
	return out, nil
}

// List returns the actor's artifacts, starred first, with the actor's own stars marked. Agents
// read stars; they never write them (D69).
func (o Ops) List(ctx context.Context, actor artifacts.Actor, query string, starredOnly bool) (ListOut, error) {
	owner := store.AllOwners
	if !actor.IsOperator() {
		owner = actor.UserID
	}
	list, err := o.Svc.Store.List(ctx, query, owner)
	if err != nil {
		return ListOut{}, err
	}
	stars, err := o.Svc.Store.Starred(ctx, actor.UserID)
	if err != nil {
		return ListOut{}, err
	}
	out := ListOut{Artifacts: make([]artifacts.Info, 0, len(list))}
	var rest []artifacts.Info
	for _, a := range list {
		i := o.Svc.InfoOf(a)
		i.Starred = stars[a.Slug]
		switch {
		case i.Starred:
			out.Artifacts = append(out.Artifacts, i)
		case !starredOnly:
			rest = append(rest, i)
		}
	}
	out.Artifacts = append(out.Artifacts, rest...)
	return out, nil
}

func (o Ops) Delete(ctx context.Context, actor artifacts.Actor, slug string) (DeleteOut, error) {
	if err := o.Svc.DeleteAs(ctx, actor, false, slug); err != nil {
		return DeleteOut{}, notFound(err, slug)
	}
	return DeleteOut{Deleted: true}, nil
}

func (o Ops) Share(ctx context.Context, actor artifacts.Actor, slug, email string) (ShareOut, error) {
	if err := o.Acc.Share(ctx, actor, slug, email); err != nil {
		return ShareOut{}, notFound(err, slug)
	}
	return ShareOut{Shared: true}, nil
}

func (o Ops) Unshare(ctx context.Context, actor artifacts.Actor, slug, email string) (ShareOut, error) {
	if err := o.Acc.Unshare(ctx, actor, slug, email); err != nil {
		return ShareOut{}, notFound(err, slug)
	}
	return ShareOut{Shared: false}, nil
}

func (o Ops) Shares(ctx context.Context, actor artifacts.Actor, slug string) (SharesOut, error) {
	list, err := o.Acc.Shares(ctx, actor, slug)
	if err != nil {
		return SharesOut{}, notFound(err, slug)
	}
	out := SharesOut{Recipients: []recipient{}}
	for _, e := range list {
		out.Recipients = append(out.Recipients, recipient{Email: e.Email, SharedAt: e.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"), Opened: e.Seen})
	}
	return out, nil
}

// StatsOut is 30 days of view counts for one artifact.
type StatsOut = stats.Report

// Stats returns slug's view counts: the owner's own, and for the operator also members' artifacts
// (counts only; never content). Anyone else gets not-found.
func (o Ops) Stats(ctx context.Context, actor artifacts.Actor, slug string) (StatsOut, error) {
	if _, err := o.Svc.GetFor(ctx, actor, slug); err != nil {
		return StatsOut{}, notFound(err, slug)
	}
	return stats.For(o.Svc.Store).Report(ctx, slug)
}
