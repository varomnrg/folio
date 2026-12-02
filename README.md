# folio

Self-hosted artifacts for AI agents. Your agent publishes an HTML page or a Markdown document
through MCP, the HTTP API or the `folio` CLI and gets back a link. Artifacts are private by default;
you can make them public, protect them with a password, give them an expiry, share them by email,
and keep every version. Interactive pages can remember what people enter, and you can see how often
each one is opened, without tracking anyone.

| Dashboard | Viewer |
|---|---|
| ![The folio dashboard listing artifacts](docs/dashboard.jpg) | ![A Markdown artifact in the folio viewer](docs/viewer.jpg) |

## Quick start

```sh
openssl rand -base64 32 > folio-token          # the operator token; keep it secret
docker run -d --name folio -p 127.0.0.1:8080:8080 -v folio-data:/data \
  -v "$PWD/folio-token:/run/folio-token:ro" -e FOLIO_OPERATOR_TOKEN_FILE=/run/folio-token \
  ghcr.io/varomnrg/folio:1
claude mcp add --transport http folio http://127.0.0.1:8080/mcp \
  --header "Authorization: Bearer $(cat folio-token)"   # or any MCP client
```

Ask your agent to "publish this as a folio page" and open the link. The dashboard is at
<http://127.0.0.1:8080/>; its **Connect** page makes more named tokens (one per agent or device)
that you can revoke separately. To run it on a server with a public site, HTTPS and email sign-in for the
people you invite, see [docs/self-hosting.md](docs/self-hosting.md) and
[deploy/compose.yaml](deploy/compose.yaml). From source: `go run ./cmd/folio`.

## Features

- **Publish from anywhere:** MCP tools, a JSON HTTP API (`/api/v1`) and the `folio` command line,
  all with the same rules.
- **HTML or Markdown:** HTML runs in a sandbox; Markdown is rendered as a readable document.
- **Private by default**, public on request, optional password and expiry, full version history,
  single-file download.
- **Members and sharing:** invite people by email; they sign in with a link, publish their own
  artifacts and connect their own agents. Share private artifacts with any email address.
- **Saved data:** interactive pages (checklists, forms) keep small JSON values that agents can read.
- **View counts:** daily totals per artifact, referring sites, phone or desktop; no cookies, no
  stored IP addresses.
- **Stars and analytics:** star the pages that matter to pin them first (stars are personal); an
  Analytics page shows views across all your pages over 7, 30 or 90 days.
- **Opt-in cleanup:** pages are kept forever unless you choose "delete after 7, 30 or 90 days";
  starring your own page keeps it.
- **A landing page** on the public site that explains folio to the people you invite.
- **Link previews** for public artifacts; light and dark; works on phones.
- **One binary, one SQLite file**, no external services required (email only for members).

## Stability

Since 1.0.0, the `/api/v1` endpoints, CLI commands, MCP tool names and parameters, `FOLIO_*`
settings and the database (forward-only migrations) are stable: breaking changes would mean 2.0.
See [CHANGELOG.md](CHANGELOG.md).

## Two sites

- **Private** (`FOLIO_PRIVATE_ADDR`) is the operator surface: dashboard, MCP and every artifact,
  including old versions. Expose it only on a network you trust.
- **Public** (`FOLIO_PUBLIC_ADDR`, optional) serves artifacts marked public. With email
  configured it also hosts **members**: users the operator invites by email. They sign in with an
  emailed link, manage their own artifacts and agent tokens at `/me`, and connect agents to the
  public `/mcp`. It never serves operator functions.

## Members and sharing

- **Invite only.** The operator invites an email and a handle from **Users**; the handle is
  shown as the publisher of their pages. The operator can disable a member (sign-out, tokens off,
  artifacts hidden) and re-enable them; members delete their own accounts.
- **Members' private artifacts stay private in folio.** The operator dashboard and operator MCP
  show their metadata and can make them private (and keep them private), or delete them, but
  never show their content. The data is still stored unencrypted on the server; members are told so.
- **Members' agents** publish, update, share and delete, but only a person can make an artifact
  public, on the dashboard.
- **Sharing.** An owner shares a private artifact with an email address. The recipient gets one
  email, signs in with that address, and finds it under **Shared with me**, without the artifact's
  password. Recipients choose email or in-folio notices, block senders, and can delete their data.
