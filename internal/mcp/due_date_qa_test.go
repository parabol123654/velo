package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// QA for #5: due_date through ServeStdio, valid and invalid, and the schema.
func TestQAMCPDueDateStdio(t *testing.T) {
	api, st := newMCPTestAPI(t)
	type call struct {
		tool  string
		args  map[string]any
		ok    bool
		want  string // text the answer must contain
		avoid string
	}
	calls := []call{
		{"create_issue", map[string]any{"project": "VELO", "title": "dated", "due_date": "2026-12-31"}, true, `"due_date": "2026-12-31"`, ""}, // VELO-1
		{"create_issue", map[string]any{"project": "VELO", "title": "x", "due_date": "2026-02-30"}, false, "due_date", ""},
		{"create_issue", map[string]any{"project": "VELO", "title": "x", "due_date": 20261231}, false, "", ""},
		{"create_issue", map[string]any{"project": "VELO", "title": "x", "due_date": true}, false, "", ""},
		{"create_issue", map[string]any{"project": "VELO", "title": "x", "due_date": "2026-12-31T00:00:00Z"}, false, "due_date", ""},
		{"create_issue", map[string]any{"project": "VELO", "title": "undated", "due_date": nil}, true, `"identifier": "VELO-2"`, "due_date"}, // VELO-2
		{"update_issue", map[string]any{"ref": "VELO-1", "due_date": 123}, false, "due_date must be a string", ""},
		{"update_issue", map[string]any{"ref": "VELO-1", "due_date": []any{"2026-01-01"}}, false, "due_date must be a string", ""},
		{"update_issue", map[string]any{"ref": "VELO-1", "due_date": map[string]any{}}, false, "due_date must be a string", ""},
		{"update_issue", map[string]any{"ref": "VELO-1", "due_date": " 2026-12-31"}, false, "due_date", ""},
		{"update_issue", map[string]any{"ref": "VELO-1", "due_date": nil, "title": "renamed"}, true, `"due_date": "2026-12-31"`, ""},
		{"update_issue", map[string]any{"ref": "VELO-1", "due_date": ""}, true, `"title": "renamed"`, "due_date"},
		{"update_issue", map[string]any{"ref": "VELO-1", "due_date": "2024-02-29"}, true, `"due_date": "2024-02-29"`, ""},
		{"update_issue", map[string]any{"ref": "VELO-404", "due_date": "2024-02-29"}, false, "", ""},
		{"list_issues", map[string]any{"query": "is:overdue"}, true, `"identifier": "VELO-1"`, "VELO-2"},
		{"list_issues", map[string]any{"project": "VELO", "query": "no:due"}, true, `"identifier": "VELO-2"`, "VELO-1"},
		{"search_issues", map[string]any{"query": "has:due"}, true, `"identifier": "VELO-1"`, "VELO-2"},
		{"search_issues", map[string]any{"query": "is:overdue no:due"}, true, "", "VELO-"},
		{"search_issues", map[string]any{"query": "has:due no:due"}, false, "", ""},
		{"search_issues", map[string]any{"query": "is:late"}, false, "overdue", ""},
		{"get_issue", map[string]any{"ref": "VELO-1"}, true, `"due_date": "2024-02-29"`, ""},
	}
	var in strings.Builder
	for i, c := range calls {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": "tools/call",
			"params": map[string]any{"name": c.tool, "arguments": c.args}})
		in.Write(b)
		in.WriteByte('\n')
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": len(calls) + 1, "method": "tools/list"})
	in.Write(b)
	in.WriteByte('\n')

	var out bytes.Buffer
	if err := ServeStdio(strings.NewReader(in.String()), &out, api, true); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != len(calls)+1 {
		t.Fatalf("want %d responses, got %d:\n%s", len(calls)+1, len(lines), out.String())
	}
	for i, c := range calls {
		var resp struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(lines[i]), &resp); err != nil {
			t.Fatalf("%d: %v %s", i, err, lines[i])
		}
		text := ""
		for _, ct := range resp.Result.Content {
			text += ct.Text
		}
		if resp.Result.IsError == c.ok {
			t.Errorf("%d %s %v: isError=%v, text %s", i, c.tool, c.args, resp.Result.IsError, text)
			continue
		}
		if c.want != "" && !strings.Contains(text, c.want) {
			t.Errorf("%d %s %v: missing %q in %s", i, c.tool, c.args, c.want, text)
		}
		if c.avoid != "" && strings.Contains(text, c.avoid) {
			t.Errorf("%d %s %v: unexpected %q in %s", i, c.tool, c.args, c.avoid, text)
		}
	}

	// Schema: due_date is a string on both tools and not required.
	var list struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				InputSchema struct {
					Properties map[string]struct {
						Type string `json:"type"`
					} `json:"properties"`
					Required []string `json:"required"`
				} `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[len(calls)]), &list); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, tl := range list.Result.Tools {
		if tl.Name != "create_issue" && tl.Name != "update_issue" {
			continue
		}
		seen++
		if p, ok := tl.InputSchema.Properties["due_date"]; !ok || p.Type != "string" {
			t.Errorf("%s due_date schema = %+v, %v", tl.Name, p, ok)
		}
		for _, r := range tl.InputSchema.Required {
			if r == "due_date" {
				t.Errorf("%s requires due_date", tl.Name)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("found %d of create_issue/update_issue", seen)
	}

	all, err := st.ListIssues(db.IssueFilter{ProjectRef: "VELO"})
	if err != nil || len(all) != 2 {
		t.Fatalf("issues after the calls: %d, %v (refused creates must make none)", len(all), err)
	}
	if iss, _ := st.GetIssue("VELO-1"); iss.DueDate != "2024-02-29" || iss.Title != "renamed" {
		t.Fatalf("VELO-1 = %q due %q", iss.Title, iss.DueDate)
	}
}
