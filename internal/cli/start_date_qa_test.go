package cli

import (
	"encoding/json"
	"testing"
)

// QA for --start: bad values fail and change nothing; --json carries it.
func TestQAIssueStartFlagErrorsAndJSON(t *testing.T) {
	noSavedConfig(t)
	st, url, tok := importServer(t)
	run := func(args ...string) (string, error) {
		return captureStdout(t, func() error { return Run(append(args, "--url", url, "--token", tok)) })
	}
	out, err := run("issue", "create", "--project", "DEV", "--title", "d", "--start", "2026-12-01", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Identifier string `json:"identifier"`
		StartDate  string `json:"start_date"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.StartDate != "2026-12-01" {
		t.Fatalf("--json create: %q %v", out, err)
	}
	for _, args := range [][]string{
		{"issue", "create", "--project", "DEV", "--title", "x", "--start", "tomorrow"},
		{"issue", "create", "--project", "DEV", "--title", "x", "--start", "2026-12-02", "--due", "2026-12-01"},
		{"issue", "update", v.Identifier, "--start", "2026-02-30"},
		{"issue", "update", v.Identifier, "--due", "2026-11-30"},
	} {
		if _, err := run(args...); err == nil {
			t.Errorf("velo %v: no error", args)
		}
	}
	if _, err := st.GetIssue("DEV-2"); err == nil {
		t.Fatal("a refused create made DEV-2")
	}
	iss, _ := st.GetIssue(v.Identifier)
	if iss.StartDate != "2026-12-01" || iss.DueDate != "" {
		t.Fatalf("after refused updates: start %q due %q", iss.StartDate, iss.DueDate)
	}
	out, err = run("issue", "update", v.Identifier, "--due", "2026-12-01", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.StartDate != "2026-12-01" {
		t.Fatalf("--json update keeps start: %q %v", out, err)
	}
}
