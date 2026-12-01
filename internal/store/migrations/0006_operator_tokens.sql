-- The operator's agent tokens, created on the private dashboard. They work only on the private
-- site, beside FOLIO_OPERATOR_TOKEN. Only SHA-256 hashes are stored.
CREATE TABLE operator_tokens (
  id           INTEGER PRIMARY KEY,
  name         TEXT NOT NULL UNIQUE,
  hash         BLOB NOT NULL UNIQUE,
  created_at   INTEGER NOT NULL,
  last_used_at INTEGER,
  expires_at   INTEGER
);
