# Self-hosting folio

folio is one Go binary (or one container image) with one SQLite database. This guide runs it on a
Linux server with Docker, HTTPS on a public hostname, and email sign-in for the people you invite.
For a laptop-only setup, the README's quick start is enough.

## 1. The two sites

folio listens on two addresses:

| Site | Listener | Serves | Who reaches it |
|---|---|---|---|
| **Private** | `FOLIO_PRIVATE_ADDR` (container `:8080`) | Your dashboard, your MCP and API, every artifact | Only you: localhost, a VPN, or a private network |
| **Public** | `FOLIO_PUBLIC_ADDR` (container `:8081`) | Public artifacts, members' sign-in, `/me`, members' MCP and API | The internet, through a reverse proxy with HTTPS |

Never publish the private site on the internet: anyone with network access to it still needs the
operator token for MCP and the API, but the dashboard trusts its network.

## 2. DNS and HTTPS

Point a hostname (for example `folio.example.com`) at the server and let a reverse proxy terminate
HTTPS and forward to the public listener. The example in [`deploy/`](../deploy) uses Caddy, which
gets certificates automatically:

```sh
cd deploy
cp folio.env.example folio.env       # edit the hostnames, email and SMTP settings
openssl rand -base64 32 > operator-token
docker compose up -d
```

Then open the private site through an SSH tunnel (`ssh -L 8080:127.0.0.1:8080 server`) at
<http://127.0.0.1:8080/>, or put it behind your VPN.

Set `FOLIO_PUBLIC_BASE_URL` to the exact public origin (`https://folio.example.com`): folio uses it
for links and for its origin checks, and only issues secure `__Host-` cookies over https. If the
proxy sets a header with the visitor's IP, name it in `FOLIO_PUBLIC_CLIENT_IP_HEADER` (the example
has Caddy set `X-Real-IP`; behind Cloudflare use `Cf-Connecting-IP`). Only name a header your proxy
always overwrites. It feeds password and sign-in rate limits and the in-memory unique-visitor count.

## 3. Email (members and sharing)

Inviting people and sharing by email need an SMTP account with implicit TLS (port 465). Any
provider works. Set `FOLIO_SMTP_HOST`, `FOLIO_SMTP_USER`, `FOLIO_SMTP_PASSWORD_FILE` and
`FOLIO_MAIL_FROM`, and give the sending domain SPF, DKIM and DMARC records as your provider
describes. Without SMTP, folio works for you alone and member features stay off.

Email limits (`FOLIO_MAIL_*`) keep folio from becoming a spam source; the defaults suit a small
group.

## 4. Backups

Everything lives in the data directory (`/data` in the container): `folio.db` and its WAL files.
The simplest consistent backup is:

```sh
docker compose stop folio
tar -C /var/lib/docker/volumes/deploy_folio-data/_data -czf folio-$(date +%F).tgz .
docker compose start folio
```

A few seconds of downtime a night is usually fine. Restore by putting the files back into an empty
volume before starting folio. Keep the operator token with the backup.

## 5. Upgrading

Images are tagged by version (`1.2.3`, `1.2`, `1`). The `1` tag follows every compatible release;
pin an exact version if you prefer to upgrade deliberately:

```sh
docker compose pull && docker compose up -d
```

Database migrations run automatically on start and only add to the schema. Read
[CHANGELOG.md](../CHANGELOG.md) before a major version.

## 6. Verifying the image

Release images are signed with the key in [`cosign.pub`](cosign.pub) (no transparency-log entry):

```sh
cosign verify --key docs/cosign.pub --insecure-ignore-tlog=true ghcr.io/varomnrg/folio:1.0.0
```

The CLI archives on each GitHub release come with a `SHA256SUMS` file:
`sha256sum -c --ignore-missing SHA256SUMS`.

## 7. First steps

1. Connect your agent to the private `/mcp` with the operator token (README, "Connect your agent").
2. On the dashboard, open **Users** and invite someone. They get an email, sign in, and find their
   own guide for connecting their agent.
3. Publish something, make it public, and paste the public link into a chat to see the preview.
