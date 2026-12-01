package web

// guide is the "Connect your agent" data: the site's MCP and API addresses and, only on the response
// that created a token, the token itself. Snippets are built in the template so the token is
// HTML-escaped like everything else.
type guide struct {
	Base     string // site origin, e.g. https://folio.example
	MCPURL   string // Base + "/mcp"
	Token    string // shown once; empty means "<your token>" placeholders
	Operator bool   // the private site (operator token)
}

func guideData(base, token string, operator bool) guide {
	return guide{Base: base, MCPURL: base + "/mcp", Token: token, Operator: operator}
}

// Tok is the token for snippets, or a placeholder.
func (g guide) Tok() string {
	if g.Token != "" {
		return g.Token
	}
	return "<your-token>"
}
