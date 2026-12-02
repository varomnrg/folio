package store

import "context"

// Stars are personal: userID 0 is the operator. Callers check that the user may see the artifact
// before starring, and every list re-checks access, so a stale star never reveals anything.

// Star marks slug as starred by userID. When clearExpiry is set (the owner starring their own
// artifact), the artifact's expiry is removed in the same transaction: "starring keeps it".
func (s *Store) Star(ctx context.Context, userID int64, slug string, clearExpiry bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "INSERT INTO stars(user_id, slug, created_at) SELECT ?, slug, ? FROM artifacts WHERE slug = ? ON CONFLICT DO NOTHING",
		userID, s.now().Unix(), slug)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM artifacts WHERE slug = ?", slug).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return ErrNotFound
		}
	}
	if clearExpiry {
		if _, err := tx.ExecContext(ctx, "UPDATE artifacts SET expires_at = NULL WHERE slug = ?", slug); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Unstar removes a star; it never restores an expiry.
func (s *Store) Unstar(ctx context.Context, userID int64, slug string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM stars WHERE user_id = ? AND slug = ?", userID, slug)
	return err
}

// Starred returns the set of slugs userID starred.
func (s *Store) Starred(ctx context.Context, userID int64) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT slug FROM stars WHERE user_id = ?", userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, err
		}
		out[slug] = true
	}
	return out, rows.Err()
}

// IsStarred reports whether userID starred slug.
func (s *Store) IsStarred(ctx context.Context, userID int64, slug string) bool {
	var n int
	_ = s.db.QueryRowContext(ctx, "SELECT count(*) FROM stars WHERE user_id = ? AND slug = ?", userID, slug).Scan(&n)
	return n > 0
}
