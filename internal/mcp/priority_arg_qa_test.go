package mcp

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// QA: integer arguments (priority, limit, index) through ServeStdio for every
// tool that takes them: strings, fractions, bools, objects and arrays are an
// isError naming the argument; out-of-range whole numbers reach the server's
// validation; null and valid numbers keep working; nothing is created or
// changed by a refused call.
func TestQAMCPIntegerArgsStdio(t *testing.T) {
	api, st := newMCPTestAPI(t)
	me := cyclesOwner(t, st)
	for _, in := range []db.CreateIssueInput{
		{ProjectRef: "VELO", Title: "no prio", Description: "- [ ] a\n- [ ] b"}, // VELO-1
		{ProjectRef: "VELO", Title: "urgent", Priority: 4},                      // VELO-2
	} {
		if _, err := st.CreateIssue(me, in); err != nil {
			t.Fatal(err)
		}
	}
	type tc struct {
		tool string
		args string // JSON object, so numbers arrive as the decoder gives them
		ok   bool
		want []string
	}
	cases := []tc{
		// list_issues
		{"list_issues", `{"priority":"urgent"}`, false, []string{"priority", "whole number"}},
		{"list_issues", `{"priority":"4"}`, false, []string{"priority"}},
		{"list_issues", `{"priority":""}`, false, []string{"priority"}},
		{"list_issues", `{"priority":3.5}`, false, []string{"priority"}},
		{"list_issues", `{"priority":true}`, false, []string{"priority"}},
		{"list_issues", `{"priority":[4]}`, false, []string{"priority"}},
		{"list_issues", `{"priority":{"v":4}}`, false, []string{"priority"}},
		{"list_issues", `{"priority":-1}`, false, []string{"priority"}},
		{"list_issues", `{"priority":5}`, false, []string{"priority"}},
		{"list_issues", `{"priority":1e300}`, false, []string{"priority"}},
		{"list_issues", `{"priority":-1e300}`, false, []string{"priority"}},
		{"list_issues", `{"limit":"5"}`, false, []string{"limit"}},
		{"list_issues", `{"limit":0.5}`, false, []string{"limit"}},
		{"list_issues", `{"priority":null}`, true, []string{"VELO-1", "VELO-2"}},
		{"list_issues", `{"priority":0}`, true, []string{"VELO-1"}},
		{"list_issues", `{"priority":4.0}`, true, []string{"VELO-2"}},
		{"list_issues", `{"priority":4e0}`, true, []string{"VELO-2"}},
		{"list_issues", `{"priority":-0}`, true, []string{"VELO-1"}},
		{"list_issues", `{"limit":1}`, true, nil},
		// search_issues
		{"search_issues", `{"query":"urgent","limit":"ten"}`, false, []string{"limit"}},
		{"search_issues", `{"query":"urgent","limit":2.2}`, false, []string{"limit"}},
		{"search_issues", `{"query":"urgent","limit":5}`, true, []string{"VELO-2"}},
		// create_issue
		{"create_issue", `{"project":"VELO","title":"bad1","priority":"high"}`, false, []string{"priority"}},
		{"create_issue", `{"project":"VELO","title":"bad2","priority":2.5}`, false, []string{"priority"}},
		{"create_issue", `{"project":"VELO","title":"bad3","priority":false}`, false, []string{"priority"}},
		{"create_issue", `{"project":"VELO","title":"bad4","priority":-1}`, false, []string{"priority"}},
		{"create_issue", `{"project":"VELO","title":"bad5","priority":9}`, false, []string{"priority"}},
		{"create_issue", `{"project":"VELO","title":"bad6","priority":1e19}`, false, []string{"priority"}},
		{"create_issue", `{"project":"VELO","title":"good","priority":2}`, true, []string{`"priority": 2`}},
		// update_issue
		{"update_issue", `{"ref":"VELO-1","priority":"urgent"}`, false, []string{"priority"}},
		{"update_issue", `{"ref":"VELO-1","priority":1.5}`, false, []string{"priority"}},
		{"update_issue", `{"ref":"VELO-1","priority":7}`, false, []string{"priority"}},
		{"update_issue", `{"ref":"VELO-1","title":"renamed","priority":"x"}`, false, []string{"priority"}},
		// check_item
		{"check_item", `{"ref":"VELO-1","index":"1"}`, false, []string{"index"}},
		{"check_item", `{"ref":"VELO-1","index":1.5}`, false, []string{"index"}},
		{"check_item", `{"ref":"VELO-1","index":true}`, false, []string{"index"}},
		{"check_item", `{"ref":"VELO-1","index":-1}`, false, nil},
		{"check_item", `{"ref":"VELO-1","index":99}`, false, nil},
		{"check_item", `{"ref":"VELO-1","index":1e19}`, false, nil},
		{"check_item", `{"ref":"VELO-1","index":2}`, true, []string{"- [x] b"}},
	}
	var in strings.Builder
	for i, c := range cases {
		in.WriteString(`{"jsonrpc":"2.0","id":` + strconv.Itoa(i+1) + `,"method":"tools/call","params":{"name":"` + c.tool + `","arguments":` + c.args + `}}` + "\n")
	}
	var out bytes.Buffer
	if err := ServeStdio(strings.NewReader(in.String()), &out, api, true); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != len(cases) {
		t.Fatalf("want %d responses, got %d:\n%s", len(cases), len(lines), out.String())
	}
	for i, l := range lines {
		c := cases[i]
		var resp struct {
			Error  *struct{ Message string } `json:"error"`
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(l), &resp); err != nil {
			t.Fatalf("%d: %v %s", i, err, l)
		}
		if resp.Error != nil {
			t.Errorf("%s %s: protocol error %s", c.tool, c.args, resp.Error.Message)
			continue
		}
		text := ""
		for _, ct := range resp.Result.Content {
			text += ct.Text
		}
		if resp.Result.IsError == c.ok {
			t.Errorf("%s %s: isError=%v, want ok=%v; text %.300s", c.tool, c.args, resp.Result.IsError, c.ok, text)
			continue
		}
		for _, w := range c.want {
			if !strings.Contains(text, `"identifier": "`+w+`"`) && !strings.Contains(text, w) {
				t.Errorf("%s %s: missing %q in %.300s", c.tool, c.args, w, text)
			}
		}
		if !c.ok && (strings.Contains(text, "500") || strings.Contains(strings.ToLower(text), "sql")) {
			t.Errorf("%s %s: internal error leaked: %s", c.tool, c.args, text)
		}
		// Filtering by priority must not return issues of another priority.
		if c.tool == "list_issues" && c.ok && strings.Contains(c.args, `"priority":0`) && strings.Contains(text, "VELO-2") {
			t.Errorf("priority 0 returned VELO-2 (urgent): %s", text)
		}
		if c.tool == "list_issues" && c.ok && strings.Contains(c.args, "4") && strings.Contains(text, `"VELO-1"`) {
			t.Errorf("%s returned VELO-1 (no priority): %s", c.args, text)
		}
	}

	// Refused calls created and changed nothing.
	issues, err := st.ListIssues(db.IssueFilter{ProjectRef: "VELO"})
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 3 {
		t.Errorf("want 3 issues (2 seeded + good), got %d", len(issues))
	}
	for _, it := range issues {
		if strings.HasPrefix(it.Title, "bad") {
			t.Errorf("refused create made %s %q", it.Identifier, it.Title)
		}
		if it.Identifier == "VELO-1" {
			if it.Title != "no prio" || it.Priority != 0 {
				t.Errorf("refused update changed VELO-1: %q prio %d", it.Title, it.Priority)
			}
			if !strings.Contains(it.Description, "- [ ] a") {
				t.Errorf("refused check_item ticked item a: %q", it.Description)
			}
		}
	}
}
