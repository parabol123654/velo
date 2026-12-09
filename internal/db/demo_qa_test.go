package db

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

// QA for gap 33 (make demo): demo/demo.json beyond TestDemoBundleImports.

func importDemo(t *testing.T) (*Store, *ImportedProject, *ExportBundle) {
	t.Helper()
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
	return st, res, &b
}

// Every label, cycle and state name the issues use is one the bundle or the
// default workflow defines, and every link and parent points at an issue in it.
func TestDemoBundleReferencesResolve(t *testing.T) {
	st, res, b := importDemo(t)
	labels := map[string]bool{}
	for _, l := range b.Labels {
		labels[l.Name] = true
	}
	cycles := map[string]bool{}
	for _, c := range b.Cycles {
		cycles[c.Name] = true
	}
	states, err := st.ListWorkflowStates(res.Project.ID)
	if err != nil {
		t.Fatal(err)
	}
	stateNames := map[string]bool{}
	for _, s := range states {
		stateNames[s.Name] = true
	}
	idents := map[string]bool{}
	for _, it := range b.Issues {
		idents[it.Identifier] = true
	}
	for _, it := range b.Issues {
		for _, l := range it.Labels {
			if !labels[l] {
				t.Errorf("%s uses label %q the bundle does not define", it.Identifier, l)
			}
		}
		if it.CycleName != "" && !cycles[it.CycleName] {
			t.Errorf("%s uses cycle %q the bundle does not define", it.Identifier, it.CycleName)
		}
		if !stateNames[it.StateName] {
			t.Errorf("%s is in state %q, which the project does not have", it.Identifier, it.StateName)
		}
		if it.ParentIdent != "" && !idents[it.ParentIdent] {
			t.Errorf("%s has unknown parent %s", it.Identifier, it.ParentIdent)
		}
		if it.Priority < 0 || it.Priority > 4 {
			t.Errorf("%s has priority %d", it.Identifier, it.Priority)
		}
	}
	for _, l := range b.Links {
		if !idents[l.Source] || !idents[l.Target] {
			t.Errorf("link %v points outside the bundle", l)
		}
	}
	// The imported project keeps the same numbers, so DEMO-n is OLD-n.
	issues, err := st.ListIssues(IssueFilter{ProjectRef: res.Project.Key})
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != len(b.Issues) {
		t.Errorf("imported %d issues; the bundle has %d", len(issues), len(b.Issues))
	}
}

// The release issue is blocked by the two it names, and the relates link
// shows up on both ends.
func TestDemoBundleLinks(t *testing.T) {
	st, res, b := importDemo(t)
	if len(b.Links) == 0 {
		t.Fatal("demo.json has no links")
	}
	key := res.Project.Key
	blocked, err := st.ListIssues(IssueFilter{ProjectRef: key, Blocked: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(blocked) != 1 || blocked[0].Identifier != key+"-8" || blocked[0].BlockedByCount != 2 {
		var got []string
		for _, it := range blocked {
			got = append(got, it.Identifier)
		}
		t.Errorf("blocked issues = %v; want only %s-8, blocked by 2", got, key)
	}
	full, err := st.GetIssue(key + "-5")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, l := range full.Links {
		if l.Kind == "relates" && l.Issue.Identifier == key+"-1" {
			found = true
		}
	}
	if !found {
		t.Errorf("%s-5 links = %+v; want relates to %s-1", key, full.Links, key)
	}
}

// OLD-10 says "loi" finds "lỗi": the demo should show that working.
func TestDemoBundleVietnameseSearch(t *testing.T) {
	st, res, _ := importDemo(t)
	got, err := st.SearchIssues("loi", 20, []string{res.Project.ID})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, it := range got {
		ids = append(ids, it.Identifier)
	}
	if !slices.Contains(ids, res.Project.Key+"-10") {
		t.Errorf(`search "loi" = %v; want %s-10 (its description holds "lỗi")`, ids, res.Project.Key)
	}
}

// Export then import the demo into a fresh store: nothing is lost.
func TestDemoBundleExportRoundTrip(t *testing.T) {
	st, res, _ := importDemo(t)
	exp, err := st.ExportProjectJSON(res.Project.Key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(exp)
	if err != nil {
		t.Fatal(err)
	}
	var again ExportBundle
	if err := json.Unmarshal(raw, &again); err != nil {
		t.Fatal(err)
	}
	st2 := newTestStore(t)
	admin2, err := st2.CreateFirstAdmin("demo@velo.local", "Demo User", "demo-velo")
	if err != nil {
		t.Fatal(err)
	}
	res2, err := st2.ImportProjectBundle(admin2.ID, &again)
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}
	exp2, err := st2.ExportProjectJSON(res2.Project.Key)
	if err != nil {
		t.Fatal(err)
	}
	type issueView struct {
		Title, Desc, State, Parent, Cycle, Due, Assignee string
		Priority, Comments                               int
		Labels                                           string
	}
	view := func(b *ExportBundle) map[int]issueView {
		m := map[int]issueView{}
		for _, it := range b.Issues {
			ls := slices.Clone(it.Labels)
			slices.Sort(ls)
			parent := ""
			if it.ParentIdent != "" {
				parent = it.ParentIdent[len(b.Project.Key):]
			}
			m[it.Number] = issueView{it.Title, it.Description, it.StateName, parent, it.CycleName, it.DueDate, it.Assignee, it.Priority, len(it.Comments), jsonString(ls)}
		}
		return m
	}
	a, c := view(exp), view(exp2)
	if len(a) != len(c) {
		t.Fatalf("round trip: %d issues then %d", len(a), len(c))
	}
	for n, v := range a {
		if c[n] != v {
			t.Errorf("issue %d changed in the round trip:\n before %+v\n after  %+v", n, v, c[n])
		}
	}
	if len(exp.Links) != len(exp2.Links) {
		t.Errorf("round trip: %d links then %d", len(exp.Links), len(exp2.Links))
	}
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