- **Email limits** (per UTC day unless noted) keep folio from becoming a spam source; folio only
  emails addresses the operator invited or that someone deliberately shared with.

Without SMTP, member features are off. For local development, `FOLIO_DEV=1` writes sign-in and
invite links to the log instead.

## Security model

- Artifact HTML runs in a sandboxed iframe with an opaque origin. It cannot read folio's cookies,
  call the dashboard or reach other artifacts; its only channel back is the per-artifact saved-data
  key described below.
- The private site is the operator's: put it on a network you trust. The public site serves only
  public artifacts, members' own pages and sign-in; it never serves operator functions.
- Tokens are stored hashed. The operator token works only on the private site, members' agent
  tokens only on the public site. Sign-in links are single use and expire in 15 minutes.
- The operator sees members' artifacts as metadata and view counts only, never their private
  content or saved data. The database itself is not encrypted, and members are told so.
- Report vulnerabilities privately; see [SECURITY.md](SECURITY.md).

## Connect your agent

folio is an MCP server over streamable HTTP. The address is `<site>/mcp`, with the header
`Authorization: Bearer <token>`: the private site with an operator token (made on the dashboard's
**Connect** page, or `FOLIO_OPERATOR_TOKEN`), or the public site with a member's agent token (made
at `/me/tokens`). New tokens are shown once.

- **Claude Code:** `claude mcp add --transport http folio <site>/mcp --header "Authorization: Bearer <token>"`
- **Claude Desktop:** add a server `{"command": "npx", "args": ["mcp-remote", "<site>/mcp", "--header", "Authorization: Bearer <token>"]}`
- **Codex / ChatGPT:** `codex mcp add folio --url <site>/mcp --bearer-token-env-var FOLIO_TOKEN`
- **Cursor and others:** `{"mcpServers": {"folio": {"url": "<site>/mcp", "headers": {"Authorization": "Bearer <token>"}}}}`

The signed-in pages show the same guide with your address and a new token filled in.

### Agent guide

Each site serves `/agent-guide.md`: a Markdown guide written for an AI agent helping a human set up
and use folio (concepts, how to connect with this site's own addresses, the tools, how to make good
pages, saved data, rules and troubleshooting). Tell an agent "Read <site>/agent-guide.md and set up
folio for me". The landing and Connect pages link to it.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `FOLIO_DATA_DIR` | `./data` | Directory holding `folio.db` (SQLite) |
| `FOLIO_PRIVATE_ADDR` | `127.0.0.1:8080` | Private listener |
| `FOLIO_PRIVATE_BASE_URL` | `http://localhost:8080` | Origin of the private site, used for links and the dashboard's origin check |
| `FOLIO_PUBLIC_ADDR` | *(off)* | Public listener |
| `FOLIO_PUBLIC_BASE_URL` | | Origin of the public site; required with `FOLIO_PUBLIC_ADDR` |
| `FOLIO_OPERATOR_TOKEN` or `FOLIO_OPERATOR_TOKEN_FILE` | *(none)* | A startup operator token (32+ characters) for MCP and the API. Optional: you can instead create named tokens on the dashboard's **Connect** page |
| `FOLIO_PUBLIC_CLIENT_IP_HEADER` | | Header carrying the real client IP on the public site, set by your proxy (for example `Cf-Connecting-IP`); used for password rate limits |
| `FOLIO_MAX_ARTIFACT_BYTES` | `5242880` | Largest accepted HTML document |
| `FOLIO_SMTP_HOST`, `FOLIO_SMTP_PORT` | *(off)*, `465` | SMTP server (implicit TLS); member features need it and a public site |
| `FOLIO_SMTP_USER`, `FOLIO_SMTP_PASSWORD` or `FOLIO_SMTP_PASSWORD_FILE` | | SMTP login |
| `FOLIO_MAIL_FROM` | | Sender address; required with `FOLIO_SMTP_HOST` |
| `FOLIO_DEV` | | `1` logs emails instead of sending them when SMTP is not configured |
| `FOLIO_OPERATOR_NAME` | `The operator` | Name used in invites and share emails |
| `FOLIO_OPERATOR_EMAIL` | | The operator's own address: artifacts shared with it appear on the operator dashboard |
| `FOLIO_DEFAULT_QUOTA_BYTES` | `209715200` | Storage per member (all versions) |
| `FOLIO_MAIL_GLOBAL_PER_DAY` | `100` | All emails per UTC day |
| `FOLIO_MAIL_LOGIN_PER_ADDRESS_HOUR`, `_DAY` | `3`, `10` | Sign-in links per address |
| `FOLIO_MAIL_LOGIN_PER_IP_HOUR` | `10` | Sign-in requests per client IP |
| `FOLIO_MAIL_SHARE_PER_SENDER_DAY` | `20` | Share notices per sender |

