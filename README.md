# folio

Self-hosted artifacts for AI agents. An agent publishes a single-file HTML page through MCP and gets
back a link. Artifacts are private by default, can be made public, and can have a password, an
expiry and version history.

> Early development. The configuration below is stable enough to try. A fuller self-hosting guide
> will follow.

## Run it

```sh
go run ./cmd/folio
# private site on http://127.0.0.1:8080, MCP disabled until a token is set
```

or with the container image:

```sh
docker run -p 127.0.0.1:8080:8080 -v folio-data:/data \
  -e FOLIO_OPERATOR_TOKEN="$(openssl rand -base64 32)" ghcr.io/varomnrg/folio:latest
```

Then point an MCP client at `http://127.0.0.1:8080/mcp` with `Authorization: Bearer <token>`.

## Two sites

- **Private** (`FOLIO_PRIVATE_ADDR`) is the operator surface: dashboard, MCP and every artifact,
  including old versions. Expose it only on a network you trust.
- **Public** (`FOLIO_PUBLIC_ADDR`, optional) serves artifacts marked public. With email
  configured it also hosts **members**: friends the operator invites by email. They sign in with an
  emailed link, manage their own artifacts and agent tokens at `/me`, and connect agents to the
  public `/mcp`. It never serves operator functions.

## Members and sharing

- **Invite only.** The operator invites an email and a handle from **Friends**; the handle is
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

Artifact HTML runs in a sandboxed iframe with an opaque origin. It cannot read the site's cookies
or call the dashboard.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `FOLIO_DATA_DIR` | `./data` | Directory holding `folio.db` (SQLite) |
| `FOLIO_PRIVATE_ADDR` | `127.0.0.1:8080` | Private listener |
| `FOLIO_PRIVATE_BASE_URL` | `http://localhost:8080` | Origin of the private site, used for links and the dashboard's origin check |
| `FOLIO_PUBLIC_ADDR` | *(off)* | Public listener |
| `FOLIO_PUBLIC_BASE_URL` | | Origin of the public site; required with `FOLIO_PUBLIC_ADDR` |
| `FOLIO_OPERATOR_TOKEN` or `FOLIO_OPERATOR_TOKEN_FILE` | *(off)* | MCP bearer token (32+ characters); MCP is off without it |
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
`list_artifacts`, `delete_artifact`; with email configured also `share_artifact`,
`unshare_artifact`, `list_shares` and `list_members`.

Members (`/mcp` on the public site, with an agent token from `/me/tokens`): the same artifact and
share tools, limited to their own artifacts.

## License

MIT. Embedded third-party components are listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
