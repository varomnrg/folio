// Package store keeps artifacts and their versions in SQLite.
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite" // SQLite driver, no cgo
)

//go:embed migrations/*.sql
var migrations embed.FS

// ErrNotFound means no artifact (or version) has that identifier.
var ErrNotFound = errors.New("not found")

// Artifact is an artifact's metadata.
type Artifact struct {
	Slug         string
	Title        string
	Public       bool
	PasswordHash string
	SessionEpoch int64
	ExpiresAt    time.Time // zero means never
	CurrentVer   int
	SizeBytes    int64
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// HasPassword reports whether viewing needs a password.
func (a Artifact) HasPassword() bool { return a.PasswordHash != "" }

// Expired reports whether the artifact's expiry has passed at now.
func (a Artifact) Expired(now time.Time) bool {
	return !a.ExpiresAt.IsZero() && !now.Before(a.ExpiresAt)
}

// Version describes one stored version.
type Version struct {
	N         int
	SizeBytes int64
	CreatedAt time.Time
}

// Store is the SQLite-backed artifact store.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens (creating if needed) folio.db in dir and applies migrations.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.Join(dir, "folio.db") +
		"?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db, now: time.Now}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// SetClock replaces the clock; tests use it to move time.
func (s *Store) SetClock(now func() time.Time) { s.now = now }

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	var current int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&current); err != nil {
		return err
	}
	names, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	sort.Slice(names, func(i, j int) bool { return names[i].Name() < names[j].Name() })
	for i, e := range names {
		version := i + 1
		if version <= current {
			continue
		}
		body, err := migrations.ReadFile("migrations/" + e.Name())
		if err != nil {
			return err
		}
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(string(body)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %s: %w", e.Name(), err)
		}
		if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// UnlockKey returns the HMAC key for unlock cookies, creating it on first use.
func (s *Store) UnlockKey(ctx context.Context) ([]byte, error) {
	var key []byte
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = 'unlock_key'").Scan(&key)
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
	if _, err := s.db.ExecContext(ctx, "INSERT INTO settings(key, value) VALUES ('unlock_key', ?)", key); err != nil {
		return nil, err
	}
	return key, nil
}

// CreateInput describes a new artifact.
type CreateInput struct {
	Title        string
	HTML         []byte
	Slug         string // requested; empty means derive from Title
	Public       bool
	PasswordHash string
	ExpiresAt    time.Time
}

// Create stores a new artifact. A taken slug gets -2, -3, … and is never overwritten.
func (s *Store) Create(ctx context.Context, in CreateInput) (Artifact, error) {
	base := in.Slug
	if strings.TrimSpace(base) == "" {
		base = in.Title
	}
	base = Normalize(base)
	now := s.now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Artifact{}, err
	}
	defer tx.Rollback()
	slug := ""
	for n := 1; n < 10000; n++ {
		c := candidate(base, n)
		if reserved[c] {
			continue
		}
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM artifacts WHERE slug = ?", c).Scan(&exists); err != nil {
			return Artifact{}, err
		}
		if exists == 0 {
			slug = c
			break
		}
	}
	if slug == "" {
		return Artifact{}, errors.New("no free slug")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO artifacts
		(slug, title, public, password_hash, expires_at, current_ver, size_bytes, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?)`,
		slug, in.Title, in.Public, nullString(in.PasswordHash), nullTime(in.ExpiresAt), len(in.HTML), now, now)
	if err != nil {
		return Artifact{}, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO versions(slug, n, html, created_at) VALUES (?, 1, ?, ?)", slug, in.HTML, now); err != nil {
		return Artifact{}, err
	}
	if err := tx.Commit(); err != nil {
		return Artifact{}, err
	}
	return s.Get(ctx, slug)
}

// UpdateInput changes an artifact; nil fields are left alone.
type UpdateInput struct {
	HTML         []byte // nil keeps the current version
	Title        *string
	Public       *bool
	PasswordHash *string    // "" clears the password
	ExpiresAt    *time.Time // zero clears the expiry
}

// Update applies in to slug. New HTML becomes version current+1.
func (s *Store) Update(ctx context.Context, slug string, in UpdateInput) (Artifact, error) {
	now := s.now().Unix()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Artifact{}, err
	}
	defer tx.Rollback()
	var cur int
	if err := tx.QueryRowContext(ctx, "SELECT current_ver FROM artifacts WHERE slug = ?", slug).Scan(&cur); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Artifact{}, ErrNotFound
		}
		return Artifact{}, err
	}
	exec := func(q string, args ...any) error {
		_, err := tx.ExecContext(ctx, q, args...)
		return err
	}
	if in.HTML != nil {
		if err := exec("INSERT INTO versions(slug, n, html, created_at) VALUES (?, ?, ?, ?)", slug, cur+1, in.HTML, now); err != nil {
			return Artifact{}, err
		}
		if err := exec("UPDATE artifacts SET current_ver = ?, size_bytes = size_bytes + ? WHERE slug = ?", cur+1, len(in.HTML), slug); err != nil {
			return Artifact{}, err
		}
	}
	if in.Title != nil {
		if err := exec("UPDATE artifacts SET title = ? WHERE slug = ?", *in.Title, slug); err != nil {
			return Artifact{}, err
		}
	}
	if in.Public != nil {
		if err := exec("UPDATE artifacts SET public = ? WHERE slug = ?", *in.Public, slug); err != nil {
			return Artifact{}, err
		}
	}
	if in.PasswordHash != nil {
		// Any password change invalidates every unlock cookie issued so far.
		if err := exec("UPDATE artifacts SET password_hash = ?, session_epoch = session_epoch + 1 WHERE slug = ?", nullString(*in.PasswordHash), slug); err != nil {
			return Artifact{}, err
		}
	}
	if in.ExpiresAt != nil {
		if err := exec("UPDATE artifacts SET expires_at = ? WHERE slug = ?", nullTime(*in.ExpiresAt), slug); err != nil {
			return Artifact{}, err
		}
	}
	if err := exec("UPDATE artifacts SET updated_at = ? WHERE slug = ?", now, slug); err != nil {
		return Artifact{}, err
	}
	if err := tx.Commit(); err != nil {
		return Artifact{}, err
	}
	return s.Get(ctx, slug)
}

const columns = "slug, title, public, coalesce(password_hash, ''), session_epoch, coalesce(expires_at, 0), current_ver, size_bytes, created_at, updated_at"

func scan(row interface{ Scan(...any) error }) (Artifact, error) {
	var a Artifact
	var exp, created, updated int64
	err := row.Scan(&a.Slug, &a.Title, &a.Public, &a.PasswordHash, &a.SessionEpoch, &exp, &a.CurrentVer, &a.SizeBytes, &created, &updated)
	if err != nil {
		return Artifact{}, err
	}
	if exp != 0 {
		a.ExpiresAt = time.Unix(exp, 0)
	}
	a.CreatedAt, a.UpdatedAt = time.Unix(created, 0), time.Unix(updated, 0)
	return a, nil
}

// Get returns one artifact's metadata.
func (s *Store) Get(ctx context.Context, slug string) (Artifact, error) {
	a, err := scan(s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM artifacts WHERE slug = ?", slug))
	if errors.Is(err, sql.ErrNoRows) {
		return Artifact{}, ErrNotFound
	}
	return a, err
}

// List returns artifacts whose title or slug contains query, newest first.
func (s *Store) List(ctx context.Context, query string) ([]Artifact, error) {
	like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.ToLower(query)) + "%"
	rows, err := s.db.QueryContext(ctx, "SELECT "+columns+` FROM artifacts
		WHERE lower(title) LIKE ? ESCAPE '\' OR slug LIKE ? ESCAPE '\'
		ORDER BY updated_at DESC, slug`, like, like)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Artifact
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// HTML returns version n of slug; n <= 0 means the current version.
func (s *Store) HTML(ctx context.Context, slug string, n int) ([]byte, int, error) {
	if n <= 0 {
		a, err := s.Get(ctx, slug)
		if err != nil {
			return nil, 0, err
		}
		n = a.CurrentVer
	}
	var html []byte
	err := s.db.QueryRowContext(ctx, "SELECT html FROM versions WHERE slug = ? AND n = ?", slug, n).Scan(&html)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrNotFound
	}
	return html, n, err
}

// Versions lists slug's versions, newest first.
func (s *Store) Versions(ctx context.Context, slug string) ([]Version, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT n, length(html), created_at FROM versions WHERE slug = ? ORDER BY n DESC", slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Version
	for rows.Next() {
		var v Version
		var created int64
		if err := rows.Scan(&v.N, &v.SizeBytes, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = time.Unix(created, 0)
		out = append(out, v)
	}
	return out, rows.Err()
}

// Delete removes an artifact and all its versions.
func (s *Store) Delete(ctx context.Context, slug string) error {
	res, err := s.db.ExecContext(ctx, "DELETE FROM artifacts WHERE slug = ?", slug)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SweepExpired deletes artifacts that expired more than grace ago.
func (s *Store) SweepExpired(ctx context.Context, grace time.Duration) (int64, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM artifacts WHERE expires_at IS NOT NULL AND expires_at < ?", s.now().Add(-grace).Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func nullString(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.Unix()
}
