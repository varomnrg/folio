# Third-party notices

folio is MIT-licensed. It embeds the following third-party files, vendored by `scripts/vendor-ui-sdk`
from exact npm releases (see `internal/web/static/vendor/MANIFEST`). Their full license texts are in
`internal/web/static/vendor/licenses/`.

| Component | Version | License | Used for |
|---|---|---|---|
| [ui-sdk](https://github.com/vercel-labs/ui) `@ui-sdk/web` | 0.1.0-beta.20 | Apache-2.0 | dialog, menu, switch, tabs and toast elements; base theme stylesheet |
| [Geist Mono](https://github.com/vercel/geist-font) (`geist`) | 1.9.2 | SIL Open Font License 1.1 | interface font |
| [Lucide](https://github.com/lucide-icons/lucide) (`lucide-static`) | 1.84.0 | ISC | icons |

The binary also compiles in Go modules listed in `go.mod`, each under its own license in its module
source. Those added for Markdown rendering:

| Module | License | Used for |
|---|---|---|
| `github.com/yuin/goldmark`, `github.com/yuin/goldmark-highlighting/v2` | MIT | Markdown rendering |
| `github.com/alecthomas/chroma/v2` | MIT | code colouring |
| `github.com/dlclark/regexp2/v2` | MIT | used by chroma |