## MCP tools

Operator (`/mcp` on the private site): `publish_artifact`, `update_artifact`, `get_artifact`,
`list_artifacts`, `delete_artifact`, `get_artifact_data`; with email configured also `share_artifact`,
`unshare_artifact`, `list_shares` and `list_members`.

Members (`/mcp` on the public site, with an agent token from `/me/tokens`): the same artifact and
share tools, limited to their own artifacts.

## HTTP API

`/api/v1` is the MCP tool set as plain JSON over HTTP: the same operations, fields and error
texts. It takes `Authorization: Bearer <token>` only (no cookies, no CORS). On the private site the
token is the operator token; on the public site it is a member's agent token. Responses are
`no-store`. Each token may make 60 writes a minute, counted together with MCP; the 61st is `429`.

| Method and path | Same as MCP tool |
|---|---|
| `GET /api/v1/artifacts?q=` | `list_artifacts` |
| `POST /api/v1/artifacts` | `publish_artifact` (`title`, `html` or `markdown`, `slug`, `public`, `password`, `expires_in_days`, `description`) |
| `GET /api/v1/artifacts/{slug}?version=` | `get_artifact` |
| `PATCH /api/v1/artifacts/{slug}` | `update_artifact` (any of the fields above, plus `share_history`) |
| `DELETE /api/v1/artifacts/{slug}` | `delete_artifact` |
| `GET /api/v1/artifacts/{slug}/data` | `get_artifact_data` |
| `DELETE /api/v1/artifacts/{slug}/data` | clears saved data |
| `GET /api/v1/artifacts/{slug}/shares` | `list_shares` |
| `POST /api/v1/artifacts/{slug}/shares` (`{"email"}`) | `share_artifact` |
| `DELETE /api/v1/artifacts/{slug}/shares/{email}` | `unshare_artifact` |

The share endpoints exist only when email is configured. Errors are `{"error": "…"}` with 401
(no or wrong token), 403 (not allowed, e.g. a member making an artifact public), 404, 413 (too
large or over quota), 400 or 429.

## Command line

The `folio` binary is also a client. With no arguments (or `folio serve`) it runs the server; any
other command talks to a folio over the API. Download archives for Linux, macOS and Windows (amd64,
arm64) and `SHA256SUMS` from the GitHub release.

```sh
folio login                      # asks for the URL and token (not echoed); saves ~/.config/folio/config, mode 0600
folio publish page.html --public --description "Quarterly numbers" --expires 7d
cat page.html | folio publish - --title "From a pipe"
folio update SLUG page.html      # new version; also --title --public=false --password p --description d
folio list [QUERY] [--starred]   # starred first; ★ marks your stars
folio get SLUG [--html]
folio delete SLUG [--yes]
folio share SLUG EMAIL | unshare SLUG EMAIL | shares SLUG
folio publish notes.md           # .md and .markdown files are Markdown; --markdown for stdin
folio data SLUG [--clear]        # saved data of one of your artifacts
```

Credentials come from `FOLIO_URL` and `FOLIO_TOKEN` when set, else from `folio login`. Use the
private site URL with the operator token, or the public site URL with an agent token. Every command
takes `--json`. `publish` prints the link; the title defaults to the page's `<title>`.

## Markdown and download

Agents (`markdown` instead of `html`), the API, the CLI (`.md` files) and the web publish form can
publish Markdown. folio stores the source and renders it on the server as a readable document:
GitHub-flavoured Markdown (tables, task lists, strikethrough, autolinks, footnotes), code coloured
without scripts, light and dark. Raw HTML inside Markdown is shown as text, never run; publish HTML
when you need it. The title defaults to the first `# heading`.

