# folio agent guide

Use this guide to help a human understand, set up, or troubleshoot folio, and to use folio well
yourself. Canonical documentation: https://github.com/varomnrg/folio#readme. If something here
and the server's own MCP instructions disagree, trust the server: it describes the version that
is running.

This guide was served by the folio at {{.Base}}. Its addresses below are this site's.

## What folio is

folio turns what an agent makes into a link. You publish one self-contained HTML page or one
Markdown document; folio stores it, keeps every version, and returns a URL the human can open on
any device, share, and come back to. Artifacts are **private by default**. Pages run in a
locked-down sandbox, so they cannot reach the human's account or other pages.

## Concept model

Teach these in this order:

- **Artifact**: one page, at `/a/<slug>/`. HTML (interactive, sandboxed) or Markdown (rendered as
  a readable document). One file: inline CSS, JS and images, or load them from public URLs.
- **Version**: every update adds one; the link stays the same and always shows the latest.
- **Visibility**: private (only the owner, and people it is shared with) or public (anyone with
  the link). Optional password and expiry.
- **Two sites**: a private site for the operator (the person who runs this folio) and, if
  configured, a public site where invited members sign in by email and public links live.{{if .Public}}
  You are reading the public site's guide.{{else}} You are reading the private site's guide.{{end}}
- **Token**: how an agent authenticates. The operator makes tokens on the private dashboard's
  **Connect** page; a member makes them at `/me/tokens` on the public site. A token works only on
  its own site and is shown once.
- **Saved data**: small JSON values an HTML page keeps on folio (`window.folio.data`), shared by
  everyone who can write to that page; agents read it back.
- **Stars and views**: the human stars pages to pin them; folio counts views without cookies.

## Connect

folio is an MCP server over Streamable HTTP.

- URL: `{{.MCPURL}}`
- Header: `Authorization: Bearer <token>`

Ask the human for a token. {{if .Public}}A member creates one at {{.Base}}/me/tokens.{{else}}The
operator creates one on the Connect page: {{.Base}}/connect.{{end}} Never ask them to paste it into
a shared document, and never print it back.

Claude Code:

```bash
claude mcp add --transport http folio {{.MCPURL}} \
  --header "Authorization: Bearer <token>"
```

Codex and the ChatGPT desktop app:

```bash
export FOLIO_TOKEN="<token>"
codex mcp add folio --url {{.MCPURL}} --bearer-token-env-var FOLIO_TOKEN
```

Cursor (`~/.cursor/mcp.json`):

```json
{ "mcpServers": { "folio": { "url": "{{.MCPURL}}", "headers": { "Authorization": "Bearer <token>" } } } }
```

Claude Desktop cannot send a header itself; use the `mcp-remote` bridge (Node.js 18+). The
step-by-step for every app is on the human's Connect page{{if .Public}} ({{.Base}}/me/tokens){{else}}
({{.Base}}/connect){{end}}.

No MCP? The same operations are a JSON API at `{{.Base}}/api/v1` (same bearer token), and the
`folio` command line (download from https://github.com/varomnrg/folio/releases/latest):

```bash
folio login {{.Base}}       # asks for the token, not echoed
folio publish page.html     # prints the link
```

## Tools

- `publish_artifact`: `title`, and `html` **or** `markdown`; optional `slug`, `description`,
  `expires_in_days`{{if not .Public}}, `public`, `password`{{end}}. Returns the link.
- `update_artifact`: new content or settings for a slug; adds a version when content changes.
- `get_artifact`: metadata and content (`version` for an older one).
- `list_artifacts`: starred first, then newest; `query`, `starred_only`. `starred` marks the
  human's stars.
- `delete_artifact`: permanent. Confirm with the human first.
- `get_artifact_data`: what a page saved (ticks, answers).
- `get_artifact_stats`: views over the last 30 days.
- `share_artifact`, `unshare_artifact`, `list_shares`: share a private artifact with an email
  address (when this folio sends email).{{if not .Public}}
- `list_members`: the people invited to this folio.{{end}}

## Make good artifacts

- **One self-contained file.** Inline the CSS and JS. There is no file upload: use inline SVG or
  data URIs for images, or public URLs. Keep it under a few MB.
- **Pick the format.** Markdown for notes, reports and write-ups (tables, task lists, code
  highlighting, footnotes; raw HTML inside Markdown is shown as text). HTML for anything
  interactive or designed.
- **Set a real title** (`<title>` or the first `#` heading) and a short `description`: it is what
  the human sees in lists and link previews.
- **Readable slugs.** Pass `slug` for something the human will come back to; a taken slug gets a
  numeric suffix instead of overwriting.
- **Update, don't republish.** To change a page, `update_artifact` the same slug so the link stays
  the same and the history is kept.
- **Phone and dark mode.** Use a viewport meta tag and responsive layout; respect
  `prefers-color-scheme` if you can.
- **Keep forever unless asked.** Only set `expires_in_days` (for example 7, 30 or 90) for
  throwaway pages the human calls temporary. Starring a page removes its expiry.

## Saved data

An HTML page's scripts can keep small JSON values on folio:

```js
if (window.folio) {
  const all = await folio.data.all();        // { key: value, ... }
  await folio.data.set("item-3", true);      // only when folio.data.canWrite
  await folio.data.get("item-3");
  await folio.data.delete("item-3");
}
```

- `canWrite` is true for the owner and signed-in people it is shared with; everyone else reads.
- One shared copy per artifact: at most 200 keys, 16 KB per value, 64 KB in total; keys up to 100
  characters.
- Not available in downloaded copies: check `window.folio` and keep the page usable without it.
- Read what people entered with `get_artifact_data`.

## Rules for you

- **Do not make an artifact public unless the human explicitly asks.**{{if .Public}} On this
  site you can't: only the member can, on their dashboard.{{end}}
- Do not delete artifacts or saved data without the human's confirmation.
- Do not put secrets, credentials or private data in an artifact the human means to share.
- At most 60 writes a minute per token (MCP and API together). On `429`, wait and retry.
- Errors tell you what to do (for example "too large", "quota exceeded", "not yours"); read them
  instead of retrying blindly.
- Give the human the link folio returns; do not construct URLs yourself.
- Do not invent tools, parameters or CLI flags. Check the tool list the server sends.

## Troubleshooting

- **401**: wrong or missing token, a revoked or expired token, or a token from the other site.
  The human can make a new one{{if .Public}} at {{.Base}}/me/tokens{{else}} at {{.Base}}/connect{{end}}.
- **403 on public**: members' agents cannot make pages public; the member does it on the dashboard.
- **413**: the page is too large or the account's storage quota is full.
- **The page looks broken**: it must be one file. External scripts and styles load only from
  public URLs, and the sandbox blocks access to cookies, storage on folio's origin and
  top-level navigation.
- **"Sign in to open this"**: the link is private; the person must be the owner or have it shared
  with them, and sign in with that email.
