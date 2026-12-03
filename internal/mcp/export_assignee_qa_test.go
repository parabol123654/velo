package mcp

import (
	"encoding/json"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// QA: MCP export_project (JSON) names each issue's assignee by email, and
// leaves the key out for an unassigned issue.
func TestQAMCPExportProjectAssignee(t *testing.T) {
	api, st := newMCPTestAPI(t)
	users, _ := st.ListUsers()
	if _, err := st.CreateIssue(users[0].ID, db.CreateIssueInput{ProjectRef: "VELO", Title: "mine", AssigneeID: "me"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(users[0].ID, db.CreateIssueInput{ProjectRef: "VELO", Title: "nobody's"}); err != nil {
		t.Fatal(err)
	}
	rs := qaLabelServe(t, api,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"export_project","arguments":{"project":"VELO","format":"json"}}}`,
	)
	if len(rs) != 1 || rs[0].Result.IsError {
		t.Fatalf("responses: %+v", rs)
	}
	var b struct {
		Issues []map[string]any `json:"issues"`
	}
	if err := json.Unmarshal([]byte(qaText(rs[0])), &b); err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	for _, it := range b.Issues {
		got[it["title"].(string)] = it["assignee"]
	}
	if got["mine"] != "agent@velo.dev" || got["nobody's"] != nil {
		t.Errorf("assignees %v", got)
	}
}
