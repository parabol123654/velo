package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

// The commands that change issues, and search, print the API's answer with
// --json, so an agent need not parse text (Known gap 30).
func TestIssueCommandsPrintJSON(t *testing.T) {
	url, tok := hintServer(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := captureStdout(t, func() error { return Run(append(args, "--url", url, "--token", tok)) })
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}
	object := func(args ...string) map[string]any {
		t.Helper()
		out := run(args...)
		var v map[string]any
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("%v: not JSON: %v\n%s", args, err, out)
		}
		return v
	}

	if v := object("issue", "create", "--project", "DEV", "--title", "Second", "--desc", "- [ ] write it", "--json"); v["identifier"] != "DEV-2" {
		t.Errorf("create --json: %v", v)
	}
	if v := object("issue", "update", "DEV-2", "--title", "Second!", "--json"); v["title"] != "Second!" {
		t.Errorf("update --json: %v", v)
	}
	if v := object("issue", "check", "DEV-2", "write it", "--json"); !strings.Contains(v["description"].(string), "[x]") {
		t.Errorf("check --json: %v", v)
	}
	if v := object("issue", "comment", "DEV-2", "hello", "--json"); v["body"] != "hello" {
		t.Errorf("comment --json: %v", v)
	}
	if v := object("issue", "next", "--project", "DEV", "--json"); v["identifier"] == nil {
		t.Errorf("next --json: %v", v)
	}
	if v := object("issue", "claim", "DEV-2", "--json"); v["assignee_name"] != "Admin" {
		t.Errorf("claim --json: %v", v)
	}
	var hits []map[string]any
	if out := run("search", "Second", "--json"); json.Unmarshal([]byte(out), &hits) != nil || len(hits) != 1 || hits[0]["identifier"] != "DEV-2" {
		t.Errorf("search --json: %s", out)
	}
	if out := run("search", "nothing-matches-this", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("search --json with no hits: %q, want []", out)
	}
	// No issue waiting: null, not text.
	run("issue", "claim", "DEV-1")
	if out := run("issue", "next", "--project", "DEV", "--json"); strings.TrimSpace(out) != "null" {
		t.Errorf("next --json with nothing waiting: %q, want null", out)
	}
}

// search reads its query by position too: a flag there is refused, not
// searched for.
func TestSearchFlagBeforeTheQuery(t *testing.T) {
	err := runErr(t, "search", "--json", "Second", "--url", unreachableURL)
	if err == nil || !strings.Contains(err.Error(), "first") || strings.Contains(err.Error(), "/api/") {
		t.Fatalf("search --json QUERY: %v, want it refused before a request", err)
	}
}

// A text query that starts with "-" but is not one of search's flags is
// searched for.
func TestSearchQueryStartingWithADash(t *testing.T) {
	url, tok := hintServer(t)
	out, err := captureStdout(t, func() error {
		return Run([]string{"search", "-v flag crash", "--json", "--url", url, "--token", tok})
	})
	if err != nil || strings.TrimSpace(out) != "[]" {
		t.Fatalf("search \"-v flag crash\": %q %v", out, err)
	}
}
