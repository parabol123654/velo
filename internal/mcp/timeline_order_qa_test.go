package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA for fix/timeline-order through MCP stdio: the issue resource and the
// get_issue tool list comments and links in write order even when the
// stored timestamps run backwards.
func TestQATimelineMCPIssueResourceWriteOrder(t *testing.T) {
	api, st := newMCPTestAPI(t, "Main", "Other", "Third")
	users, _ := st.ListUsers()
	admin := users[0].ID
	for _, body := range []string{"alpha comment", "bravo comment", "charlie comment"} {
		if _, err := st.AddComment(admin, "VELO-1", body); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := st.LinkIssues(admin, "VELO-3", "relates", "VELO-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.LinkIssues(admin, "VELO-1", "blocks", "VELO-2"); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02 15:04:05")
	for _, table := range []string{"comments", "activities", "issue_links"} {
		if _, err := st.DB().Exec(`UPDATE `+table+` SET created_at = datetime(?, '-' || (rowid * 3600) || ' seconds')`, base); err != nil {
			t.Fatal(err)
		}
	}

	requests := []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"velo://issue/VELO-1"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_issue","arguments":{"ref":"VELO-1"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_issue","arguments":{"ref":"VELO-404"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_issue","arguments":{}}}`,
	}
	var out bytes.Buffer
	if err := ServeStdio(strings.NewReader(strings.Join(requests, "\n")+"\n"), &out, api, true); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != len(requests) {
		t.Fatalf("got %d responses for %d requests:\n%s", len(lines), len(requests), out.String())
	}
	inOrder := func(name, text string, words ...string) {
		t.Helper()
		last := -1
		for _, w := range words {
			i := strings.Index(text, w)
			if i < 0 {
				t.Fatalf("%s lacks %q:\n%s", name, w, text)
			}
			if i <= last {
				t.Fatalf("%s lists %q out of write order:\n%s", name, w, text)
			}
			last = i
		}
	}
	inOrder("issue resource", lines[1], "alpha comment", "bravo comment", "charlie comment")
	inOrder("issue resource links", lines[1], "relates VELO-3", "blocks VELO-2")

	// get_issue returns the detail JSON inside a text content block.
	var resp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &resp); err != nil || len(resp.Result.Content) == 0 || resp.Result.IsError {
		t.Fatalf("get_issue response: %v %s", err, lines[2])
	}
	var detail struct {
		Issue struct {
			Links []struct {
				Kind string `json:"kind"`
			} `json:"links"`
		} `json:"issue"`
		Comments   []db.Comment  `json:"comments"`
		Activities []db.Activity `json:"activities"`
	}
	if err := json.Unmarshal([]byte(resp.Result.Content[0].Text), &detail); err != nil {
		t.Fatal(err)
	}
	if len(detail.Comments) != 3 || detail.Comments[0].Body != "alpha comment" || detail.Comments[2].Body != "charlie comment" {
		t.Fatalf("get_issue comments: %+v", detail.Comments)
	}
	if len(detail.Activities) != 3 || detail.Activities[0].Action != "created" ||
		detail.Activities[1].NewValue != "relates VELO-3" || detail.Activities[2].NewValue != "blocks VELO-2" {
		t.Fatalf("get_issue activities: %+v", detail.Activities)
	}
	if len(detail.Issue.Links) != 2 || detail.Issue.Links[0].Kind != "relates" || detail.Issue.Links[1].Kind != "blocks" {
		t.Fatalf("get_issue links: %+v", detail.Issue.Links)
	}
	// Invalid input: unknown issue and missing ref are tool errors, not crashes.
	for i, l := range lines[3:] {
		if !strings.Contains(l, `"isError":true`) && !strings.Contains(l, `"error"`) {
			t.Fatalf("bad get_issue call %d should fail: %s", i+4, l)
		}
	}
}
