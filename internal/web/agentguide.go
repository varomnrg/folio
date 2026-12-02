package web

import (
	_ "embed"
	"net/http"
	"strings"
	"text/template"
)

// The agent guide is a Markdown page at /agent-guide.md on both sites, written for an AI agent
// helping a human set up and use folio. Each site fills in its own addresses.

//go:embed agentguide.md
var agentGuideSrc string

var agentGuide = template.Must(template.New("agent-guide").Parse(agentGuideSrc))

// AgentGuidePath is where the guide is served.
const AgentGuidePath = "/agent-guide.md"

func agentGuideHandler(base string, public bool) http.HandlerFunc {
	var b strings.Builder
	if err := agentGuide.Execute(&b, map[string]any{"Base": base, "MCPURL": base + "/mcp", "Public": public}); err != nil {
		panic(err)
	}
	body := []byte(b.String())
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Write(body)
	}
}
