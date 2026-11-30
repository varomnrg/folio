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
- **Public** (`FOLIO_PUBLIC_ADDR`, optional) serves only artifacts marked public. It has no
  dashboard and no MCP.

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

## MCP tools

`publish_artifact`, `update_artifact`, `get_artifact`, `list_artifacts`, `delete_artifact`.

## License

MIT. Embedded third-party components are listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
