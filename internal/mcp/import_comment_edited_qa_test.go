package mcp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA: an agent reading an imported issue through MCP get_issue sees its
// comments with identical created_at and updated_at, and an edited one as
// edited; bad get_issue input is an error result.
func TestQAMCPImportedCommentNotEdited(t *testing.T) {
	api, st := newMCPTestAPI(t)
	users, _ := st.ListUsers()
	admin := &users[0]
	b := &db.ImportBatch{Source: "qa", Issues: []db.ImportIssue{{ExternalID: "1", Title: "t", Comments: []db.ImportComment{
		{ExternalID: "a", Author: "@a", Body: "dated", CreatedAt: time.Date(2024, 3, 2, 10, 0, 0, 5_000_000, time.FixedZone("ICT", 7*3600))},
		{ExternalID: "b", Body: "undated"},
		{ExternalID: "c", Author: "@c", Body: "to edit", CreatedAt: time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)},
	}}}}
	if _, err := st.ImportIssues(admin.ID, "VELO", b, false); err != nil {
		t.Fatal(err)
	}
	iss, _ := st.GetIssue("VELO-1")
	cs, _ := st.ListComments(iss.ID)
	for _, c := range cs {
		if strings.HasSuffix(c.Body, "to edit") {
			if _, err := st.UpdateComment(admin, c.ID, "edited"); err != nil {
				t.Fatal(err)
			}
		}
	}
	rs := qaLabelServe(t, api,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_issue","arguments":{"ref":"VELO-1"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_issue","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_issue","arguments":{"ref":"VELO-99"}}}`,
	)
	if len(rs) != 3 || rs[0].Result.IsError {
		t.Fatalf("responses: %+v", rs)
	}
	var d struct {
		Comments []struct {
			Body      string `json:"body"`
			CreatedAt string `json:"created_at"`
			UpdatedAt string `json:"updated_at"`
		} `json:"comments"`
	}
	if err := json.Unmarshal([]byte(qaText(rs[0])), &d); err != nil || len(d.Comments) != 3 {
		t.Fatalf("get_issue: %v %s", err, qaText(rs[0]))
	}
	for _, c := range d.Comments {
		edited := c.CreatedAt != c.UpdatedAt
		if edited != (c.Body == "edited") {
			t.Errorf("%q: created %s, updated %s", c.Body, c.CreatedAt, c.UpdatedAt)
		}
		if strings.HasSuffix(c.Body, "dated") && !strings.HasSuffix(c.Body, "undated") && c.CreatedAt != "2024-03-02T03:00:00.005Z" {
			t.Errorf("dated: %s", c.CreatedAt)
		}
	}
	for _, i := range []int{1, 2} {
		if !rs[i].Result.IsError {
			t.Errorf("bad get_issue %d: %+v", i+1, rs[i].Result)
		}
	}
}
