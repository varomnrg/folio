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
	// Ownership: OwnerID 0 means the operator.
	OwnerID        int64
	OwnerHandle    string
	OwnerActive    bool // the owner is the operator or an active member
	OperatorLocked bool
	ShareHistory   bool
	Description    string // optional, for link previews
	Format         string // of the current version: FormatHTML or FormatMarkdown
}

// Content formats of a version.
const (
	FormatHTML     = "html"
	FormatMarkdown = "markdown"
)

func formatOr(f string) string {
	if f == FormatMarkdown {
		return f
	}
	return FormatHTML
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
func (s *Store) UnlockKey(ctx context.Context) ([]byte, error) { return s.Secret(ctx, "unlock_key") }

// Secret returns the random 32-byte server secret called name, creating it on first use.
func (s *Store) Secret(ctx context.Context, name string) ([]byte, error) {
	var key []byte
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key = ?", name).Scan(&key)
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
	if _, err := s.db.ExecContext(ctx, "INSERT INTO settings(key, value) VALUES (?, ?)", name, key); err != nil {
		return nil, err
	}
	return key, nil
}

// CreateInput describes a new artifact.
type CreateInput struct {
	Title        string
	HTML         []byte // the stored body: HTML, or Markdown source when Format is FormatMarkdown
	Format       string
	Slug         string // requested; empty means derive from Title
	Public       bool
	PasswordHash string
	ExpiresAt    time.Time
	OwnerID      int64 // 0 is the operator
	QuotaBytes   int64 // > 0 refuses the write when the owner's total would exceed it
	Description  string
}

// ErrQuota means a write would take the owner over their storage quota.
var ErrQuota = errors.New("over quota")

// usage is the stored bytes (all versions) of an owner's artifacts.
func usage(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, owner int64) (int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, "SELECT coalesce(sum(size_bytes), 0) FROM artifacts WHERE owner_id = ?", owner).Scan(&n)
	return n, err
}

