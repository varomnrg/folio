// Package members handles invited members and share recipients: invites, email sign-in, sessions,
// agent tokens, sharing and the emails they cause. Every email passes the send limits in mail.Limiter.
package members

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"github.com/varomnrg/folio/internal/artifacts"
	"github.com/varomnrg/folio/internal/mail"
	"github.com/varomnrg/folio/internal/store"
)

// Lifetimes.
const (
	InviteTTL  = 7 * 24 * time.Hour
	LoginTTL   = 15 * time.Minute
	SessionTTL = 30 * 24 * time.Hour
	StopTTL    = 365 * 24 * time.Hour
)

// Disclosure is shown to members and recipients (invite, account page, notices).
const Disclosure = "Private artifacts are visible only to you and people you share with. The operator does not view them in folio, " +
	"but they are stored unencrypted on the operator's server and in its backups, and the operator can access them there " +
	"to investigate abuse or a legal request."

// Accounts is the members service.
type Accounts struct {
	Store         *store.Store
	Svc           *artifacts.Service
	Mail          mail.Sender // nil: member features are off
	Limiter       *mail.Limiter
	PublicBase    string
	PrivateBase   string
	OperatorName  string
	OperatorEmail string // shares to this address appear on the operator dashboard
	DefaultQuota  int64
	Log           *slog.Logger
}

// Enabled reports whether members can exist: email works and there is a public site.
func (a *Accounts) Enabled() bool { return a != nil && a.Mail != nil && a.PublicBase != "" }

// Errors shown to the people causing them.
var (
	ErrDisabled     = errors.New("member features need email (SMTP) and a public site to be configured")
	ErrBadHandle    = errors.New("a handle is 2–31 lower-case letters, digits or dashes, starting with a letter or digit")
	ErrBadEmail     = errors.New("enter a valid email address")
	ErrTaken        = errors.New("that email or handle is already in use")
	ErrConfirm      = errors.New("the confirmation did not match your email address")
	ErrShareSelf    = errors.New("you cannot share an artifact with yourself")
	ErrSharePublic  = errors.New("only private artifacts can be shared; public ones already have a link anyone can open")
	ErrBadTokenName = errors.New("a token name is 1–40 characters")
)

