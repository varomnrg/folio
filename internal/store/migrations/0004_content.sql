-- Markdown artifacts: the source is stored as-is in versions.html and rendered at view time.
ALTER TABLE versions ADD COLUMN format TEXT NOT NULL DEFAULT 'html' CHECK (format IN ('html', 'markdown'));

-- Saved data: one small key/value store per artifact, written by its own page scripts.
CREATE TABLE artifact_data (
  slug       TEXT NOT NULL REFERENCES artifacts(slug) ON DELETE CASCADE,
  key        TEXT NOT NULL CHECK (length(key) BETWEEN 1 AND 100),
  value      TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  updated_by INTEGER NOT NULL DEFAULT 0, -- user id; 0 is the operator
  PRIMARY KEY (slug, key)
);
