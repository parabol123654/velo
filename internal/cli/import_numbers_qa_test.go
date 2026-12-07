package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// velo project export --format json, delete, velo project import keeps every
// issue's KEY-N, the gap included; the next issue continues after the
// highest number; importing the file again is refused with a 409 and a
// nonzero exit, leaving the project as it was.
func TestQAProjectExportImportKeepsNumbersCLI(t *testing.T) {
	st, url, tok := importServer(t)
	users, _ := st.ListUsers()
	admin := users[0].ID
	for _, in := range []db.CreateIssueInput{
		{ProjectRef: "DEV", Title: "one", StateID: "Todo"},
		{ProjectRef: "DEV", Title: "two", StateID: "Backlog", Description: "after DEV-1"},
		{ProjectRef: "DEV", Title: "three (deleted)"},
		{ProjectRef: "DEV", Title: "four", StateID: "Done", ParentRef: "DEV-1"},
	} {
		if _, err := st.CreateIssue(admin, in); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DeleteIssue("DEV-3"); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error {
		return Run([]string{"project", "export", "DEV", "--format", "json", "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, `"number": 4`) && !strings.Contains(out, `"number":4`) {
		t.Fatalf("export: %v %q", err, out)
	}
	file := filepath.Join(t.TempDir(), "dev.json")
	if err := os.WriteFile(file, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	p, _ := st.GetProject("DEV")
	if _, _, err := st.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	out, err = captureStdout(t, func() error {
		return Run([]string{"project", "import", file, "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, "Imported project Dev (DEV)") {
		t.Fatalf("import: %v %q", err, out)
	}
	for ref, title := range map[string]string{"DEV-1": "one", "DEV-2": "two", "DEV-4": "four"} {
		if iss, err := st.GetIssue(ref); err != nil || iss.Title != title {
			t.Errorf("%s = %v %v, want %q", ref, iss, err, title)
		}
	}
	if iss, _ := st.GetIssue("DEV-4"); iss != nil && iss.ParentIdentifier != "DEV-1" {
		t.Errorf("DEV-4 parent %q, want DEV-1", iss.ParentIdentifier)
	}
	if _, err := st.GetIssue("DEV-3"); err == nil {
		t.Error("DEV-3 exists; it was deleted before the export")
	}
	_, err = captureStdout(t, func() error {
		return Run([]string{"project", "import", file, "--url", url, "--token", tok})
	})
	if err == nil || !strings.Contains(err.Error(), "409") {
		t.Errorf("second import: %v, want an API 409 error", err)
	}
	if iss, err := st.CreateIssue(admin, db.CreateIssueInput{ProjectRef: "DEV", Title: "new"}); err != nil || iss.Identifier != "DEV-5" {
		t.Errorf("next issue %v %v, want DEV-5", iss, err)
	}
}
