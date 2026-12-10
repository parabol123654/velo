package cli

import (
	"strings"
	"testing"
)

// Timeline: --start on velo issue create and update; issue show prints it.
func TestIssueStartFlag(t *testing.T) {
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
	run("issue", "create", "--project", "DEV", "--title", "dated", "--start", "2026-12-01", "--due", "2026-12-31")
	if iss, err := st.GetIssue("DEV-1"); err != nil || iss.StartDate != "2026-12-01" {
		t.Fatalf("created: %+v %v", iss, err)
	}
	run("issue", "update", "DEV-1", "--start", "2026-12-05")
	if iss, _ := st.GetIssue("DEV-1"); iss.StartDate != "2026-12-05" || iss.DueDate != "2026-12-31" {
		t.Fatalf("updated: start %q due %q", iss.StartDate, iss.DueDate)
	}
	if out := run("issue", "show", "DEV-1"); !strings.Contains(out, "Start: 2026-12-05") {
		t.Fatalf("issue show lacks the start date:\n%s", out)
	}
	run("issue", "update", "DEV-1", "--start", "")
	if iss, _ := st.GetIssue("DEV-1"); iss.StartDate != "" {
		t.Fatalf("cleared start date = %q", iss.StartDate)
	}
	if _, err := captureStdout(t, func() error {
		return Run([]string{"issue", "update", "DEV-1", "--start", "2027-01-01", "--url", url, "--token", tok})
	}); err == nil {
		t.Fatal("a start after the due date was accepted")
	}
}
