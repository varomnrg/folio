-- Personal stars. user_id 0 is the operator (no users row), so there is no foreign key on it;
-- members' stars are removed with the user and recipients' stars when a share is revoked.
CREATE TABLE stars (
  user_id    INTEGER NOT NULL,
  slug       TEXT NOT NULL REFERENCES artifacts(slug) ON DELETE CASCADE,
  created_at INTEGER NOT NULL,
  PRIMARY KEY (user_id, slug)
);
