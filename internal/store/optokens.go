package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// The operator's dashboard tokens mirror members' api_tokens in a separate table, so a token's
// site is decided by where it is stored: operator tokens never authenticate on the public site.

// AddOperatorToken stores a new named operator token.
func (s *Store) AddOperatorToken(ctx context.Context, name, secret string, expires time.Time) error {
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM operator_tokens").Scan(&n); err != nil {
		return err
	}
	if n >= MaxAPITokens {
		return ErrTooMany
	}
	_, err := s.db.ExecContext(ctx, "INSERT INTO operator_tokens(name, hash, created_at, expires_at) VALUES (?, ?, ?, ?)",
		name, hashSecret(secret), s.now().Unix(), nullTime(expires))
	if err != nil && strings.Contains(err.Error(), "UNIQUE") {
		return ErrExists
	}
	return err
}

// RegenerateOperatorToken replaces a token's secret; the old one stops working at once.
func (s *Store) RegenerateOperatorToken(ctx context.Context, id int64, secret string) error {
	res, err := s.db.ExecContext(ctx, "UPDATE operator_tokens SET hash = ?, last_used_at = NULL WHERE id = ?", hashSecret(secret), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeOperatorToken deletes a token.
func (s *Store) RevokeOperatorToken(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM operator_tokens WHERE id = ?", id)
	return err
}

// OperatorTokens lists the operator's dashboard tokens.
func (s *Store) OperatorTokens(ctx context.Context) ([]APIToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, created_at, coalesce(last_used_at, 0), coalesce(expires_at, 0)
		FROM operator_tokens ORDER BY created_at, id`)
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

// OperatorTokenValid reports whether secret is a live operator token, recording its use (at most
// once a minute).
func (s *Store) OperatorTokenValid(ctx context.Context, secret string) bool {
	now := s.now().Unix()
	h := hashSecret(secret)
	var id int64
	err := s.db.QueryRowContext(ctx, "SELECT id FROM operator_tokens WHERE hash = ? AND (expires_at IS NULL OR expires_at > ?)", h, now).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) || err != nil {
		return false
	}
	_, _ = s.db.ExecContext(ctx, "UPDATE operator_tokens SET last_used_at = ? WHERE id = ? AND coalesce(last_used_at, 0) < ?", now, id, now-60)
	return true
}
