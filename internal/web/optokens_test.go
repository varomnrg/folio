package web_test

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

var opSecretRE = regexp.MustCompile(`value="(folio_op_[A-Za-z0-9_-]+)"`)

func (e *env) opToken(name, days string) string {
	e.t.Helper()
	r := do(e.t, nil, "POST", e.private.URL+"/connect", url.Values{"action": {"create"}, "name": {name}, "days": {days}}, map[string]string{"Origin": e.private.URL})
	m := opSecretRE.FindStringSubmatch(r.body)
	if r.status != 200 || m == nil {
		e.t.Fatalf("create operator token: %d", r.status)
	}
	return m[1]
}

// S72: the operator creates agent tokens on the dashboard; they work like the startup token, only
// on the private site, and can be regenerated and revoked.
func TestS72_OperatorDashboardTokens(t *testing.T) {
	e := newEnv(t)
	tok := e.opToken("laptop", "0")
	// Shown once, with the guide filled in; listed afterwards without the secret.
	r := get(t, e.private.URL+"/connect")
	if !strings.Contains(r.body, "laptop") || strings.Contains(r.body, tok) {
		t.Fatal("token list wrong or secret shown again")
	}
	// Works on the private MCP and API.
	if s := mcpStatus(t, e.private.URL+"/mcp", tok); s != 200 {
		t.Fatalf("private MCP: %d", s)
	}
	if r := do(t, nil, "GET", e.private.URL+"/api/v1/artifacts", nil, map[string]string{"Authorization": "Bearer " + tok}); r.status != 200 {
		t.Fatalf("private API: %d", r.status)
	}
	// Never on the public site.
	if s := mcpStatus(t, e.public.URL+"/mcp", tok); s != 401 {
		t.Fatalf("public MCP with operator token: %d", s)
	}
	if r := do(t, nil, "GET", e.public.URL+"/api/v1/artifacts", nil, map[string]string{"Authorization": "Bearer " + tok}); r.status != 401 {
		t.Fatalf("public API with operator token: %d", r.status)
	}
	// A member token is not an operator token.
	b := e.member("a@example.test", "andi")
	mt := b.token("agent", "0")
	if s := mcpStatus(t, e.private.URL+"/mcp", mt); s != 401 {
		t.Fatalf("member token on private MCP: %d", s)
	}
	// Creating needs the dashboard's origin.
	if r := do(t, nil, "POST", e.private.URL+"/connect", url.Values{"action": {"create"}, "name": {"x"}}, map[string]string{"Origin": "null"}); r.status != 403 {
		t.Fatalf("cross-origin create: %d", r.status)
	}
	// Regenerate replaces the secret; revoke ends it.
	id := regexp.MustCompile(`name="id" value="([0-9]+)"`).FindStringSubmatch(get(t, e.private.URL+"/connect").body)[1]
	r = do(t, nil, "POST", e.private.URL+"/connect", url.Values{"action": {"regenerate"}, "id": {id}, "name": {"laptop"}}, map[string]string{"Origin": e.private.URL})
	tok2 := opSecretRE.FindStringSubmatch(r.body)[1]
	if s := mcpStatus(t, e.private.URL+"/mcp", tok); s != 401 {
		t.Fatalf("old secret after regenerate: %d", s)
	}
	if s := mcpStatus(t, e.private.URL+"/mcp", tok2); s != 200 {
		t.Fatalf("new secret: %d", s)
	}
	do(t, nil, "POST", e.private.URL+"/connect", url.Values{"action": {"revoke"}, "id": {id}}, map[string]string{"Origin": e.private.URL})
	if s := mcpStatus(t, e.private.URL+"/mcp", tok2); s != 401 {
		t.Fatalf("revoked token: %d", s)
	}
	// Expiry.
	exp := e.opToken("short", "30")
	e.clock.add(31 * 24 * time.Hour)
	if s := mcpStatus(t, e.private.URL+"/mcp", exp); s != 401 {
		t.Fatalf("expired token: %d", s)
	}
	// The startup token keeps working.
	if s := mcpStatus(t, e.private.URL+"/mcp", token); s != 200 {
		t.Fatalf("startup token: %d", s)
	}
}
