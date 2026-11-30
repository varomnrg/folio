package members

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/mail"
	"github.com/varomnrg/folio/internal/store"
)

// Share shares a private artifact the actor owns with an email address. It always reports success
// to the caller in the same way; whether a notice is emailed (first share, preferences, blocks,
// suppression, limits) is never revealed.
func (a *Accounts) Share(ctx context.Context, actor artifacts.Actor, slug, email string) error {
	if !a.Enabled() {
		return ErrDisabled
	}
	art, err := a.Store.Get(ctx, slug)
	if err != nil {
		return err
	}
	if !actor.Owns(art) {
		return artifacts.ErrNotOwner
	}
	if art.Public {
		return ErrSharePublic
	}
	email, ok := ValidEmail(email)
	if !ok {
		return ErrBadEmail
	}
	if actor.IsOperator() && a.OperatorEmail != "" && email == store.NormalizeEmail(a.OperatorEmail) {
		return ErrShareSelf
	}
	if !actor.IsOperator() {
		self, err := a.Store.UserByID(ctx, actor.UserID)
		if err != nil {
			return err
		}
		if self.Email == email {
			return ErrShareSelf
		}
	}
	r, err := a.Store.EnsureRecipient(ctx, email)
	if err != nil {
		return err
	}
	isNew, err := a.Store.AddShare(ctx, slug, r.ID, actor.UserID)
	if err != nil || !isNew {
		return err
	}
	a.notify(ctx, actor, art, r)
	return nil
}

func (a *Accounts) notify(ctx context.Context, actor artifacts.Actor, art store.Artifact, r store.User) {
	key := store.SenderKey(actor.UserID)
	if r.Notify != "email" || r.Status == "disabled" {
		return
	}
	if blocked, err := a.Store.Blocked(ctx, r.ID, key); err != nil || blocked {
		return
	}
	if sup, err := a.Store.Suppressed(ctx, r.Email); err != nil || sup {
		return
	}
	sender := a.operatorName()
	if !actor.IsOperator() {
		sender = actor.Handle
	}
	stopSender, stopAll := Secret(), Secret()
	if err := a.Store.AddAuthToken(ctx, stopSender, r.ID, "stop", key, StopTTL, false); err != nil {
		a.Log.Error("stop token", "err", err)
		return
	}
	if err := a.Store.AddAuthToken(ctx, stopAll, r.ID, "stop", "*", StopTTL, false); err != nil {
		a.Log.Error("stop token", "err", err)
		return
	}
	public := a.PublicBase + "/a/" + art.Slug + "/"
	// Titles go into a header: fold any line breaks or control characters to spaces.
	art.Title = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, art.Title)
	var text strings.Builder
	text.WriteString(sender + " shared \"" + art.Title + "\" with you on folio.\n\n")
	lead := sender + " shared “" + art.Title + "” with you on folio."
	link, button := public, "Open"
	if a.OperatorEmail != "" && r.Email == store.NormalizeEmail(a.OperatorEmail) && a.PrivateBase != "" {
		private := a.PrivateBase + "/a/" + art.Slug + "/"
		text.WriteString("Open (no sign-in, on your private network):\n" + private + "\n\nOpen from anywhere (sign in with your email):\n" + public + "\n\n")
		link = private
		lead += " Open from anywhere (sign in with your email): " + public
	} else {
		text.WriteString("Open it (you will be asked to sign in with this email address):\n" + public + "\n\n")
	}
	stop1 := a.PublicBase + "/stop/" + stopSender
	stop2 := a.PublicBase + "/stop/" + stopAll
	text.WriteString("Stop emails from " + sender + ": " + stop1 + "\nStop all emails from folio: " + stop2 + "\n\n" + Disclosure + "\n")
	a.send(ctx, "share", mail.Message{
		To: r.Email, Subject: sender + " shared \"" + art.Title + "\" with you", Text: text.String(),
		HTML: htmlBody(lead, link, button, "Stop emails from "+sender+": "+stop1+" · Stop all emails from folio: "+stop2, Disclosure),
	}, mail.Check{Key: key, Max: a.Limiter.SharePerSenderDay, Window: 24 * time.Hour})
}

// Unshare revokes a share by recipient email.
func (a *Accounts) Unshare(ctx context.Context, actor artifacts.Actor, slug, email string) error {
	art, err := a.Store.Get(ctx, slug)
	if err != nil {
		return err
	}
	if !actor.Owns(art) {
		return artifacts.ErrNotOwner
	}
	r, err := a.Store.UserByEmail(ctx, email)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return a.Store.RemoveShare(ctx, slug, r.ID)
}

// Shares lists an owned artifact's recipients.
func (a *Accounts) Shares(ctx context.Context, actor artifacts.Actor, slug string) ([]store.ShareEntry, error) {
	art, err := a.Store.Get(ctx, slug)
	if err != nil {
		return nil, err
	}
	if !actor.Owns(art) {
		return nil, artifacts.ErrNotOwner
	}
	return a.Store.SharesOf(ctx, slug)
}

// SharedWithOperator lists artifacts shared with the configured operator email.
func (a *Accounts) SharedWithOperator(ctx context.Context) ([]store.Shared, error) {
	if !a.Enabled() || a.OperatorEmail == "" {
		return nil, nil
	}
	u, err := a.Store.UserByEmail(ctx, a.OperatorEmail)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return a.Store.SharedWith(ctx, u.ID)
}

// OperatorUser returns the user record for the operator email, if any.
func (a *Accounts) OperatorUser(ctx context.Context) (store.User, bool) {
	if !a.Enabled() || a.OperatorEmail == "" {
		return store.User{}, false
	}
	u, err := a.Store.UserByEmail(ctx, a.OperatorEmail)
	return u, err == nil
}

// CanView reports whether user (0 = nobody signed in) may view art's current version on the public
// site, and versions when history is true. Owners see everything; share recipients the current
// version, and versions only when the owner allows it.
func (a *Accounts) CanView(ctx context.Context, u store.User, art store.Artifact, history bool) bool {
	if !art.OwnerActive {
		return false
	}
	if u.ID != 0 && art.OwnerID == u.ID {
		return true
	}
	if u.ID == 0 {
		return false
	}
	ok, err := a.Store.HasShare(ctx, art.Slug, u.ID)
	if err != nil || !ok {
		return false
	}
	return !history || art.ShareHistory
}

// Stop applies a Stop emails link: it blocks notices from the link's sender (or everyone).
func (a *Accounts) Stop(ctx context.Context, secret string) error {
	id, key, err := a.Store.ConsumeAuthToken(ctx, secret, "stop")
	if err != nil {
		return err
	}
	return a.Store.Block(ctx, id, key)
}

// PeekStop reports whether a Stop emails link is live and whether it blocks everyone.
func (a *Accounts) PeekStop(ctx context.Context, secret string) (all bool, err error) {
	_, key, err := a.Store.PeekAuthToken(ctx, secret, "stop")
	return key == "*", err
}

// SenderLabel names a block's sender key for the settings page.
func (a *Accounts) SenderLabel(ctx context.Context, key string) string {
	switch {
	case key == "*":
		return "Everyone"
	case key == "operator":
		return a.operatorName()
	case strings.HasPrefix(key, "user:"):
		id, _ := strconv.ParseInt(strings.TrimPrefix(key, "user:"), 10, 64)
		if u, err := a.Store.UserByID(ctx, id); err == nil && u.Handle != "" {
			return u.Handle
		}
	}
	return "A former member"
}
