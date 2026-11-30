CREATE TABLE users (
  id            INTEGER PRIMARY KEY,
  email         TEXT NOT NULL UNIQUE,
  handle        TEXT UNIQUE,
  kind          TEXT NOT NULL CHECK (kind IN ('member', 'recipient')),
  status        TEXT NOT NULL CHECK (status IN ('invited', 'active', 'disabled')),
  quota_bytes   INTEGER NOT NULL DEFAULT 0,
  session_epoch INTEGER NOT NULL DEFAULT 0,
  notify        TEXT NOT NULL DEFAULT 'email' CHECK (notify IN ('email', 'app')),
  created_at    INTEGER NOT NULL,
  last_login_at INTEGER
);

ALTER TABLE artifacts ADD COLUMN owner_id INTEGER REFERENCES users(id) ON DELETE CASCADE;
ALTER TABLE artifacts ADD COLUMN operator_locked INTEGER NOT NULL DEFAULT 0;
ALTER TABLE artifacts ADD COLUMN share_history INTEGER NOT NULL DEFAULT 0;
CREATE INDEX artifacts_owner ON artifacts(owner_id);

-- One-time links (invite, sign-in, stop-emails). Only SHA-256 hashes are stored.
CREATE TABLE auth_tokens (
  hash       BLOB PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  purpose    TEXT NOT NULL,
  data       TEXT NOT NULL DEFAULT '',
  expires_at INTEGER NOT NULL
);

CREATE TABLE sessions (
  hash       BLOB PRIMARY KEY,
  user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  epoch      INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);

CREATE TABLE api_tokens (
  id           INTEGER PRIMARY KEY,
  user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name         TEXT NOT NULL,
  hash         BLOB NOT NULL UNIQUE,
  created_at   INTEGER NOT NULL,
  last_used_at INTEGER,
  expires_at   INTEGER,
  UNIQUE (user_id, name)
);

CREATE TABLE email_events (
  kind TEXT NOT NULL,
  key  TEXT NOT NULL,
  at   INTEGER NOT NULL
);
CREATE INDEX email_events_lookup ON email_events(kind, key, at);

CREATE TABLE shares (
  artifact_slug TEXT NOT NULL REFERENCES artifacts(slug) ON DELETE CASCADE,
  recipient_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  sender_id     INTEGER REFERENCES users(id) ON DELETE CASCADE,
  created_at    INTEGER NOT NULL,
  seen_at       INTEGER,
  PRIMARY KEY (artifact_slug, recipient_id)
);
CREATE INDEX shares_recipient ON shares(recipient_id);

-- sender_key: 'operator', 'user:<id>', or '*' (all senders).
CREATE TABLE blocks (
  recipient_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  sender_key   TEXT NOT NULL,
  PRIMARY KEY (recipient_id, sender_key)
);

-- Keyed one-way hashes of addresses whose owner deleted their data: never send them share notices.
CREATE TABLE suppressions (
  email_hmac BLOB PRIMARY KEY,
  at         INTEGER NOT NULL
);
