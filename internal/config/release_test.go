package config

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// S69: the deploy example only names settings folio has, and the docs it points to exist.
func TestS69_DeployExampleUsesRealSettings(t *testing.T) {
	src, err := os.ReadFile("config.go")
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{"FOLIO_PUBLIC_HOST": true} // used by the Caddyfile only
	for _, m := range regexp.MustCompile(`"(FOLIO_[A-Z_]+)"`).FindAllStringSubmatch(string(src), -1) {
		known[m[1]] = true
	}
	for _, f := range []string{"../../deploy/compose.yaml", "../../deploy/folio.env.example", "../../deploy/Caddyfile", "../../docs/self-hosting.md"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range regexp.MustCompile(`FOLIO_[A-Z_]+[A-Z]`).FindAllString(string(b), -1) {
			if !known[name] && name != "FOLIO_MAIL" { // "FOLIO_MAIL_*" in prose
				t.Errorf("%s names unknown setting %s", f, name)
			}
		}
	}
	for _, f := range []string{"../../docs/cosign.pub", "../../CHANGELOG.md", "../../SECURITY.md", "../../docs/dashboard.jpg", "../../docs/viewer.jpg"} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("missing %s", f)
		}
	}
}

// S71: nothing private in the repository: no ticket IDs or personal mail addresses.
func TestS71_NoPrivateReferences(t *testing.T) {
	root, _ := filepath.Abs("../..")
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		t.Skip("not a git checkout")
	}
	// Plane-style ticket keys (uppercase project key, dash, number) and personal mail domains.
	out, err := exec.Command("git", "-C", root, "grep", "-InE", `(^|[^A-Za-z0-9])(LAB|SCM|MKT|INFRA|META)-[0-9]+|@(gmail|yahoo|outlook|hotmail)\.com`,
		"--", ".", ":!*_test.go", ":!go.sum").CombinedOutput()
	if err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			t.Errorf("possible private reference: %s", line)
		}
	}
}