// Usage returns a member's stored bytes.
func (s *Store) Usage(ctx context.Context, owner int64) (int64, error) {
	return usage(ctx, s.db, owner)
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
	if in.OwnerID != 0 && in.QuotaBytes > 0 {
		used, err := usage(ctx, tx, in.OwnerID)
		if err != nil {
			return Artifact{}, err
		}
		if used+int64(len(in.HTML)) > in.QuotaBytes {
			return Artifact{}, ErrQuota
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO artifacts
		(slug, title, public, password_hash, expires_at, current_ver, size_bytes, created_at, updated_at, owner_id, description)
		VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?)`,
		slug, in.Title, in.Public, nullString(in.PasswordHash), nullTime(in.ExpiresAt), len(in.HTML), now, now, nullID(in.OwnerID), nullString(in.Description))
	if err != nil {
		return Artifact{}, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO versions(slug, n, html, format, created_at) VALUES (?, 1, ?, ?, ?)", slug, in.HTML, formatOr(in.Format), now); err != nil {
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
	Format       string // of HTML
	Title        *string
	Public       *bool
	PasswordHash *string    // "" clears the password
	ExpiresAt    *time.Time // zero clears the expiry
	Locked       *bool      // operator lock (keeps the artifact private)
	ShareHistory *bool
	Description  *string // "" clears
	QuotaBytes   int64   // > 0 refuses new HTML that would take the owner over it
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
	if in.HTML != nil && in.QuotaBytes > 0 {
		var owner int64
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(owner_id, 0) FROM artifacts WHERE slug = ?", slug).Scan(&owner); err != nil {
			return Artifact{}, err
		}
		used, err := usage(ctx, tx, owner)
		if err != nil {
			return Artifact{}, err
		}
		if owner != 0 && used+int64(len(in.HTML)) > in.QuotaBytes {
			return Artifact{}, ErrQuota
		}
	}
	if in.HTML != nil {
		if err := exec("INSERT INTO versions(slug, n, html, format, created_at) VALUES (?, ?, ?, ?, ?)", slug, cur+1, in.HTML, formatOr(in.Format), now); err != nil {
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
	if in.Locked != nil {
		if err := exec("UPDATE artifacts SET operator_locked = ? WHERE slug = ?", *in.Locked, slug); err != nil {
			return Artifact{}, err
		}
	}
	if in.ShareHistory != nil {
		if err := exec("UPDATE artifacts SET share_history = ? WHERE slug = ?", *in.ShareHistory, slug); err != nil {
			return Artifact{}, err
		}
	}
	if in.Description != nil {
		if err := exec("UPDATE artifacts SET description = ? WHERE slug = ?", nullString(*in.Description), slug); err != nil {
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

const columns = "a.slug, a.title, a.public, coalesce(a.password_hash, ''), a.session_epoch, coalesce(a.expires_at, 0), a.current_ver, a.size_bytes, a.created_at, a.updated_at, " +
	"coalesce(a.owner_id, 0), coalesce(u.handle, ''), (a.owner_id IS NULL OR u.status = 'active'), a.operator_locked, a.share_history, coalesce(a.description, ''), " +
	"coalesce((SELECT v.format FROM versions v WHERE v.slug = a.slug AND v.n = a.current_ver), 'html')"

const from = " FROM artifacts a LEFT JOIN users u ON u.id = a.owner_id"

func scan(row interface{ Scan(...any) error }) (Artifact, error) {
	var a Artifact
	var exp, created, updated int64
	err := row.Scan(&a.Slug, &a.Title, &a.Public, &a.PasswordHash, &a.SessionEpoch, &exp, &a.CurrentVer, &a.SizeBytes, &created, &updated,
		&a.OwnerID, &a.OwnerHandle, &a.OwnerActive, &a.OperatorLocked, &a.ShareHistory, &a.Description, &a.Format)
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
	a, err := scan(s.db.QueryRowContext(ctx, "SELECT "+columns+from+" WHERE a.slug = ?", slug))
	if errors.Is(err, sql.ErrNoRows) {
		return Artifact{}, ErrNotFound
	}
	return a, err
}

// Owner filters List: AllOwners lists everything, OperatorOwner only the operator's, n > 0 one member's.
const (
	AllOwners     int64 = -1
	OperatorOwner int64 = 0
)

// List returns artifacts whose title or slug contains query, newest first, filtered by owner.
func (s *Store) List(ctx context.Context, query string, owner int64) ([]Artifact, error) {
	like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.ToLower(query)) + "%"
	rows, err := s.db.QueryContext(ctx, "SELECT "+columns+from+`
		WHERE (lower(a.title) LIKE ? ESCAPE '\' OR a.slug LIKE ? ESCAPE '\')
		AND (? = -1 OR coalesce(a.owner_id, 0) = ?)
		ORDER BY a.updated_at DESC, a.slug`, like, like, owner, owner)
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

// HTML returns the stored body of version n of slug; n <= 0 means the current version. For a
// Markdown version it is the source; use Body for the format.
func (s *Store) HTML(ctx context.Context, slug string, n int) ([]byte, int, error) {
	b, err := s.Body(ctx, slug, n)
	return b.Data, b.N, err
}

// Body is one stored version.
type Body struct {
	Data   []byte
	Format string
	N      int
}

// Body returns version n of slug (n <= 0: current) with its format.
func (s *Store) Body(ctx context.Context, slug string, n int) (Body, error) {
	if n <= 0 {
		a, err := s.Get(ctx, slug)
		if err != nil {
			return Body{}, err
		}
		n = a.CurrentVer
	}
	b := Body{N: n}
	err := s.db.QueryRowContext(ctx, "SELECT html, format FROM versions WHERE slug = ? AND n = ?", slug, n).Scan(&b.Data, &b.Format)
	if errors.Is(err, sql.ErrNoRows) {
		return Body{}, ErrNotFound
	}
	return b, err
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

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.Unix()
}