var (
	handleRE        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,30}$`)
	emailRE         = regexp.MustCompile(`^[^@\s<>"',;]+@[^@\s<>"',;]+\.[^@\s<>"',;]+$`)
	reservedHandles = map[string]bool{"admin": true, "operator": true, "folio": true, "root": true, "me": true, "system": true}
)

// ValidEmail normalizes an address and reports whether it looks deliverable.
func ValidEmail(s string) (string, bool) {
	e := store.NormalizeEmail(s)
	return e, len(e) <= 254 && emailRE.MatchString(e)
}

// Secret returns a random URL-safe secret.
func Secret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (a *Accounts) operatorName() string {
	if a.OperatorName != "" {
		return a.OperatorName
	}
	return "The operator"
}

// send delivers m if the limits allow it. Refusals and failures are logged without addresses.
func (a *Accounts) send(ctx context.Context, kind string, m mail.Message, checks ...mail.Check) bool {
	ok, err := a.Limiter.Allow(ctx, kind, checks...)
	if err != nil {
		a.Log.Error("mail limit", "kind", kind, "err", err)
		return false
	}
	if !ok {
		a.Log.Warn("mail limit reached", "kind", kind)
		return false
	}
	if err := a.Mail.Send(ctx, m); err != nil {
		a.Log.Error("mail send", "kind", kind, "err", err)
		return false
	}
	return true
}

// MailExhausted reports whether today's global email budget is used up.
func (a *Accounts) MailExhausted(ctx context.Context) bool {
	if !a.Enabled() {
		return false
	}
	ok, err := a.Limiter.GlobalExhausted(ctx)
	return err == nil && ok
}

// ---- Invites (operator) ----

// Invite creates an invited member and emails them. It returns the invite link (for Copy invite link)
// and whether the email was sent.
func (a *Accounts) Invite(ctx context.Context, email, handle string, quota int64) (string, bool, error) {
	if !a.Enabled() {
		return "", false, ErrDisabled
	}
	email, ok := ValidEmail(email)
	if !ok {
		return "", false, ErrBadEmail
	}
	handle = strings.TrimSpace(handle)
	if !handleRE.MatchString(handle) || reservedHandles[handle] {
		return "", false, ErrBadHandle
	}
	if quota <= 0 {
		quota = a.DefaultQuota
	}
	u, err := a.Store.Invite(ctx, email, handle, quota)
	if errors.Is(err, store.ErrExists) {
		return "", false, ErrTaken
	}
	if err != nil {
		return "", false, err
	}
	return a.sendInvite(ctx, u, true)
}

// Resend issues a new invite link (voiding the old one) and emails it; send=false only returns it.
func (a *Accounts) Resend(ctx context.Context, userID int64, send bool) (string, bool, error) {
	u, err := a.Store.UserByID(ctx, userID)
	if err != nil {
		return "", false, err
	}
	if u.Kind != "member" || u.Status != "invited" {
		return "", false, errors.New("this person has already accepted")
	}
	return a.sendInvite(ctx, u, send)
}

func (a *Accounts) sendInvite(ctx context.Context, u store.User, send bool) (string, bool, error) {
	secret := Secret()
	if err := a.Store.AddAuthToken(ctx, secret, u.ID, "invite", "", InviteTTL, true); err != nil {
		return "", false, err
	}
	link := a.PublicBase + "/invite/" + secret
	if !send {
		return link, false, nil
	}
	name := a.operatorName()
	text := fmt.Sprintf("%s invited you to folio, where you and your AI agents can publish HTML pages and share them.\n\n"+
		"Accept the invite (the link works once, for 7 days):\n%s\n\nYour handle is %q.\n\n%s\n\nIf you did not expect this, ignore this email.\n",
		name, link, u.Handle, Disclosure)
	sent := a.send(ctx, "invite", mail.Message{
		To: u.Email, Subject: name + " invited you to folio", Text: text,
		HTML: htmlBody(name+" invited you to folio, where you and your AI agents can publish HTML pages and share them.",
			link, "Accept invite", "The link works once, for 7 days. Your handle is "+u.Handle+".", Disclosure),
	})
	return link, sent, nil
}

// CancelInvite removes an invited member who has not accepted yet.
func (a *Accounts) CancelInvite(ctx context.Context, userID int64) error {
	u, err := a.Store.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if u.Kind != "member" || u.Status != "invited" {
		return errors.New("only a pending invite can be cancelled")
	}
	return a.Store.DeleteUser(ctx, userID)
}

// SetEnabled disables (ending every session and hiding their artifacts) or re-enables a member.
func (a *Accounts) SetEnabled(ctx context.Context, userID int64, enabled bool) error {
	u, err := a.Store.UserByID(ctx, userID)
	if err != nil {
		return err
	}
	if u.Kind != "member" || u.Status == "invited" {
		return errors.New("only an accepted member can be disabled or enabled")
	}
	status := "disabled"
	if enabled {
		status = "active"
	}
	return a.Store.SetUserStatus(ctx, userID, status)
}

// AcceptInvite consumes an invite link, activates the member and returns a new session secret.
func (a *Accounts) AcceptInvite(ctx context.Context, secret string) (store.User, string, error) {
	id, _, err := a.Store.ConsumeAuthToken(ctx, secret, "invite")
	if err != nil {
		return store.User{}, "", err
	}
	u, err := a.Store.UserByID(ctx, id)
	if err != nil {
		return store.User{}, "", err
	}
	if u.Status != "invited" {
		return store.User{}, "", store.ErrNotFound
	}
	if err := a.Store.SetUserStatus(ctx, id, "active"); err != nil {
		return store.User{}, "", err
	}
	return a.startSession(ctx, id)
}

// ---- Sign-in ----

// RequestLogin emails a sign-in link when the address may sign in and the limits allow. The caller
// always shows the same answer.
func (a *Accounts) RequestLogin(ctx context.Context, email, ip string) {
	if !a.Enabled() {
		return
	}
	l := a.Limiter.Limits
	n, err := a.Limiter.Count(ctx, "login-ip", ip, time.Hour)
	if err != nil {
		a.Log.Error("login limit", "err", err)
		return
	}
	if err := a.Limiter.Record(ctx, "login-ip", ip); err != nil {
		a.Log.Error("login limit", "err", err)
		return
	}
	if n >= l.LoginPerIPHour {
		a.Log.Warn("mail limit reached", "kind", "login-ip")
		return
	}
	email, ok := ValidEmail(email)
	if !ok {
		return
	}
	u, err := a.Store.UserByEmail(ctx, email)
	if err != nil || u.Status != "active" {
		return
	}
	secret := Secret()
	if err := a.Store.AddAuthToken(ctx, secret, u.ID, "login", "", LoginTTL, false); err != nil {
		a.Log.Error("login token", "err", err)
		return
	}
	link := a.PublicBase + "/auth/" + secret
	a.send(ctx, "login", mail.Message{
		To: u.Email, Subject: "Sign in to folio",
		Text: "Sign in to folio (the link works once, for 15 minutes):\n" + link + "\n\nIf you did not ask for this, ignore this email.\n",
		HTML: htmlBody("Sign in to folio.", link, "Sign in", "The link works once, for 15 minutes. If you did not ask for this, ignore this email."),
	}, mail.Check{Key: "h:" + u.Email, Max: l.LoginPerAddrHour, Window: time.Hour}, mail.Check{Key: "d:" + u.Email, Max: l.LoginPerAddrDay, Window: 24 * time.Hour})
}

// ConsumeLogin turns a sign-in link into a session.
func (a *Accounts) ConsumeLogin(ctx context.Context, secret string) (store.User, string, error) {
	id, _, err := a.Store.ConsumeAuthToken(ctx, secret, "login")
	if err != nil {
		return store.User{}, "", err
	}
	return a.startSession(ctx, id)
}

func (a *Accounts) startSession(ctx context.Context, id int64) (store.User, string, error) {
	u, err := a.Store.UserByID(ctx, id)
	if err != nil {
		return store.User{}, "", err
	}
	if u.Status != "active" {
		return store.User{}, "", store.ErrNotFound
	}
	// Signing in is a fresh opt-in: clear any earlier "delete my data" suppression.
	if err := a.Store.Unsuppress(ctx, u.Email); err != nil {
		return store.User{}, "", err
	}
	secret := Secret()
	if err := a.Store.CreateSession(ctx, secret, u, SessionTTL); err != nil {
		return store.User{}, "", err
	}
	return u, secret, nil
}

// Session returns the signed-in user of a session secret.
func (a *Accounts) Session(ctx context.Context, secret string) (store.User, error) {
	if !a.Enabled() || secret == "" {
		return store.User{}, store.ErrNotFound
	}
	return a.Store.SessionUser(ctx, secret, SessionTTL)
}

// ---- Account ----

// DeleteAccount deletes a member or recipient and everything they own, after the email confirms.
// A recipient's address is suppressed so later shares never email it.
func (a *Accounts) DeleteAccount(ctx context.Context, u store.User, confirm string) error {
	if store.NormalizeEmail(confirm) != u.Email {
		return ErrConfirm
	}
	if !u.Member() {
		if err := a.Store.Suppress(ctx, u.Email); err != nil {
			return err
		}
	}
	return a.Store.DeleteUser(ctx, u.ID)
}

// ---- Agent tokens ----

// TokenPrefix marks folio agent tokens so leaks are recognisable.
const TokenPrefix = "folio_"

// CreateToken makes a named agent token; days 0 means no expiry. The secret is returned once.
func (a *Accounts) CreateToken(ctx context.Context, u store.User, name string, days int) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 40 {
		return "", ErrBadTokenName
	}
	var exp time.Time
	switch days {
	case 0:
	case 30, 90, 365:
		exp = a.Svc.Now().Add(time.Duration(days) * 24 * time.Hour)
	default:
		return "", errors.New("expiry is 30, 90 or 365 days, or none")
	}
	secret := TokenPrefix + Secret()
	switch err := a.Store.AddAPIToken(ctx, u.ID, name, secret, exp); {
	case errors.Is(err, store.ErrTooMany):
		return "", fmt.Errorf("you can have at most %d tokens; revoke one first", store.MaxAPITokens)
	case errors.Is(err, store.ErrExists):
		return "", errors.New("you already have a token with that name")
	case err != nil:
		return "", err
	}
	return secret, nil
}

// RegenerateToken replaces a token's secret.
func (a *Accounts) RegenerateToken(ctx context.Context, u store.User, id int64) (string, error) {
	secret := TokenPrefix + Secret()
	return secret, a.Store.RegenerateAPIToken(ctx, u.ID, id, secret)
}

// TokenUser returns the active member owning an agent token.
func (a *Accounts) TokenUser(ctx context.Context, secret string) (store.User, error) {
	if !a.Enabled() || !strings.HasPrefix(secret, TokenPrefix) {
		return store.User{}, store.ErrNotFound
	}
	return a.Store.APITokenUser(ctx, secret)
}

// ActorOf returns the artifacts actor for a member.
func ActorOf(u store.User) artifacts.Actor {
	return artifacts.Actor{UserID: u.ID, Handle: u.Handle, Quota: u.QuotaBytes}
}

func htmlBody(lead, link, button, note string, extra ...string) string {
	var b strings.Builder
	b.WriteString(`<div style="font-family:ui-monospace,Menlo,Consolas,monospace;font-size:14px;line-height:1.5;color:#111;max-width:560px">`)
	b.WriteString("<p>" + html.EscapeString(lead) + "</p>")
	b.WriteString(`<p><a href="` + html.EscapeString(link) + `" style="display:inline-block;padding:8px 14px;border-radius:8px;background:#111;color:#fafaf7;text-decoration:none">` +
		html.EscapeString(button) + "</a></p>")
	b.WriteString(`<p style="color:#6f6f6a">` + html.EscapeString(note) + "</p>")
	for _, e := range extra {
		b.WriteString(`<p style="color:#6f6f6a;font-size:12px">` + html.EscapeString(e) + "</p>")
	}
	b.WriteString("</div>")
	return b.String()
}
