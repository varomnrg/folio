-- Daily view totals per artifact. No visitor identifiers are stored: only counts.
CREATE TABLE views_daily (
  slug     TEXT NOT NULL REFERENCES artifacts(slug) ON DELETE CASCADE,
  day      TEXT NOT NULL,
  views    INTEGER NOT NULL DEFAULT 0,
  visitors INTEGER NOT NULL DEFAULT 0,
  phone    INTEGER NOT NULL DEFAULT 0,
  desktop  INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (slug, day)
);

CREATE TABLE referrers_daily (
  slug   TEXT NOT NULL REFERENCES artifacts(slug) ON DELETE CASCADE,
  day    TEXT NOT NULL,
  domain TEXT NOT NULL,
  views  INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (slug, day, domain)
);
