# Changelog

All notable changes. Versions follow [semantic versioning](https://semver.org/): from 1.0.0 the
`/api/v1` endpoints, CLI commands, MCP tools and parameters, `FOLIO_*` settings and the database
are stable within a major version.

## 1.2.2 (2026-12-09)

### Fixed
- External HTTP(S) links in HTML and Markdown artifacts open in independent new tabs, without
  an opener, instead of navigating the viewer iframe and being blocked by destination sites.
  Existing artifacts work without republishing. Same-page anchors, download links, non-HTTP
  schemes and modified clicks retain native behavior. External tabs do not inherit the artifact
  sandbox; the artifact itself remains sandboxed without same-origin or top-navigation access.

## 1.2.1 (2026-12-04)

### Fixed
- Shared artifact viewers on the private site now render the full page when version history is
  disabled, for both HTML and Markdown. History permissions are unchanged.
- Template errors return a clean HTTP 500 instead of a truncated page with HTTP 200.
- Require Go 1.27.4 for local and release builds, including the pinned Docker builder, to pick up
  standard-library security fixes.

## 1.2.0 (unreleased)

### Added
- **Agent guide** at `/agent-guide.md` on both sites: a Markdown guide for AI agents helping a human
  set up and use folio, filled in with that site's addresses. Linked from the landing and Connect
  pages.
- `folio login URL` takes the URL as an argument (`--url` still works).
- A **Public** filter next to All and Starred on the artifact lists (`?public=1`).

### Changed
- **New look** on every page folio draws: a near-black dark theme and a clean light theme, Geist
  Sans for text and Geist Mono for slugs, links and code, and one blue accent for buttons, links,
  focus, stars and charts. System, Light and Dark stay.
- Navigation moves to a **sidebar** (a scrollable row on phones); every page keeps its address.
  The operator's sidebar has shortcuts to each owner's artifacts.
- **Artifact pages** show a preview of the page (only where you could already open it), settings
  as rows, Saved data as a tab, and links, views and details in a side column.
- The landing page, sign-in and message pages, Markdown documents, and emails use the new type and
  colours. People's own pages are unchanged.

## 1.1.0 (2026-12-02)

### Added
- **Stars:** star pages from the lists and detail pages; starred pages are pinned first, and a
  Starred filter shows only them. Stars are personal. Agents read them (`starred`,
  `starred_only`, `?starred=1`, `folio list --starred`) but cannot change them.
- **Analytics overview:** an Analytics tab for the operator (everyone or one owner) and
  `/me/analytics` for members, with totals, a daily chart, top pages and referrers, and the device
  split over 7, 30 or 90 days.
- **Opt-in cleanup:** "Delete after 7, 30 or 90 days" on the web publish form (default: never);
  detail pages say when a page will be deleted, and lists flag pages expiring within a week.
- **Landing page** on the public site's `/`, with screenshots and a Sign in button. No scripts.

### Changed
- Starring your own page removes its expiry ("starring keeps it").
- Revoking a share also removes the recipient's star on it.

## 1.0.1 (2026-12-01)

### Added
- **Operator agent tokens:** the private dashboard's Connect page creates, regenerates and revokes
  named tokens (optional expiry). They work on the private MCP and API only, beside
  `FOLIO_OPERATOR_TOKEN`, which is now optional.

### Changed
- View counts include the owner's own views.

## 1.0.0 (2026-12-01)

First stable release.

### Added
- **Markdown artifacts:** publish `markdown` instead of `html` (MCP, API, CLI `.md` files, web
  form). Rendered on the server as a readable document with tables, task lists and coloured code;
  raw HTML inside Markdown is shown as text. The title defaults to the first heading.
- **Download:** `/a/<slug>/download` returns one HTML file; `/download.md` the Markdown source.
- **Saved data:** pages keep small JSON values through `window.folio.data`. The owner and people it
  is shared with can write; others can only read. Agents read it with `get_artifact_data`,
  `GET /api/v1/artifacts/{slug}/data` and `folio data`.
- **View counts:** daily views, approximate unique visitors, referring domains and phone/desktop,
  without cookies or stored IP addresses. Shown on artifact pages and lists, and through
  `get_artifact_stats`, `GET /api/v1/artifacts/{slug}/stats` and `folio stats`.
- Self-hosting guide, Docker Compose example with Caddy, `SECURITY.md`, signing public key.

## 0.4.0 (2026-12-01)

### Added
- HTTP API `/api/v1`, mirroring the MCP tools, with bearer tokens and a shared write limit.
- `folio` command line in the same binary (`publish`, `update`, `list`, `get`, `delete`, `share`,
  `login`), with release archives for Linux, macOS and Windows.
- Link previews (Open Graph and Twitter tags) for public artifacts; optional `description`.
- Connect-your-agent guide on the tokens and Connect pages.

### Changed
- New interface design: underline tabs, account menu, row lists, centred emails.
- "Friends" are now **Users** (`/friends` redirects to `/users`).
- Signed-out visitors opening a shared link are asked to sign in and land on the artifact.

## 0.3.1 (2026-12-01)

### Changed
- Release images are published only after tests pass and are signed.

## 0.3.0 (2026-11-30)

### Added
- Members: email invites, sign-in links, member dashboards, agent tokens, storage quotas, and
  operator controls (disable, delete, make private).
- Sharing private artifacts by email, with notices, stop links and Shared with me.
- System/Light/Dark theme switch on signed-in pages.

## 0.2.0 (2026-11-30)

### Changed
- Interface redesign on ui-sdk components, light and dark, phone layout.

## 0.1.0 (2026-11-30)

### Added
- Artifacts over MCP with readable slugs, versions, optional password and expiry.
- Private operator site with a dashboard, and an optional public site for public artifacts.
- Sandboxed viewer.
