package store

import (
	"context"
	"time"
)

// Day formats t as the UTC calendar day used by the analytics tables.
func Day(t time.Time) string { return t.UTC().Format("2006-01-02") }

// Now returns the store's clock.
func (s *Store) Now() time.Time { return s.now() }

// DayStats is one day's totals for an artifact.
type DayStats struct {
	Day      string `json:"day"`
	Views    int    `json:"views"`
	Visitors int    `json:"visitors"`
	Phone    int    `json:"phone"`
	Desktop  int    `json:"desktop"`
}

// RefStats is the views one referring domain sent in a period.
type RefStats struct {
	Domain string `json:"domain"`
	Views  int    `json:"views"`
}

// AddStats adds a day's counts to slug's totals. Counts for a slug that no longer exists are dropped.
func (s *Store) AddStats(ctx context.Context, slug string, d DayStats, refs map[string]int) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO views_daily(slug, day, views, visitors, phone, desktop)
		SELECT ?, ?, ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM artifacts WHERE slug = ?)
		ON CONFLICT(slug, day) DO UPDATE SET views = views + excluded.views, visitors = visitors + excluded.visitors,
		phone = phone + excluded.phone, desktop = desktop + excluded.desktop`,
		slug, d.Day, d.Views, d.Visitors, d.Phone, d.Desktop, slug); err != nil {
		return err
	}
	for domain, n := range refs {
		if _, err := tx.ExecContext(ctx, `INSERT INTO referrers_daily(slug, day, domain, views)
			SELECT ?, ?, ?, ? WHERE EXISTS (SELECT 1 FROM artifacts WHERE slug = ?)
			ON CONFLICT(slug, day, domain) DO UPDATE SET views = views + excluded.views`,
			slug, d.Day, domain, n, slug); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DayStatsSince returns slug's daily rows from day (inclusive), oldest first.
func (s *Store) DayStatsSince(ctx context.Context, slug, from string) ([]DayStats, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT day, views, visitors, phone, desktop FROM views_daily
		WHERE slug = ? AND day >= ? ORDER BY day`, slug, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DayStats
	for rows.Next() {
		var d DayStats
		if err := rows.Scan(&d.Day, &d.Views, &d.Visitors, &d.Phone, &d.Desktop); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ReferrersSince returns slug's referring domains from day (inclusive), most views first.
func (s *Store) ReferrersSince(ctx context.Context, slug, from string) ([]RefStats, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT domain, SUM(views) AS v FROM referrers_daily
		WHERE slug = ? AND day >= ? GROUP BY domain ORDER BY v DESC, domain LIMIT 10`, slug, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RefStats
	for rows.Next() {
		var r RefStats
		if err := rows.Scan(&r.Domain, &r.Views); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ViewTotalsSince returns each artifact's views from day (inclusive).
func (s *Store) ViewTotalsSince(ctx context.Context, from string) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT slug, SUM(views) FROM views_daily WHERE day >= ? GROUP BY slug", from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var slug string
		var n int
		if err := rows.Scan(&slug, &n); err != nil {
			return nil, err
		}
		out[slug] = n
	}
	return out, rows.Err()
}

// Owners filter the overview like List: AllOwners, OperatorOwner, or one member's ID.

// OverviewDays returns daily totals across the owner's artifacts from day (inclusive).
func (s *Store) OverviewDays(ctx context.Context, owner int64, from string) ([]DayStats, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT v.day, SUM(v.views), SUM(v.visitors), SUM(v.phone), SUM(v.desktop)
		FROM views_daily v JOIN artifacts a ON a.slug = v.slug
		WHERE v.day >= ? AND (? = -1 OR coalesce(a.owner_id, 0) = ?)
		GROUP BY v.day ORDER BY v.day`, from, owner, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DayStats
	for rows.Next() {
		var d DayStats
		if err := rows.Scan(&d.Day, &d.Views, &d.Visitors, &d.Phone, &d.Desktop); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// TopArtifact is one row of the overview's top list.
type TopArtifact struct {
	Slug     string
	Title    string
	Owner    string // member handle; empty for the operator
	Views    int
	Visitors int
}

// OverviewTop returns the owner's most viewed artifacts from day (inclusive).
func (s *Store) OverviewTop(ctx context.Context, owner int64, from string, limit int) ([]TopArtifact, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT a.slug, a.title, coalesce(u.handle, ''), SUM(v.views) AS n, SUM(v.visitors)
		FROM views_daily v JOIN artifacts a ON a.slug = v.slug LEFT JOIN users u ON u.id = a.owner_id
		WHERE v.day >= ? AND (? = -1 OR coalesce(a.owner_id, 0) = ?)
		GROUP BY a.slug HAVING n > 0 ORDER BY n DESC, a.slug LIMIT ?`, from, owner, owner, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TopArtifact
	for rows.Next() {
		var t TopArtifact
		if err := rows.Scan(&t.Slug, &t.Title, &t.Owner, &t.Views, &t.Visitors); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// OverviewReferrers returns the referring domains across the owner's artifacts from day (inclusive).
func (s *Store) OverviewReferrers(ctx context.Context, owner int64, from string) ([]RefStats, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.domain, SUM(r.views) AS n FROM referrers_daily r JOIN artifacts a ON a.slug = r.slug
		WHERE r.day >= ? AND (? = -1 OR coalesce(a.owner_id, 0) = ?)
		GROUP BY r.domain ORDER BY n DESC, r.domain LIMIT 10`, from, owner, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RefStats
	for rows.Next() {
		var r RefStats
		if err := rows.Scan(&r.Domain, &r.Views); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
