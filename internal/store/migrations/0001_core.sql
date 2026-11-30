CREATE TABLE artifacts (
  slug          TEXT PRIMARY KEY CHECK (length(slug) BETWEEN 1 AND 64),
  title         TEXT NOT NULL,
  public        INTEGER NOT NULL DEFAULT 0,
  password_hash TEXT,
  session_epoch INTEGER NOT NULL DEFAULT 0,
  expires_at    INTEGER,
  current_ver   INTEGER NOT NULL,
  size_bytes    INTEGER NOT NULL DEFAULT 0,
  created_at    INTEGER NOT NULL,
  updated_at    INTEGER NOT NULL
);

CREATE TABLE versions (
  slug       TEXT NOT NULL REFERENCES artifacts(slug) ON DELETE CASCADE,
  n          INTEGER NOT NULL,
  html       BLOB NOT NULL,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (slug, n)
);

CREATE TABLE settings (
  key   TEXT PRIMARY KEY,
  value BLOB NOT NULL
);
