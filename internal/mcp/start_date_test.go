package mcp

import "testing"

// Timeline: start_date on create_issue and update_issue, and in their schemas.
func TestMCPStartDate(t *testing.T) {
	api, st := newMCPTestAPI(t)
	if _, err := dispatchTool(api, "create_issue", map[string]any{"project": "VELO", "title": "x", "start_date": "2026-12-01", "due_date": "2026-12-31"}); err != nil {
		t.Fatal(err)
	}
	if iss, err := st.GetIssue("VELO-1"); err != nil || iss.StartDate != "2026-12-01" {
		t.Fatalf("created: %+v %v", iss, err)
	}
	if _, err := dispatchTool(api, "update_issue", map[string]any{"ref": "VELO-1", "start_date": "2026-12-10"}); err != nil {
		t.Fatal(err)
	}
	if _, err := dispatchTool(api, "update_issue", map[string]any{"ref": "VELO-1", "title": "y"}); err != nil {
		t.Fatal(err)
	}
	if iss, _ := st.GetIssue("VELO-1"); iss.StartDate != "2026-12-10" {
		t.Fatalf("start date after updates = %q", iss.StartDate)
	}
	if _, err := dispatchTool(api, "update_issue", map[string]any{"ref": "VELO-1", "start_date": "2027-01-01"}); err == nil {
		t.Fatal("update_issue accepted a start after the due date")
	}
	if _, err := dispatchTool(api, "update_issue", map[string]any{"ref": "VELO-1", "start_date": ""}); err != nil {
		t.Fatal(err)
	}
	if iss, _ := st.GetIssue("VELO-1"); iss.StartDate != "" {
		t.Fatalf("cleared start date = %q", iss.StartDate)
	}
	for _, d := range toolDefinitions() {
		name, _ := d["name"].(string)
		if name != "create_issue" && name != "update_issue" {
			continue
		}
		props := d["inputSchema"].(map[string]any)["properties"].(map[string]any)
		if _, ok := props["start_date"]; !ok {
			t.Errorf("%s has no start_date property", name)
		}
	}
}
