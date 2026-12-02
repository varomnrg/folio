package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// User is a member (invited user) or a share recipient.
type User struct {
	ID           int64
	Email        string
	Handle       string
	Kind         string // "member" or "recipient"
	Status       string // "invited", "active" or "disabled"
	QuotaBytes   int64
	SessionEpoch int64
	Notify       string // "email" or "app"
	CreatedAt    time.Time
	LastLoginAt  time.Time
}

// Member reports whether u is an invited user (as opposed to a share recipient).
func (u User) Member() bool { return u.Kind == "member" }

// ErrExists means a unique value (email, handle, token name) is taken.
var ErrExists = errors.New("already exists")

const userColumns = "id, email, coalesce(handle, ''), kind, status, quota_bytes, session_epoch, notify, created_at, coalesce(last_login_at, 0)"

// joinedUserColumns is userColumns for a users table aliased u.
const joinedUserColumns = "u.id, u.email, coalesce(u.handle, ''), u.kind, u.status, u.quota_bytes, u.session_epoch, u.notify, u.created_at, coalesce(u.last_login_at, 0)"

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	var created, login int64
	err := row.Scan(&u.ID, &u.Email, &u.Handle, &u.Kind, &u.Status, &u.QuotaBytes, &u.SessionEpoch, &u.Notify, &created, &login)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	u.CreatedAt = time.Unix(created, 0)
	if login != 0 {
		u.LastLoginAt = time.Unix(login, 0)
	}
	return u, nil
}

// NormalizeEmail lower-cases and trims an address.
func NormalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// UserByID returns one user.
func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ?", id))
}

// UserByEmail returns the user with that address.
func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE email = ?", NormalizeEmail(email)))
}

// UserByHandle returns the member with that handle.
func (s *Store) UserByHandle(ctx context.Context, handle string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE handle = ?", handle))
}

// Members lists every member, newest first.
func (s *Store) Members(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+userColumns+" FROM users WHERE kind = 'member' ORDER BY created_at DESC, id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Invite creates an invited member, or turns an existing recipient with that address into one.
func (s *Store) Invite(ctx context.Context, email, handle string, quota int64) (User, error) {
	email = NormalizeEmail(email)
	if _, err := s.UserByHandle(ctx, handle); err == nil {
		return User{}, ErrExists
	}
	u, err := s.UserByEmail(ctx, email)
	switch {
	case err == nil && u.Kind == "recipient":
		_, err = s.db.ExecContext(ctx, "UPDATE users SET kind = 'member', status = 'invited', handle = ?, quota_bytes = ? WHERE id = ?", handle, quota, u.ID)
	case err == nil:
		return User{}, ErrExists
	case errors.Is(err, ErrNotFound):
		_, err = s.db.ExecContext(ctx, `INSERT INTO users(email, handle, kind, status, quota_bytes, created_at)
			VALUES (?, ?, 'member', 'invited', ?, ?)`, email, handle, quota, s.now().Unix())
	}
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return User{}, ErrExists
		}
		return User{}, err
	}
	return s.UserByEmail(ctx, email)
}

