package mcp

import (
	"strings"
	"testing"
)

// #5: due_date on create_issue and update_issue, and in their schemas.
func TestMCPDueDate(t *testing.T) {
	api, st := newMCPTestAPI(t)
	if _, err := dispatchTool(api, "create_issue", map[string]any{"project": "VELO", "title": "x", "due_date": "2026-12-31"}); err != nil {
		t.Fatal(err)
	}
	if iss, err := st.GetIssue("VELO-1"); err != nil || iss.DueDate != "2026-12-31" {
		t.Fatalf("created: %+v %v", iss, err)
	}
	if _, err := dispatchTool(api, "update_issue", map[string]any{"ref": "VELO-1", "due_date": "2027-01-15"}); err != nil {
		t.Fatal(err)
	}
	if iss, _ := st.GetIssue("VELO-1"); iss.DueDate != "2027-01-15" {
		t.Fatalf("updated due date = %q", iss.DueDate)
	}
	if _, err := dispatchTool(api, "update_issue", map[string]any{"ref": "VELO-1", "title": "y"}); err != nil {
		t.Fatal(err)
	}
	if iss, _ := st.GetIssue("VELO-1"); iss.DueDate != "2027-01-15" {
		t.Fatalf("an update without due_date changed it to %q", iss.DueDate)
	}
	if _, err := dispatchTool(api, "update_issue", map[string]any{"ref": "VELO-1", "due_date": ""}); err != nil {
		t.Fatal(err)
	}
	if iss, _ := st.GetIssue("VELO-1"); iss.DueDate != "" {
		t.Fatalf("cleared due date = %q", iss.DueDate)
	}
	if _, err := dispatchTool(api, "update_issue", map[string]any{"ref": "VELO-1", "due_date": "soon"}); err == nil {
		t.Fatal("update_issue accepted due_date \"soon\"")
	}
	for _, d := range toolDefinitions() {
		name, _ := d["name"].(string)
		if name != "create_issue" && name != "update_issue" {
			continue
		}
		props := d["inputSchema"].(map[string]any)["properties"].(map[string]any)
		if _, ok := props["due_date"]; !ok {
			t.Errorf("%s has no due_date property", name)
		}
	}
	for _, d := range toolDefinitions() {
		if d["name"] == "list_issues" {
			props := d["inputSchema"].(map[string]any)["properties"].(map[string]any)
			if q, _ := props["query"].(map[string]any)["description"].(string); !strings.Contains(q, "|overdue") || !strings.Contains(q, "has:parent|due") {
				t.Errorf("list_issues query description does not mention overdue and has:due: %s", q)
			}
		}
	}
}
