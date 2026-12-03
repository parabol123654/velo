package mcp

import (
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// nullTestIssue makes VELO-2, a sub-issue of VELO-1 with every field that
// update_issue can change set to a non-default value.
func nullTestIssue(t *testing.T) (*db.Store, func(args string) qaLabelResp) {
	t.Helper()
	api, st := newMCPTestAPI(t)
	admin, err := st.AuthenticatePassword("agent@velo.dev", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.GetProject("VELO")
	if err != nil {
		t.Fatal(err)
	}
	lb, err := st.CreateLabel(p.ID, "keep-label", "")
	if err != nil {
		t.Fatal(err)
	}
	cy, err := st.CreateCycle(p.ID, "Sprint 1", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "VELO", Title: "Parent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(admin.ID, db.CreateIssueInput{
		ProjectRef: "VELO", ParentRef: "VELO-1", Title: "Keep me", Description: "keep this text",
		Priority: 3, AssigneeID: admin.ID, CycleID: cy.ID, LabelIDs: []string{lb.ID},
	}); err != nil {
		t.Fatal(err)
	}
	return st, func(args string) qaLabelResp {
		return qaLabelServe(t, api,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"update_issue","arguments":{"ref":"VELO-2",`+args+`}}}`)[0]
	}
}

// null means "keep" for every update_issue field, as over HTTP.
func TestUpdateIssueNullKeepsFields(t *testing.T) {
	for _, field := range []string{"title", "description", "state", "priority", "parent", "assignee", "cycle", "labels"} {
		t.Run(field, func(t *testing.T) {
			st, update := nullTestIssue(t)
			before, err := st.GetIssue("VELO-2")
			if err != nil {
				t.Fatal(err)
			}
			if r := update(`"` + field + `":null`); r.Result.IsError {
				t.Fatalf("%s:null gave an error: %s", field, qaText(r))
			}
			after, err := st.GetIssue("VELO-2")
			if err != nil {
				t.Fatal(err)
			}
			if after.Title != before.Title || after.Description != before.Description ||
				after.StateID != before.StateID || after.Priority != before.Priority ||
				after.ParentID != before.ParentID || after.AssigneeID != before.AssigneeID ||
				after.CycleID != before.CycleID || labelIDs(after) != labelIDs(before) {
				t.Errorf("%s:null changed the issue:\nbefore %+v\nafter  %+v", field, before, after)
			}
		})
	}
}

// An empty string still clears assignee, cycle and parent.
func TestUpdateIssueEmptyStringClears(t *testing.T) {
	st, update := nullTestIssue(t)
	if r := update(`"assignee":"","cycle":"","parent":""`); r.Result.IsError {
		t.Fatalf("clearing gave an error: %s", qaText(r))
	}
	iss, err := st.GetIssue("VELO-2")
	if err != nil {
		t.Fatal(err)
	}
	if iss.AssigneeID != "" || iss.CycleID != "" || iss.ParentID != "" {
		t.Errorf("not cleared: assignee=%q cycle=%q parent=%q", iss.AssigneeID, iss.CycleID, iss.ParentID)
	}
}

func labelIDs(iss *db.Issue) string {
	ids := make([]string, 0, len(iss.Labels))
	for _, l := range iss.Labels {
		ids = append(ids, l.ID)
	}
	return strings.Join(ids, ",")
}
