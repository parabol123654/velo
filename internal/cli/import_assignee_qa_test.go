package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// QA: velo project export then import with assignees, through the CLI.
// Assigned issues keep their assignee, a disabled one is printed, an
// unassigned issue prints nothing; a refused import is an error and prints
// no "Left unassigned" line.
func TestQAProjectExportImportAssigneesCLI(t *testing.T) {
	st, url, tok := importServer(t)
	users, _ := st.ListUsers()
	admin := users[0]
	bob, err := st.CreateUserDirect("bob@velo.dev", "Bob", "secret123", "member")
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []db.CreateIssueInput{
		{ProjectRef: "DEV", Title: "a", AssigneeID: admin.ID},
		{ProjectRef: "DEV", Title: "b", AssigneeID: bob.ID},
		{ProjectRef: "DEV", Title: "c"},
		{ProjectRef: "DEV", Title: "d", AssigneeID: bob.ID},
	} {
		if _, err := st.CreateIssue(admin.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	yes := true
	if _, err := st.UpdateUser(admin.ID, bob.ID, db.UpdateUserInput{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	exported, err := captureStdout(t, func() error {
		return Run([]string{"project", "export", "DEV", "--format", "json", "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(exported, `"assignee": "bob@velo.dev"`) && !strings.Contains(exported, `"assignee":"bob@velo.dev"`) {
		t.Fatalf("export: %v %.400s", err, exported)
	}
	bundle := strings.Replace(exported, `"key":"DEV"`, `"key":"CPY"`, 1)
	bundle = strings.Replace(bundle, `"key": "DEV"`, `"key": "CPY"`, 1)
	p := filepath.Join(t.TempDir(), "b.json")
	if err := os.WriteFile(p, []byte(bundle), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error {
		return Run([]string{"project", "import", p, "--url", url, "--token", tok})
	})
	if err != nil {
		t.Fatalf("import: %v %s", err, out)
	}
	want := "Imported project Dev (CPY)\n" +
		"Left unassigned (no enabled user has that email): CPY-2: bob@velo.dev\n" +
		"Left unassigned (no enabled user has that email): CPY-4: bob@velo.dev\n"
	if out != want {
		t.Errorf("output\n%q\nwant\n%q", out, want)
	}
	if iss, _ := st.GetIssue("CPY-1"); iss == nil || iss.AssigneeID != admin.ID {
		t.Errorf("CPY-1: %+v", iss)
	}

	// Same key again: refused, nothing printed about assignees.
	out, err = captureStdout(t, func() error {
		return Run([]string{"project", "import", p, "--url", url, "--token", tok})
	})
	if err == nil || strings.Contains(out, "Left unassigned") || strings.Contains(out, "Imported") {
		t.Errorf("second import: %v %q", err, out)
	}
}
