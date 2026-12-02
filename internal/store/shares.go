package store

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"strconv"
	"time"
)

// SenderKey names a share's sender for blocks: "operator" or "user:<id>".
func SenderKey(senderID int64) string {
	if senderID == 0 {
		return "operator"
	}
	return "user:" + strconv.FormatInt(senderID, 10)
}

// AddShare shares slug with recipient. It reports whether the share is new.
func (s *Store) AddShare(ctx context.Context, slug string, recipientID, senderID int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO shares(artifact_slug, recipient_id, sender_id, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT DO NOTHING`, slug, recipientID, nullID(senderID), s.now().Unix())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// RemoveShare revokes a share, and the recipient's star on it.
func (s *Store) RemoveShare(ctx context.Context, slug string, recipientID int64) error {
	if _, err := s.db.ExecContext(ctx, "DELETE FROM shares WHERE artifact_slug = ? AND recipient_id = ?", slug, recipientID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, "DELETE FROM stars WHERE slug = ? AND user_id = ? AND user_id <> 0", slug, recipientID)
	return err
}

// ShareEntry is one recipient of an artifact, as its owner sees it.
type ShareEntry struct {
	Email     string
	CreatedAt time.Time
	Seen      bool
}

// SharesOf lists an artifact's recipients.
func (s *Store) SharesOf(ctx context.Context, slug string) ([]ShareEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT u.email, s.created_at, s.seen_at IS NOT NULL FROM shares s JOIN users u ON u.id = s.recipient_id
		WHERE s.artifact_slug = ? ORDER BY s.created_at, u.email`, slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShareEntry
	for rows.Next() {
		var e ShareEntry
		var c int64
		if err := rows.Scan(&e.Email, &c, &e.Seen); err != nil {
			return nil, err
		}
		e.CreatedAt = time.Unix(c, 0)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Shared is an artifact shared with a user, as the recipient sees it.
type Shared struct {
	Artifact
	SenderID int64
	SharedAt time.Time
	Seen     bool
}

// SharedWith lists what is shared with a user and still visible: unexpired, private or public,
// owner active, sender not blocked.
func (s *Store) SharedWith(ctx context.Context, userID int64) ([]Shared, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+columns+`, coalesce(sh.sender_id, 0), sh.created_at, sh.seen_at IS NOT NULL`+from+`
		JOIN shares sh ON sh.artifact_slug = a.slug
		WHERE sh.recipient_id = ? AND (a.owner_id IS NULL OR u.status = 'active')
		AND (a.expires_at IS NULL OR a.expires_at > ?)
		AND NOT EXISTS (SELECT 1 FROM blocks b WHERE b.recipient_id = sh.recipient_id
			AND b.sender_key IN ('*', CASE WHEN sh.sender_id IS NULL THEN 'operator' ELSE 'user:' || sh.sender_id END))
		ORDER BY sh.created_at DESC`, userID, s.now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Shared
	for rows.Next() {
		var x Shared
		var exp, created, updated, shared int64
		a := &x.Artifact
		if err := rows.Scan(&a.Slug, &a.Title, &a.Public, &a.PasswordHash, &a.SessionEpoch, &exp, &a.CurrentVer, &a.SizeBytes, &created, &updated,
			&a.OwnerID, &a.OwnerHandle, &a.OwnerActive, &a.OperatorLocked, &a.ShareHistory, &a.Description, &a.Format, &x.SenderID, &shared, &x.Seen); err != nil {
			return nil, err
		}
		if exp != 0 {
			a.ExpiresAt = time.Unix(exp, 0)
		}
		a.CreatedAt, a.UpdatedAt, x.SharedAt = time.Unix(created, 0), time.Unix(updated, 0), time.Unix(shared, 0)
		out = append(out, x)
	}
	return out, rows.Err()
}

// HasShare reports whether slug is shared with userID by a sender the user has not blocked.
func (s *Store) HasShare(ctx context.Context, slug string, userID int64) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM shares sh WHERE sh.artifact_slug = ? AND sh.recipient_id = ?
		AND NOT EXISTS (SELECT 1 FROM blocks b WHERE b.recipient_id = sh.recipient_id
			AND b.sender_key IN ('*', CASE WHEN sh.sender_id IS NULL THEN 'operator' ELSE 'user:' || sh.sender_id END))`, slug, userID).Scan(&n)
	return n > 0, err
}

// MarkSeen records that a recipient opened a shared artifact.
func (s *Store) MarkSeen(ctx context.Context, slug string, userID int64) error {
	_, err := s.db.ExecContext(ctx, "UPDATE shares SET seen_at = ? WHERE artifact_slug = ? AND recipient_id = ? AND seen_at IS NULL", s.now().Unix(), slug, userID)
	return err
}

// Block stops shares (and their notices) from senderKey ("*" for everyone) to a user.
func (s *Store) Block(ctx context.Context, userID int64, senderKey string) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO blocks(recipient_id, sender_key) VALUES (?, ?) ON CONFLICT DO NOTHING", userID, senderKey)
	return err
}

// Unblock removes a block.
func (s *Store) Unblock(ctx context.Context, userID int64, senderKey string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM blocks WHERE recipient_id = ? AND sender_key = ?", userID, senderKey)
	return err
}

// Blocks lists a user's blocked sender keys.
func (s *Store) Blocks(ctx context.Context, userID int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT sender_key FROM blocks WHERE recipient_id = ? ORDER BY sender_key", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// Blocked reports whether user blocks senderKey (or everyone).
func (s *Store) Blocked(ctx context.Context, userID int64, senderKey string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM blocks WHERE recipient_id = ? AND sender_key IN ('*', ?)", userID, senderKey).Scan(&n)
	return n > 0, err
}

func (s *Store) suppressKey(ctx context.Context) ([]byte, error) {
	var key []byte
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'suppress_key'").Scan(&key)
	if err == nil {
		return key, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	key = make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO settings(key, value) VALUES ('suppress_key', ?) ON CONFLICT DO NOTHING", key)
	if err != nil {
		return nil, err
	}
	return s.suppressKey(ctx)
}

func (s *Store) emailMAC(ctx context.Context, email string) ([]byte, error) {
	key, err := s.suppressKey(ctx)
	if err != nil {
		return nil, err
	}
	m := hmac.New(sha256.New, key)
	m.Write([]byte(NormalizeEmail(email)))
	return m.Sum(nil), nil
}

// Suppress records that an address must not receive share notices.
func (s *Store) Suppress(ctx context.Context, email string) error {
	mac, err := s.emailMAC(ctx, email)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO suppressions(email_hmac, at) VALUES (?, ?) ON CONFLICT DO NOTHING", mac, s.now().Unix())
	return err
}

// Suppressed reports whether an address is suppressed.
func (s *Store) Suppressed(ctx context.Context, email string) (bool, error) {
	mac, err := s.emailMAC(ctx, email)
	if err != nil {
		return false, err
	}
	var n int
	err = s.db.QueryRowContext(ctx, "SELECT count(*) FROM suppressions WHERE email_hmac = ?", mac).Scan(&n)
	return n > 0, err
}

// Unsuppress clears an address's suppression (they signed in again).
func (s *Store) Unsuppress(ctx context.Context, email string) error {
	mac, err := s.emailMAC(ctx, email)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "DELETE FROM suppressions WHERE email_hmac = ?", mac)
	return err
}

// DB exposes the database for packages that keep their own tables (mail limits).
func (s *Store) DB() *sql.DB { return s.db }