// EnsureRecipient returns the user with email, creating a recipient when there is none.
func (s *Store) EnsureRecipient(ctx context.Context, email string) (User, error) {
	email = NormalizeEmail(email)
	u, err := s.UserByEmail(ctx, email)
	if !errors.Is(err, ErrNotFound) {
		return u, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO users(email, kind, status, created_at) VALUES (?, 'recipient', 'active', ?)
		ON CONFLICT(email) DO NOTHING`, email, s.now().Unix()); err != nil {
		return User{}, err
	}
	return s.UserByEmail(ctx, email)
}

// SetUserStatus sets status; leaving "active" ends every session.
func (s *Store) SetUserStatus(ctx context.Context, id int64, status string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE users SET status = ?, session_epoch = session_epoch + (? != 'active') WHERE id = ?", status, status, id)
	return err
}

// SetQuota changes a member's quota.
func (s *Store) SetQuota(ctx context.Context, id, quota int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE users SET quota_bytes = ? WHERE id = ?", quota, id)
	return err
}

// SetNotify sets a user's notice preference ("email" or "app").
func (s *Store) SetNotify(ctx context.Context, id int64, notify string) error {
	_, err := s.db.ExecContext(ctx, "UPDATE users SET notify = ? WHERE id = ?", notify, id)
	return err
}

// BumpEpoch ends every session of a user.
func (s *Store) BumpEpoch(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE users SET session_epoch = session_epoch + 1 WHERE id = ?", id)
	return err
}

// DeleteUser removes a user and, by cascade, their artifacts, versions, tokens, sessions and shares.
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	if _, err := s.db.ExecContext(ctx, "DELETE FROM users WHERE id = ?", id); err != nil {
		return err
	}
	if id == 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM stars WHERE user_id = ?", id)
	return err
}

func hashSecret(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

// AddAuthToken stores a one-time link token. When replace is set, the user's earlier tokens with
// the same purpose stop working.
func (s *Store) AddAuthToken(ctx context.Context, secret string, userID int64, purpose, data string, ttl time.Duration, replace bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := s.now()
	if _, err := tx.ExecContext(ctx, "DELETE FROM auth_tokens WHERE expires_at < ?", now.Unix()); err != nil {
		return err
	}
	if replace {
		if _, err := tx.ExecContext(ctx, "DELETE FROM auth_tokens WHERE user_id = ? AND purpose = ?", userID, purpose); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO auth_tokens(hash, user_id, purpose, data, expires_at) VALUES (?, ?, ?, ?, ?)",
		hashSecret(secret), userID, purpose, data, now.Add(ttl).Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// PeekAuthToken returns the user and data of a live token without consuming it.
func (s *Store) PeekAuthToken(ctx context.Context, secret, purpose string) (int64, string, error) {
	var id int64
	var data string
	err := s.db.QueryRowContext(ctx, "SELECT user_id, data FROM auth_tokens WHERE hash = ? AND purpose = ? AND expires_at > ?",
		hashSecret(secret), purpose, s.now().Unix()).Scan(&id, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", ErrNotFound
	}
	return id, data, err
}

// ConsumeAuthToken deletes a live token and returns its user and data. A token works once.
func (s *Store) ConsumeAuthToken(ctx context.Context, secret, purpose string) (int64, string, error) {
	var id int64
	var data string
	err := s.db.QueryRowContext(ctx, "DELETE FROM auth_tokens WHERE hash = ? AND purpose = ? AND expires_at > ? RETURNING user_id, data",
		hashSecret(secret), purpose, s.now().Unix()).Scan(&id, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", ErrNotFound
	}
	return id, data, err
}

// DeleteAuthTokens removes a user's tokens of one purpose (cancelled invite).
func (s *Store) DeleteAuthTokens(ctx context.Context, userID int64, purpose string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM auth_tokens WHERE user_id = ? AND purpose = ?", userID, purpose)
	return err
}

// CreateSession stores a session for an active user and records the sign-in.
func (s *Store) CreateSession(ctx context.Context, secret string, u User, ttl time.Duration) error {
	now := s.now()
	if _, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at < ?", now.Unix()); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO sessions(hash, user_id, epoch, expires_at) VALUES (?, ?, ?, ?)",
		hashSecret(secret), u.ID, u.SessionEpoch, now.Add(ttl).Unix()); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "UPDATE users SET last_login_at = ? WHERE id = ?", now.Unix(), u.ID)
	return err
}

// SessionUser returns the active user of a live session and slides its expiry to now+ttl.
func (s *Store) SessionUser(ctx context.Context, secret string, ttl time.Duration) (User, error) {
	now := s.now()
	h := hashSecret(secret)
	u, err := scanUser(s.db.QueryRowContext(ctx, "SELECT "+joinedUserColumns+` FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.hash = ? AND s.expires_at > ? AND s.epoch = u.session_epoch AND u.status = 'active'`, h, now.Unix()))
	if err != nil {
		return User{}, err
	}
	_, err = s.db.ExecContext(ctx, "UPDATE sessions SET expires_at = ? WHERE hash = ?", now.Add(ttl).Unix(), h)
	return u, err
}

// DeleteSession ends one session.
func (s *Store) DeleteSession(ctx context.Context, secret string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE hash = ?", hashSecret(secret))
	return err
}

// APIToken is a member's agent token (the secret itself is never stored).
type APIToken struct {
	ID         int64
	Name       string
	CreatedAt  time.Time
	LastUsedAt time.Time
	ExpiresAt  time.Time
}

// Expired reports whether t's expiry has passed.
func (t APIToken) Expired(now time.Time) bool {
	return !t.ExpiresAt.IsZero() && !now.Before(t.ExpiresAt)
}

// MaxAPITokens is the per-member token limit.
const MaxAPITokens = 10

// ErrTooMany means the member already has MaxAPITokens tokens.
var ErrTooMany = errors.New("too many tokens")

// AddAPIToken stores a new named token.
func (s *Store) AddAPIToken(ctx context.Context, userID int64, name, secret string, expires time.Time) error {
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM api_tokens WHERE user_id = ?", userID).Scan(&n); err != nil {
		return err
	}
	if n >= MaxAPITokens {
		return ErrTooMany
	}
	_, err := s.db.ExecContext(ctx, "INSERT INTO api_tokens(user_id, name, hash, created_at, expires_at) VALUES (?, ?, ?, ?, ?)",
		userID, name, hashSecret(secret), s.now().Unix(), nullTime(expires))
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrExists
	}
	return err
}

// RegenerateAPIToken replaces a token's secret; the old one stops working at once.
func (s *Store) RegenerateAPIToken(ctx context.Context, userID, id int64, secret string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE api_tokens SET hash = ?, last_used_at = NULL WHERE id = ? AND user_id = ?", hashSecret(secret), id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeAPIToken deletes a token.
func (s *Store) RevokeAPIToken(ctx context.Context, userID, id int64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM api_tokens WHERE id = ? AND user_id = ?", id, userID)
	return err
}

// APITokens lists a member's tokens.
func (s *Store) APITokens(ctx context.Context, userID int64) ([]APIToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, created_at, coalesce(last_used_at, 0), coalesce(expires_at, 0)
		FROM api_tokens WHERE user_id = ? ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APIToken
	for rows.Next() {
		var t APIToken
		var c, l, e int64
		if err := rows.Scan(&t.ID, &t.Name, &c, &l, &e); err != nil {
			return nil, err
		}
		t.CreatedAt = time.Unix(c, 0)
		if l != 0 {
			t.LastUsedAt = time.Unix(l, 0)
		}
		if e != 0 {
			t.ExpiresAt = time.Unix(e, 0)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// APITokenUser returns the active member owning a live token and records its use (at most once a minute).
func (s *Store) APITokenUser(ctx context.Context, secret string) (User, error) {
	now := s.now().Unix()
	h := hashSecret(secret)
	u, err := scanUser(s.db.QueryRowContext(ctx, "SELECT "+joinedUserColumns+` FROM api_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.hash = ? AND (t.expires_at IS NULL OR t.expires_at > ?) AND u.status = 'active' AND u.kind = 'member'`, h, now))
	if err != nil {
		return User{}, err
	}
	_, err = s.db.ExecContext(ctx, "UPDATE api_tokens SET last_used_at = ? WHERE hash = ? AND coalesce(last_used_at, 0) < ?", now, h, now-60)
	return u, err
}
