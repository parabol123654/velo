package mcp

import (
	"strings"
	"testing"
)

// An integer argument that is not an integer is an error naming it, not
// dropped: list_issues with priority "urgent" must not list every issue, and
// a priority out of range reaches the server's 400.
func TestMCPRejectsBadIntegerArguments(t *testing.T) {
	api, _ := newMCPTestAPI(t)
	for _, args := range []map[string]any{
		{"priority": "urgent"},
		{"priority": "3"},
		{"priority": 2.5},
		{"limit": "ten"},
	} {
		if text, err := dispatchTool(api, "list_issues", args); err == nil {
			t.Fatalf("list_issues %v: no error\n%s", args, text)
		}
	}
	if _, err := dispatchTool(api, "list_issues", map[string]any{"priority": 7.0}); err == nil || !strings.Contains(err.Error(), "priority") {
		t.Fatalf("list_issues priority 7: want the server's error about priority, got %v", err)
	}
	if _, err := dispatchTool(api, "list_issues", map[string]any{"priority": 3.0}); err != nil {
		t.Fatalf("list_issues priority 3: %v", err)
	}
	if _, err := dispatchTool(api, "create_issue", map[string]any{"project": "VELO", "title": "x", "priority": "high"}); err == nil {
		t.Fatal("create_issue with priority \"high\": no error")
	}
}
