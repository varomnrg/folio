package mcpserver

import (
	"context"
	"errors"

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
)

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
	return o.Svc.PublishAs(ctx, actor, true, artifacts.PublishInput(in))
}

func (o Ops) Update(ctx context.Context, actor artifacts.Actor, in UpdateIn) (artifacts.Info, error) {
	info, err := o.Svc.UpdateAs(ctx, actor, true, in.Slug, artifacts.UpdateInput{
		HTML: in.HTML, Title: in.Title, Public: in.Public, Password: in.Password, ExpiresInDays: in.ExpiresInDays,
		ShareHistory: in.ShareHistory, Description: in.Description,
	})
	return info, notFound(err, in.Slug)
}

func (o Ops) Get(ctx context.Context, actor artifacts.Actor, in GetIn) (GetOut, error) {
	a, err := o.Svc.Store.Get(ctx, in.Slug)
	if err != nil || !actor.CanReadContent(a) {
		return GetOut{}, notFound(store.ErrNotFound, in.Slug)
	}
	html, n, err := o.Svc.Store.HTML(ctx, in.Slug, in.Version)
	if err != nil {
		return GetOut{}, notFound(err, in.Slug)
	}
	return GetOut{Info: o.Svc.InfoOf(a), ShownVersion: n, HTML: string(html)}, nil
}

func (o Ops) List(ctx context.Context, actor artifacts.Actor, query string) (ListOut, error) {
	owner := store.AllOwners
	if !actor.IsOperator() {
		owner = actor.UserID
	}
	list, err := o.Svc.Store.List(ctx, query, owner)
	if err != nil {
		return ListOut{}, err
	}
	out := ListOut{Artifacts: make([]artifacts.Info, 0, len(list))}
	for _, a := range list {
		out.Artifacts = append(out.Artifacts, o.Svc.InfoOf(a))
	}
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
