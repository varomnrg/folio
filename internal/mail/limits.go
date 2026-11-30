package mail

import (
	"context"
	"database/sql"
	"time"
)

// Limits are the configured send limits.
type Limits struct {
	GlobalPerDay, LoginPerAddrHour, LoginPerAddrDay, LoginPerIPHour, SharePerSenderDay int
}

// Defaults returns the default limits.
func Defaults() Limits { return Limits{100, 3, 10, 10, 20} }

// Check is one limit: at most Max events of the kind and key within Window.
type Check struct {
	Key    string
	Max    int
	Window time.Duration
}

const (
	globalKind = "*"
	globalKey  = "all"
)

// Limiter enforces limits using the email_events table.
type Limiter struct {
	DB *sql.DB
	Limits
	Now func() time.Time
}

func (l *Limiter) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func utcMidnight(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

type queryer interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

func count(ctx context.Context, q queryer, kind, key string, since time.Time) (int, error) {
	var n int
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM email_events WHERE kind = ? AND key = ? AND at > ?`,
		kind, key, since.Unix()).Scan(&n)
	return n, err
}

// Count returns events of kind/key within window.
func (l *Limiter) Count(ctx context.Context, kind, key string, window time.Duration) (int, error) {
	return count(ctx, l.DB, kind, key, l.now().Add(-window))
}

// Record inserts an event without touching the global counter.
func (l *Limiter) Record(ctx context.Context, kind, key string) error {
	_, err := l.DB.ExecContext(ctx, `INSERT INTO email_events(kind, key, at) VALUES (?, ?, ?)`,
		kind, key, l.now().Unix())
	return err
}

// GlobalExhausted reports whether today's global budget is used up.
func (l *Limiter) GlobalExhausted(ctx context.Context) (bool, error) {
	n, err := count(ctx, l.DB, globalKind, globalKey, utcMidnight(l.now()).Add(-time.Second))
	return n >= l.GlobalPerDay, err
}

// Allow checks every check plus the global daily budget and, if all pass,
// records one event per check and one global event.
func (l *Limiter) Allow(ctx context.Context, kind string, checks ...Check) (bool, error) {
	now := l.now()
	tx, err := l.DB.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	// Window start is exclusive: at > since. Midnight itself belongs to the new day.
	n, err := count(ctx, tx, globalKind, globalKey, utcMidnight(now).Add(-time.Second))
	if err != nil {
		return false, err
	}
	if n >= l.GlobalPerDay {
		return false, nil
	}
	for _, c := range checks {
		n, err := count(ctx, tx, kind, c.Key, now.Add(-c.Window))
		if err != nil {
			return false, err
		}
		if n >= c.Max {
			return false, nil
		}
	}
	at := now.Unix()
	ins := func(k, key string) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO email_events(kind, key, at) VALUES (?, ?, ?)`, k, key, at)
		return err
	}
	for _, c := range checks {
		if err := ins(kind, c.Key); err != nil {
			return false, err
		}
	}
	if err := ins(globalKind, globalKey); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM email_events WHERE at < ?`, now.Add(-48*time.Hour).Unix()); err != nil {
		return false, err
	}
	return true, tx.Commit()
}
