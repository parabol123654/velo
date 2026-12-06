package cli

import (
	"strings"
	"testing"
)

// noSavedConfig points the CLI's config lookup at an empty directory and
// clears VELO_URL/VELO_TOKEN, so a test that forgets --url can never reach
// the user's saved server and token.
func noSavedConfig(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("VELO_URL", "")
	t.Setenv("VELO_TOKEN", "")
}

// #5: --due on velo issue create and update; issue show prints it.
func TestIssueDueFlag(t *testing.T) {
	noSavedConfig(t)
	st, url, tok := importServer(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := captureStdout(t, func() error {
			return Run(append(args, "--url", url, "--token", tok))
		})
		if err != nil {
			t.Fatalf("velo %v: %v", args, err)
		}
		return out
	}
	run("issue", "create", "--project", "DEV", "--title", "dated", "--due", "2026-12-31")
	if iss, err := st.GetIssue("DEV-1"); err != nil || iss.DueDate != "2026-12-31" {
		t.Fatalf("created: %+v %v", iss, err)
	}
	run("issue", "update", "DEV-1", "--due", "2027-01-15")
	if iss, _ := st.GetIssue("DEV-1"); iss.DueDate != "2027-01-15" {
		t.Fatalf("updated due date = %q", iss.DueDate)
	}
	if out := run("issue", "show", "DEV-1"); !strings.Contains(out, "Due: 2027-01-15") {
		t.Fatalf("issue show lacks the due date:\n%s", out)
	}
	run("issue", "update", "DEV-1", "--due", "")
	if iss, _ := st.GetIssue("DEV-1"); iss.DueDate != "" {
		t.Fatalf("cleared due date = %q", iss.DueDate)
	}
	if _, err := captureStdout(t, func() error {
		return Run([]string{"issue", "update", "DEV-1", "--due", "2026-02-30", "--url", url, "--token", tok})
	}); err == nil {
		t.Fatal("an invalid --due was accepted")
	}
}
