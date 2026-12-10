package db

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// Gap 33: make demo imports demo/demo.json. It must import cleanly and show
// what Velo does: states in every column, labels (agent included, for velo
// agent), sub-issues, a checklist, a blocking link, comments, a cycle, due
// dates, and work waiting for velo issue next.
func TestDemoBundleImports(t *testing.T) {
	raw, err := os.ReadFile("../../demo/demo.json")
	if err != nil {
		t.Fatal(err)
	}
	var b ExportBundle
	if err := json.Unmarshal(raw, &b); err != nil {
		t.Fatalf("demo.json: %v", err)
	}
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("demo@velo.local", "Demo User", "demo-velo")
	if err != nil {
		t.Fatal(err)
	}
	res, err := st.ImportProjectBundle(admin.ID, &b)
	if err != nil {
		t.Fatalf("import demo.json: %v", err)
	}
	if res.Project.IssueCount < 10 {
		t.Errorf("the demo has %d issues; want at least 10", res.Project.IssueCount)
	}
	issues, err := st.ListIssues(IssueFilter{ProjectRef: res.Project.Key})
	if err != nil {
		t.Fatal(err)
	}
	cats := map[string]bool{}
	var subs, blocked, comments, due, cycled, agent, checklist int
	for _, it := range issues {
		cats[it.StateCategory] = true
		if it.ParentID != "" {
			subs++
		}
		if it.BlockedByCount > 0 {
			blocked++
		}
		comments += it.CommentCount
		if it.DueDate != "" {
			due++
		}
		if it.CycleID != "" {
			cycled++
		}
		for _, l := range it.Labels {
			if l.Name == "agent" {
				agent++
			}
		}
		full, err := st.GetIssue(it.ID)
		if err != nil {
			t.Fatal(err)
		}
		if containsBox(full.Description) {
			checklist++
		}
	}
	for _, c := range []string{"backlog", "unstarted", "started", "completed"} {
		if !cats[c] {
			t.Errorf("no demo issue is %s", c)
		}
	}
	for name, n := range map[string]int{"sub-issues": subs, "blocked issues": blocked, "comments": comments, "due dates": due, "issues in a cycle": cycled, "agent issues": agent, "checklists": checklist} {
		if n == 0 {
			t.Errorf("the demo has no %s", name)
		}
	}
	if next, err := st.NextIssue(IssueFilter{ProjectRef: res.Project.Key, LabelID: "agent"}); err != nil || next == nil {
		t.Errorf("velo agent would find no work in the demo: %v %v", next, err)
	}
	if len(res.Unassigned) != 0 {
		t.Errorf("demo assignees match no user: %v", res.Unassigned)
	}
}

func containsBox(s string) bool {
	return strings.HasPrefix(s, "- [ ] ") || strings.HasPrefix(s, "- [x] ") ||
		strings.Contains(s, "\n- [ ] ") || strings.Contains(s, "\n- [x] ")
}
