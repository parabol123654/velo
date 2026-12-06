package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// QA for #5: --due on the CLI: clearing forms, flags that must not touch
// the date, refused values (non-nil error, which main turns into exit 1),
// and the JSON output.
func TestQAIssueDueFlagEdges(t *testing.T) {
	noSavedConfig(t)
	st, url, tok := importServer(t)
	run := func(args ...string) (string, error) {
		t.Helper()
		return captureStdout(t, func() error {
			return Run(append(args, "--url", url, "--token", tok))
		})
	}
	must := func(args ...string) string {
		t.Helper()
		out, err := run(args...)
		if err != nil {
			t.Fatalf("velo %v: %v", args, err)
		}
		return out
	}
	due := func(ref string) string {
		t.Helper()
		iss, err := st.GetIssue(ref)
		if err != nil {
			t.Fatal(err)
		}
		return iss.DueDate
	}

	// create with --due "" makes an undated issue; refused values make none.
	must("issue", "create", "--project", "DEV", "--title", "plain", "--due", "")
	if d := due("DEV-1"); d != "" {
		t.Fatalf("create --due \"\" gave %q", d)
	}
	for _, bad := range []string{"2026-02-30", " 2026-12-31", "2026-12-31T00:00:00Z", "31/12/2026", "２０２６-１２-３１"} {
		if _, err := run("issue", "create", "--project", "DEV", "--title", "bad", "--due", bad); err == nil {
			t.Errorf("create --due %q was accepted", bad)
		}
	}
	if all, _ := st.ListIssues(db.IssueFilter{ProjectRef: "DEV"}); len(all) != 1 {
		t.Fatalf("refused creates made issues: %d", len(all))
	}
	// --due with no value is a usage error.
	if _, err := captureStdout(t, func() error {
		return Run([]string{"issue", "update", "DEV-1", "--url", url, "--token", tok, "--due"})
	}); err == nil {
		t.Error("--due without a value was accepted")
	}

	must("issue", "update", "DEV-1", "--due=2024-02-29")
	if d := due("DEV-1"); d != "2024-02-29" {
		t.Fatalf("--due= form gave %q", d)
	}
	// Other flags leave the date alone.
	must("issue", "update", "DEV-1", "--title", "renamed", "--priority", "2")
	if d := due("DEV-1"); d != "2024-02-29" {
		t.Fatalf("an update without --due changed it to %q", d)
	}
	// A refused value leaves the old one and the other flags in the same call.
	if _, err := run("issue", "update", "DEV-1", "--due", "2025-02-29", "--title", "nope"); err == nil {
		t.Fatal("update --due 2025-02-29 accepted")
	}
	if iss, _ := st.GetIssue("DEV-1"); iss.DueDate != "2024-02-29" || iss.Title != "renamed" {
		t.Fatalf("refused update wrote: %q %q", iss.Title, iss.DueDate)
	}

	// JSON output carries the date; list --q is:overdue finds the past one.
	var shown struct {
		Issue struct {
			DueDate string `json:"due_date"`
		} `json:"issue"`
	}
	if err := json.Unmarshal([]byte(must("issue", "show", "DEV-1", "--json")), &shown); err != nil || shown.Issue.DueDate != "2024-02-29" {
		t.Fatalf("show --json due = %q, %v", shown.Issue.DueDate, err)
	}
	must("issue", "create", "--project", "DEV", "--title", "future", "--due", "9999-12-31")
	var listed []struct {
		Identifier string `json:"identifier"`
		DueDate    string `json:"due_date"`
	}
	if err := json.Unmarshal([]byte(must("issue", "list", "--q", "is:overdue", "--json")), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed) != 1 || listed[0].Identifier != "DEV-1" || listed[0].DueDate != "2024-02-29" {
		t.Fatalf("list --q is:overdue --json = %+v", listed)
	}
	if out, err := run("search", "has:due no:due"); err == nil {
		t.Fatalf("search with contradictory due filters succeeded: %s", out)
	}

	// Clearing: --due "" and --due= both clear; clearing twice is fine.
	must("issue", "update", "DEV-1", "--due", "")
	if d := due("DEV-1"); d != "" {
		t.Fatalf("--due \"\" left %q", d)
	}
	must("issue", "update", "DEV-2", "--due=")
	if d := due("DEV-2"); d != "" {
		t.Fatalf("--due= left %q", d)
	}
	must("issue", "update", "DEV-2", "--due=")
	if out := must("issue", "show", "DEV-2"); strings.Contains(out, "Due:") {
		t.Fatalf("show prints a Due line for an undated issue:\n%s", out)
	}
}