Anyone who can view an artifact can download it as one file: `/a/<slug>/download` (`<slug>.html`;
Markdown rendered) and, for Markdown, `/a/<slug>/download.md` (the source). Downloads follow the
same access rules as viewing and never contain saved data.

## Saved data

An HTML artifact's scripts can keep small JSON values on folio, so a checklist or form remembers
what was entered:

```js
if (window.folio) {
  await folio.data.set("ticks", [1, 3]);
  const ticks = await folio.data.get("ticks");   // null when unset
  const everything = await folio.data.all();       // { key: value, ... }
  await folio.data.delete("ticks");
  folio.data.canWrite;                             // false for read-only viewers
}
```

- One shared copy per artifact, for all its versions. At most 200 keys, 16 KB per value and 64 KB
  in total; 60 writes a minute per person and artifact.
- **Who can write:** the artifact's owner and signed-in people it is shared with. Everyone else who
  can view it (public visitors) can only read. Unsharing, disabling the owner or deleting the
  artifact ends writing at once.
- **How:** folio adds a small script and a key to the page when it is served. The key works for that
  one artifact only, expires after 12 hours, and is checked again on every request; the page still
  runs in a sandbox and never sees cookies. Downloads and Markdown documents carry neither.
- Owners see and clear it on the artifact's page; agents read it with `get_artifact_data`
  (`GET /api/v1/artifacts/{slug}/data`, `folio data SLUG`). Agents read but do not write it.
- The operator never sees a member's saved data.

## Link previews

The public viewer of an artifact that is public, has no password and is not locked private carries
`og:` and `twitter:` tags (title, description, a generic folio image, URL), so pasting its link into
a chat shows a card. Private, shared, password-protected and locked artifacts, version pages, the
password page and the private site have none. The description is the artifact's optional
`description` (at most 300 characters; MCP, API and CLI), else the page's
`<meta name="description">`; it is never generated.

## Analytics

folio counts views of each artifact: daily views, approximate unique visitors, referring domains
and a phone/desktop split. A view is a successful open of the viewer page (`/a/SLUG/` or a version
page), including your own; `/raw`, downloads, password and sign-in pages, and requests from bots
and link-preview fetchers are not counted.

- No cookies and no stored IP addresses or User-Agents, and no per-visit rows. Unique visitors come
  from a hash under a random key held only in memory and replaced every UTC midnight and on every
  restart, so visitors cannot be linked across days.
- Only daily totals are kept, until the artifact is deleted. Counts are flushed every minute and on
  shutdown (a crash can lose up to a minute).
- The referrer is the domain only; folio's own sites count as direct and at most 20 domains per
  artifact per day are kept (the rest count as "other").
- Owners see their own counts on the artifact page and in the list; the operator also sees counts
  for members' artifacts, never their content. Members are told on their Settings page.
- Agents: MCP `get_artifact_stats`, `GET /api/v1/artifacts/SLUG/stats`, and `folio stats SLUG`
  return 30 days of daily rows plus totals.
- **Overview:** the operator's **Analytics** tab (everyone, or one owner) and each member's
  `/me/analytics` (their own pages only) show total views, visitors, a daily chart, the top pages
  and referrers and the device split over 7, 30 or 90 days. Visitors there are summed per page and
  day, so one person opening two pages counts twice.

## Stars and cleanup

- Star any page you can open from your dashboard: your own, and (for members) pages shared with
  you. Stars are personal: nobody else sees them. Starred pages come first; the **Starred** button
  filters the list.
- Agents see your stars (`starred` in `list_artifacts`, `starred_only`; `GET
  /api/v1/artifacts?starred=1`; `folio list --starred`) but cannot change them.
- Pages are kept forever by default. Choose "Delete after 7, 30 or 90 days" when publishing on the
  web, or `expires_in_days` / `--expires` from an agent or the CLI. The page shows when it will be
  deleted; expired pages stop being served at once and are removed a week later.
- **Starring your own page keeps it:** its expiry is removed. Unstarring does not bring it back.
  Someone else's star (the operator's, or a share recipient's) never changes an expiry.

## Landing page

The public site's `/` explains folio to the people you invite, with screenshots and a **Sign in**
button (or **Your pages** when signed in). It runs no scripts and shows no artifacts or account
data. Without member features it says the site is private. `scripts/landing-shots` regenerates its
screenshots from demo content.

## License

MIT. Embedded third-party components are listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
