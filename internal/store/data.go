package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

// Saved-data limits per artifact.
const (
	DataMaxKeys     = 200
	DataMaxKeyLen   = 100
	DataMaxValueLen = 16 << 10
	DataMaxTotal    = 64 << 10
)

// ErrDataLimit means a saved-data write would break a limit; its text says which.
type ErrDataLimit struct{ msg string }

func (e ErrDataLimit) Error() string { return e.msg }

// DataEntry is one saved key.
type DataEntry struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// Data returns all saved data of slug, by key.
func (s *Store) Data(ctx context.Context, slug string) ([]DataEntry, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT key, value, updated_at FROM artifact_data WHERE slug = ? ORDER BY key", slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DataEntry{}
	for rows.Next() {
		var e DataEntry
		var v string
		var t int64
		if err := rows.Scan(&e.Key, &v, &t); err != nil {
			return nil, err
		}
		e.Value, e.UpdatedAt = json.RawMessage(v), time.Unix(t, 0)
		out = append(out, e)
	}
	return out, rows.Err()
}

// DataValue returns one saved value, or ErrNotFound.
func (s *Store) DataValue(ctx context.Context, slug, key string) (json.RawMessage, error) {
	var v string
	err := s.db.QueryRowContext(ctx, "SELECT value FROM artifact_data WHERE slug = ? AND key = ?", slug, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return json.RawMessage(v), err
}

// DataUsage returns the number of keys and their total size (keys + values) for slug.
func (s *Store) DataUsage(ctx context.Context, slug string) (keys int, bytes int64, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT count(*), coalesce(sum(length(key) + length(value)), 0) FROM artifact_data WHERE slug = ?", slug).Scan(&keys, &bytes)
	return
}

// CheckDataKey validates a saved-data key.
func CheckDataKey(key string) error {
	if key == "" || len(key) > DataMaxKeyLen || !utf8.ValidString(key) {
		return ErrDataLimit{fmt.Sprintf("key must be 1 to %d bytes of text", DataMaxKeyLen)}
	}
	return nil
}

// SetData stores value (valid JSON) under key, enforcing the limits atomically.
func (s *Store) SetData(ctx context.Context, slug, key string, value []byte, by int64) error {
	if err := CheckDataKey(key); err != nil {
		return err
	}
	if len(value) > DataMaxValueLen {
		return ErrDataLimit{fmt.Sprintf("value is %d bytes; the limit is %d", len(value), DataMaxValueLen)}
	}
	if !json.Valid(value) {
		return ErrDataLimit{"value must be valid JSON"}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var exists int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM artifacts WHERE slug = ?", slug).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return ErrNotFound
	}
	var keys int
	var total int64
	if err := tx.QueryRowContext(ctx, "SELECT count(*), coalesce(sum(length(key) + length(value)), 0) FROM artifact_data WHERE slug = ? AND key != ?", slug, key).Scan(&keys, &total); err != nil {
		return err
	}
	if keys+1 > DataMaxKeys {
		return ErrDataLimit{fmt.Sprintf("at most %d keys per artifact", DataMaxKeys)}
	}
	if total+int64(len(key)+len(value)) > DataMaxTotal {
		return ErrDataLimit{fmt.Sprintf("saved data is limited to %d bytes per artifact", DataMaxTotal)}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO artifact_data(slug, key, value, updated_at, updated_by) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(slug, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		slug, key, string(value), s.now().Unix(), by); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteData removes one key; a missing key is not an error.
func (s *Store) DeleteData(ctx context.Context, slug, key string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM artifact_data WHERE slug = ? AND key = ?", slug, key)
	return err
}

// ClearData removes all saved data of slug.
func (s *Store) ClearData(ctx context.Context, slug string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM artifact_data WHERE slug = ?", slug)
	return err
}
