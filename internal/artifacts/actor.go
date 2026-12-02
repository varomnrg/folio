package artifacts

import (
	"context"
	"errors"
	"fmt"

	"github.com/varomnrg/folio/internal/store"
)

// Actor is who performs an operation: the operator (ID 0) or a member.
type Actor struct {
	UserID int64
	Handle string
	Quota  int64
}

// Operator is the operator actor.
var Operator = Actor{}

// IsOperator reports whether a is the operator.
func (a Actor) IsOperator() bool { return a.UserID == 0 }

// Errors returned by actor-scoped operations.
var (
	// ErrNotOwner is reported as not-found to callers so existence is not revealed.
	ErrNotOwner = store.ErrNotFound
	// ErrPublicNeedsPerson means a member's agent tried to make an artifact public.
	ErrPublicNeedsPerson = errors.New("only you can make an artifact public, on your folio dashboard")
	// ErrLocked means the operator made the artifact private.
	ErrLocked = errors.New("the operator made this artifact private; it cannot be made public")
	// ErrOperatorReadOnly means the operator tried to change a member's artifact through a tool.
	ErrOperatorReadOnly = errors.New("members' artifacts can only be changed from the dashboard")
)

// QuotaError describes a refused write.
type QuotaError struct{ Used, Quota int64 }

func (e QuotaError) Error() string {
	return fmt.Sprintf("storage quota exceeded: %d of %d bytes used", e.Used, e.Quota)
}

// Owns reports whether actor owns art.
func (a Actor) Owns(art store.Artifact) bool { return art.OwnerID == a.UserID }

// CanReadContent reports whether actor may read art's content and versions through operator or
// member surfaces. The operator never reads members' private artifacts (only public ones).
func (a Actor) CanReadContent(art store.Artifact) bool {
	if a.Owns(art) {
		return true
	}
	return a.IsOperator() && art.Public && art.OwnerActive
}

// GetFor returns art if actor may see its metadata: the operator sees everything, members only their own.
func (s *Service) GetFor(ctx context.Context, actor Actor, slug string) (store.Artifact, error) {
	art, err := s.Store.Get(ctx, slug)
	if err != nil {
		return art, err
	}
	if !actor.IsOperator() && !actor.Owns(art) {
		return store.Artifact{}, ErrNotOwner
	}
	return art, nil
}

func (s *Service) quotaErr(ctx context.Context, actor Actor, err error) error {
	if !errors.Is(err, store.ErrQuota) {
		return err
	}
	used, _ := s.Store.Usage(ctx, actor.UserID)
	return QuotaError{Used: used, Quota: actor.Quota}
}

// PublishAs creates an artifact owned by actor. viaAgent marks a member's tool call.
func (s *Service) PublishAs(ctx context.Context, actor Actor, viaAgent bool, in PublishInput) (Info, error) {
	if in.Public && viaAgent && !actor.IsOperator() {
		return Info{}, ErrPublicNeedsPerson
	}
	info, err := s.publish(ctx, in, actor.UserID, actor.Quota)
	return info, s.quotaErr(ctx, actor, err)
}

// UpdateAs changes an artifact actor owns. The operator may only change members' artifacts
// through the dashboard (dashboard=true), and then only visibility, lock and deletion.
func (s *Service) UpdateAs(ctx context.Context, actor Actor, viaAgent bool, slug string, in UpdateInput) (Info, error) {
	art, err := s.Store.Get(ctx, slug)
	if err != nil {
		return Info{}, err
	}
	if !actor.Owns(art) {
		if !actor.IsOperator() {
			return Info{}, ErrNotOwner
		}
		return Info{}, ErrOperatorReadOnly
	}
	if in.Public != nil && *in.Public {
		if viaAgent && !actor.IsOperator() {
			return Info{}, ErrPublicNeedsPerson
		}
		if art.OperatorLocked {
			return Info{}, ErrLocked
		}
	}
	in.quota = actor.Quota
	info, err := s.Update(ctx, slug, in)
	return info, s.quotaErr(ctx, actor, err)
}

// OperatorModerate makes a member's artifact private and locked (lock=true) or releases the lock.
func (s *Service) OperatorModerate(ctx context.Context, slug string, lock bool) error {
	f := false
	in := store.UpdateInput{Locked: &lock}
	if lock {
		in.Public = &f
	}
	_, err := s.Store.Update(ctx, slug, in)
	return err
}

// DataFor returns the saved data of an artifact actor owns. Saved data is content that only the
// owner manages: the operator never gets a member's, even of a public artifact (D29).
func (s *Service) DataFor(ctx context.Context, actor Actor, slug string) ([]store.DataEntry, error) {
	art, err := s.Store.Get(ctx, slug)
	if err != nil {
		return nil, err
	}
	if !actor.Owns(art) {
		return nil, ErrNotOwner
	}
	return s.Store.Data(ctx, slug)
}

// ClearDataFor deletes all saved data of an artifact actor owns.
func (s *Service) ClearDataFor(ctx context.Context, actor Actor, slug string) error {
	art, err := s.Store.Get(ctx, slug)
	if err != nil {
		return err
	}
	if !actor.Owns(art) {
		return ErrNotOwner
	}
	return s.Store.ClearData(ctx, slug)
}

// StarFor stars or unstars slug for actor. The operator may star anything on its dashboard; a
// member only their own artifacts and those currently shared with them. Anything else is
// store.ErrNotFound, like an unknown slug. When the owner stars, any expiry is removed (D69:
// starring keeps it); nobody else's star touches expiry.
func (s *Service) StarFor(ctx context.Context, actor Actor, slug string, on bool) (cleared bool, err error) {
	art, err := s.Store.Get(ctx, slug)
	if err != nil {
		return false, err
	}
	if !actor.IsOperator() && !actor.Owns(art) {
		if ok, err := s.Store.HasShare(ctx, slug, actor.UserID); err != nil || !ok {
			return false, store.ErrNotFound
		}
	}
	if !on {
		return false, s.Store.Unstar(ctx, actor.UserID, slug)
	}
	clear := actor.Owns(art) && !art.ExpiresAt.IsZero()
	return clear, s.Store.Star(ctx, actor.UserID, slug, clear)
}

// DeleteAs deletes an artifact actor owns. The operator deletes members' artifacts only via the dashboard.
func (s *Service) DeleteAs(ctx context.Context, actor Actor, dashboard bool, slug string) error {
	art, err := s.Store.Get(ctx, slug)
	if err != nil {
		return err
	}
	if !actor.Owns(art) && !(actor.IsOperator() && dashboard) {
		if actor.IsOperator() {
			return ErrOperatorReadOnly
		}
		return ErrNotOwner
	}
	return s.Store.Delete(ctx, slug)
}
