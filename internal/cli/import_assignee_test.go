package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// velo project import says which issues it left unassigned.
func TestProjectImportPrintsUnassigned(t *testing.T) {
	_, url, tok := importServer(t)
	p := filepath.Join(t.TempDir(), "b.json")
	body := `{"project":{"key":"ASG","name":"Assign"},"issues":[{"identifier":"O-1","title":"t","assignee":"nobody@elsewhere.dev"}]}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error {
		return Run([]string{"project", "import", p, "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, "(ASG)") || !strings.Contains(out, "Left unassigned (no enabled user has that email): ASG-1: nobody@elsewhere.dev") {
		t.Fatalf("import: %q %v", out, err)
	}
}
