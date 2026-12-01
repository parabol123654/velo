package mcp

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA: a bundle an agent gets from MCP export_project (JSON), imported under
// another key, gives comments that get_issue shows with the source dates and
// not edited; export_project with a bad project is an error result.
func TestQAMCPExportImportCommentDates(t *testing.T) {
	api, st := newMCPTestAPI(t)
	users, _ := st.ListUsers()
	b := &db.ImportBatch{Source: "qa", Issues: []db.ImportIssue{{ExternalID: "1", Title: "t", Comments: []db.ImportComment{
		{ExternalID: "a", Body: "first", CreatedAt: time.Date(2024, 3, 2, 10, 0, 0, 5_000_000, time.FixedZone("ICT", 7*3600))},
		{ExternalID: "b", Body: "second", CreatedAt: time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)},
	}}}}
	if _, err := st.ImportIssues(users[0].ID, "VELO", b, false); err != nil {
		t.Fatal(err)
	}
	rs := qaLabelServe(t, api,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"export_project","arguments":{"project":"VELO","format":"json"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"export_project","arguments":{"project":"NOPE","format":"json"}}}`,
	)
	if len(rs) != 2 || rs[0].Result.IsError || !rs[1].Result.IsError {
		t.Fatalf("responses: %+v", rs)
	}
	var bundle db.ExportBundle
	if err := json.Unmarshal([]byte(qaText(rs[0])), &bundle); err != nil {
		t.Fatalf("export_project JSON: %v", err)
	}
	bundle.Project.Key, bundle.Project.Name = "CPY", "Copy"
	if _, err := st.ImportProjectJSON(users[0].ID, &bundle); err != nil {
		t.Fatalf("import: %v", err)
	}
	var src *db.Issue
	for _, ei := range bundle.Issues {
		if ei.Title == "t" {
			src, _ = st.GetIssue(ei.Identifier)
		}
	}
	if src == nil {
		t.Fatal("source issue not in the bundle")
	}
	rs = qaLabelServe(t, api,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_issue","arguments":{"ref":"`+src.Identifier+`"}}}`,
	)
	type cm struct {
		Body      string `json:"body"`
		CreatedAt string `json:"created_at"`
		UpdatedAt string `json:"updated_at"`
	}
	var s struct{ Comments []cm }
	if err := json.Unmarshal([]byte(qaText(rs[0])), &s); err != nil {
		t.Fatal(err)
	}
	cpyRef := ""
	for i := 1; i <= len(bundle.Issues); i++ {
		iss, err := st.GetIssue("CPY-" + string(rune('0'+i)))
		if err == nil && iss.Title == "t" {
			cpyRef = iss.Identifier
		}
	}
	rs = qaLabelServe(t, api,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_issue","arguments":{"ref":"`+cpyRef+`"}}}`,
	)
	var c struct{ Comments []cm }
	if err := json.Unmarshal([]byte(qaText(rs[0])), &c); err != nil {
		t.Fatal(err)
	}
	if len(s.Comments) != 2 || len(c.Comments) != 2 {
		t.Fatalf("comments: source %+v copy %+v", s.Comments, c.Comments)
	}
	want := []string{"2024-03-02T03:00:00.005Z", "2001-01-01T00:00:00Z"}
	for i := range c.Comments {
		if c.Comments[i].Body != s.Comments[i].Body || c.Comments[i].CreatedAt != want[i] || c.Comments[i].UpdatedAt != want[i] {
			t.Errorf("copy comment %d: %+v, source %+v, want both dates %s", i+1, c.Comments[i], s.Comments[i], want[i])
		}
	}
}
