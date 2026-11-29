package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// qadsStates lists a project's states as "name/category/color/position" in
// board order.
func qadsStates(t *testing.T, st *Store, projectID string) []string {
	t.Helper()
	states, err := st.ListWorkflowStates(projectID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range states {
		out = append(out, fmt.Sprintf("%s/%s/%s/%g", s.Name, s.Category, s.Color, s.Position))
	}
	return out
}

func qadsAdmin(t *testing.T, st *Store) *User {
	t.Helper()
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	return admin
}

// A project that renamed, recategorized, recolored and reordered defaults
// and added states: export then import gives exactly the same states and
// keeps each issue in its state. Exporting the copy and importing it again
// gives the same states a second time (the round trip is stable).
func TestQAImportDefaultStatesRoundTripAfterEdits(t *testing.T) {
	st := newTestStore(t)
	admin := qadsAdmin(t, st)
	src, err := st.CreateProject("SRC", "Source", "")
	if err != nil {
		t.Fatal(err)
	}
	states, _ := st.ListWorkflowStates(src.ID)
	byName := map[string]string{}
	for _, s := range states {
		byName[s.Name] = s.ID
	}
	p := func(f float64) *float64 { return &f }
	edits := []struct {
		name, newName, cat, color string
		pos                       *float64
	}{
		{"Done", "Shipped", "", "#010101", nil},
		{"In Review", "", "completed", "", p(4500)},
		{"Backlog", "Icebox", "", "", p(7000)},
		{"Todo", "", "", "#020202", p(1500.5)},
	}
	for _, e := range edits {
		if _, err := st.UpdateWorkflowState(byName[e.name], e.newName, e.cat, e.color, e.pos); err != nil {
			t.Fatalf("edit %s: %v", e.name, err)
		}
	}
	if _, err := st.CreateWorkflowState(src.ID, "Đang kiểm thử", "started", "#030303", 3500); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateWorkflowState(src.ID, "Won't do", "canceled", "", 0); err != nil {
		t.Fatal(err)
	}
	for i, state := range []string{"Shipped", "In Review", "Icebox", "Todo", "Đang kiểm thử", "Won't do", "In Progress", "Canceled"} {
		if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "SRC", Title: fmt.Sprintf("issue %d", i), StateID: state}); err != nil {
			t.Fatalf("create in %s: %v", state, err)
		}
	}
	want := qadsStates(t, st, src.ID)

	b, err := st.ExportProjectJSON("SRC")
	if err != nil {
		t.Fatal(err)
	}
	// Through JSON, as the CLI and HTTP API send it.
	raw, _ := json.Marshal(b)
	var b2 ExportBundle
	if err := json.Unmarshal(raw, &b2); err != nil {
		t.Fatal(err)
	}
	b2.Project.Key, b2.Project.Name = "DST", "Dest"
	dst, err := st.ImportProjectJSON(admin.ID, &b2)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if got := qadsStates(t, st, dst.ID); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("states after round trip\n got %v\nwant %v", got, want)
	}
	issues, err := st.ListIssues(IssueFilter{ProjectRef: dst.ID})
	if err != nil {
		t.Fatal(err)
	}
	byTitle := map[string]Issue{}
	for _, iss := range issues {
		byTitle[iss.Title] = iss
	}
	for _, old := range b.Issues {
		iss := byTitle[old.Title]
		if iss.StateName != old.StateName || iss.StateCategory != old.StateCat {
			t.Errorf("%s: was %s/%s, imported as %s/%s", old.Identifier, old.StateName, old.StateCat, iss.StateName, iss.StateCategory)
		}
	}
	if dst.OpenIssueCount != 4 { // In Review and Shipped are completed; Won't do and Canceled are canceled
		t.Errorf("open issues after import: %d, want 4", dst.OpenIssueCount)
	}

	b3, err := st.ExportProjectJSON("DST")
	if err != nil {
		t.Fatal(err)
	}
	b3.Project.Key, b3.Project.Name = "DST2", "Dest 2"
	dst2, err := st.ImportProjectJSON(admin.ID, b3)
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if got := qadsStates(t, st, dst2.ID); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("states after second round trip\n got %v\nwant %v", got, want)
	}

	md, err := st.ExportProjectMarkdown("DST")
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"## Done", "## Backlog"} {
		if strings.Contains(md, gone) {
			t.Errorf("Markdown export of the copy has a removed default %q:\n%s", gone, md)
		}
	}
}

// Positions: zero and negative ones go after the highest earlier position;
// given ones are kept (duplicates included); the board shows states by
// position.
func TestQAImportDefaultStatesPositions(t *testing.T) {
	st := newTestStore(t)
	admin := qadsAdmin(t, st)
	cases := []struct {
		name   string
		states []WorkflowState
		want   string
	}{
		{"all zero", []WorkflowState{
			{Name: "A", Category: "unstarted"}, {Name: "B", Category: "started"}, {Name: "C", Category: "completed"},
		}, "A/1000,B/2000,C/3000"},
		{"all negative", []WorkflowState{
			{Name: "A", Category: "unstarted", Position: -5}, {Name: "B", Category: "started", Position: -1e9},
		}, "A/1000,B/2000"},
		{"mixed", []WorkflowState{
			{Name: "A", Category: "unstarted"}, // 1000
			{Name: "B", Category: "started", Position: 500},
			{Name: "C", Category: "started"}, // 2000
			{Name: "D", Category: "completed", Position: 100},
			{Name: "E", Category: "canceled", Position: -3}, // 3000
		}, "D/100,B/500,A/1000,C/2000,E/3000"},
		{"big first", []WorkflowState{
			{Name: "A", Category: "unstarted", Position: 9000}, {Name: "B", Category: "started"},
		}, "A/9000,B/10000"},
		{"fractions", []WorkflowState{
			{Name: "A", Category: "unstarted", Position: 0.5}, {Name: "B", Category: "started", Position: 0.25}, {Name: "C", Category: "completed"},
		}, "B/0.25,A/0.5,C/1000.5"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			key := fmt.Sprintf("P%d", i)
			proj, err := st.ImportProjectJSON(admin.ID, &ExportBundle{Project: Project{Key: key, Name: tc.name}, States: tc.states})
			if err != nil {
				t.Fatalf("import: %v", err)
			}
			ss, _ := st.ListWorkflowStates(proj.ID)
			var got []string
			for _, s := range ss {
				got = append(got, fmt.Sprintf("%s/%g", s.Name, s.Position))
				if s.Color != "#64748b" {
					t.Errorf("%s: empty color became %q, want #64748b", s.Name, s.Color)
				}
			}
			if strings.Join(got, ",") != tc.want {
				t.Fatalf("got %s, want %s", strings.Join(got, ","), tc.want)
			}
		})
	}

	// Duplicate positions: both states exist and an issue lands in each.
	proj, err := st.ImportProjectJSON(admin.ID, &ExportBundle{
		Project: Project{Key: "DUP", Name: "Dup"},
		States:  []WorkflowState{{Name: "X", Category: "unstarted", Position: 10}, {Name: "Y", Category: "unstarted", Position: 10}},
		Issues:  []ExportIssue{{Identifier: "O-1", Title: "x", StateName: "x"}, {Identifier: "O-2", Title: "y", StateName: "Y"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := qadsStates(t, st, proj.ID); len(got) != 2 {
		t.Fatalf("duplicate positions: %v", got)
	}
	for ident, want := range map[string]string{"DUP-1": "X", "DUP-2": "Y"} {
		if iss, err := st.GetIssue(ident); err != nil || iss.StateName != want {
			t.Fatalf("%s: %+v %v, want %s", ident, iss, err, want)
		}
	}
}

// Names equal ignoring case, Unicode included, or surrounding spaces count
// once, the first one's name, category, color and position winning; issues
// naming any spelling go to it.
func TestQAImportDefaultStatesDuplicateNames(t *testing.T) {
	st := newTestStore(t)
	admin := qadsAdmin(t, st)
	proj, err := st.ImportProjectJSON(admin.ID, &ExportBundle{
		Project: Project{Key: "UNI", Name: "Unicode"},
		States: []WorkflowState{
			{Name: "  Đang làm  ", Category: "started", Color: "#111111", Position: 20},
			{Name: "ĐANG LÀM", Category: "completed", Color: "#999999", Position: 1},
			{Name: "Τέλος", Category: "completed", Color: "#222222", Position: 30},
			{Name: "ΤΈΛΟΣ", Category: "canceled", Position: 2},
			{Name: "todo", Category: "unstarted", Color: "#333333", Position: 10},
			{Name: "TODO ", Category: "backlog", Position: 3},
		},
		Issues: []ExportIssue{
			{Identifier: "O-1", Title: "a", StateName: "đang LÀM"},
			{Identifier: "O-2", Title: "b", StateName: "τέλοσ"},
			{Identifier: "O-3", Title: "c", StateName: " Todo"},
			{Identifier: "O-4", Title: "d"},
		},
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	want := "todo/unstarted/#333333/10|Đang làm/started/#111111/20|Τέλος/completed/#222222/30"
	if got := strings.Join(qadsStates(t, st, proj.ID), "|"); got != want {
		t.Fatalf("states\n got %s\nwant %s", got, want)
	}
	for ident, want := range map[string]string{"UNI-1": "Đang làm", "UNI-2": "Τέλος", "UNI-3": "todo", "UNI-4": "todo"} {
		if iss, err := st.GetIssue(ident); err != nil || iss.StateName != want {
			t.Fatalf("%s: %+v %v, want %s", ident, iss, err, want)
		}
	}
}

// states: [] and states: null (or missing) both mean "no states": the
// defaults. A list whose only entries are bad is a 400, not the defaults.
func TestQAImportDefaultStatesEmptyVersusMissing(t *testing.T) {
	st := newTestStore(t)
	admin := qadsAdmin(t, st)
	defaults := "Backlog,Todo,In Progress,In Review,Done,Canceled"
	for i, body := range []string{
		`{"project":{"key":"E%d","name":"E"},"states":[],"issues":[{"identifier":"O-1","title":"t","state_name":"done"}]}`,
		`{"project":{"key":"E%d","name":"E"},"states":null,"issues":[{"identifier":"O-1","title":"t","state_name":"done"}]}`,
		`{"project":{"key":"E%d","name":"E"},"issues":[{"identifier":"O-1","title":"t","state_name":"done"}]}`,
	} {
		var b ExportBundle
		if err := json.Unmarshal([]byte(fmt.Sprintf(body, i)), &b); err != nil {
			t.Fatal(err)
		}
		proj, err := st.ImportProjectJSON(admin.ID, &b)
		if err != nil {
			t.Fatalf("%s: %v", body, err)
		}
		ss, _ := st.ListWorkflowStates(proj.ID)
		var names []string
		for _, s := range ss {
			names = append(names, s.Name)
		}
		if strings.Join(names, ",") != defaults {
			t.Fatalf("%s: states %v", body, names)
		}
		if iss, err := st.GetIssue(fmt.Sprintf("E%d-1", i)); err != nil || iss.StateName != "Done" {
			t.Fatalf("%s: issue %+v %v", body, iss, err)
		}
	}
	for _, states := range [][]WorkflowState{
		{{Name: "   ", Category: "started"}},
		{{Name: "Ok", Category: "started"}, {Name: "", Category: "started"}},
		{{Name: "Ok", Category: ""}},
		{{Name: "Ok", Category: "Started"}},
	} {
		_, err := st.ImportProjectJSON(admin.ID, &ExportBundle{Project: Project{Key: "BAD", Name: "Bad"}, States: states})
		if !errors.Is(err, ErrValidation) {
			t.Fatalf("%+v: want validation error, got %v", states, err)
		}
	}
	if _, err := st.GetProject("BAD"); err == nil {
		t.Fatal("refused import created the project")
	}
}

// Every issue naming an omitted state is listed in the 400, defaults and
// custom names alike, and nothing is created.
func TestQAImportDefaultStatesNamesEveryMissingState(t *testing.T) {
	st := newTestStore(t)
	admin := qadsAdmin(t, st)
	_, err := st.ImportProjectJSON(admin.ID, &ExportBundle{
		Project: Project{Key: "MISS", Name: "Miss"},
		States:  []WorkflowState{{Name: "Shipped", Category: "completed"}},
		Issues: []ExportIssue{
			{Identifier: "O-1", Title: "a", StateName: "Backlog"},
			{Identifier: "O-2", Title: "b", StateName: "Shipped"},
			{Identifier: "O-3", Title: "c", StateName: "In Review"},
			{Identifier: "O-4", Title: "d", StateName: "Nowhere"},
			{Identifier: "O-5", Title: "e"},
		},
	})
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("want validation error, got %v", err)
	}
	for _, want := range []string{`O-1: "Backlog"`, `O-3: "In Review"`, `O-4: "Nowhere"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
	for _, unwanted := range []string{"O-2", "O-5"} {
		if strings.Contains(err.Error(), unwanted) {
			t.Errorf("error %q names %s, which is fine", err, unwanted)
		}
	}
	if _, err := st.GetProject("MISS"); err == nil {
		t.Fatal("refused import created the project")
	}
}

// A project imported without an unstarted, started or completed state:
// issue creation, next, claim and the batch import still behave as for any
// project lacking that category.
func TestQAImportDefaultStatesMissingCategories(t *testing.T) {
	st := newTestStore(t)
	admin := qadsAdmin(t, st)

	// No unstarted state: issues without a state go to the first state on
	// the board, not the first in the bundle.
	_, err := st.ImportProjectJSON(admin.ID, &ExportBundle{
		Project: Project{Key: "NOU", Name: "No unstarted"},
		States: []WorkflowState{
			{Name: "Doing", Category: "started", Position: 200},
			{Name: "Ideas", Category: "backlog", Position: 100},
			{Name: "Fin", Category: "completed", Position: 300},
		},
		Issues: []ExportIssue{{Identifier: "O-1", Title: "no state"}},
	})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if iss, _ := st.GetIssue("NOU-1"); iss == nil || iss.StateName != "Ideas" {
		t.Fatalf("imported issue without a state: %+v, want Ideas", iss)
	}
	iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "NOU", Title: "new"})
	if err != nil || iss.StateName != "Ideas" {
		t.Fatalf("CreateIssue without state: %+v %v", iss, err)
	}
	if next, err := st.NextIssue(IssueFilter{ProjectRef: "NOU"}); err != nil || next != nil {
		t.Fatalf("next in a project with no unstarted state: %+v %v", next, err)
	}
	claimed, err := st.ClaimIssue(admin.ID, iss.Identifier)
	if err != nil || claimed.StateName != "Doing" || claimed.AssigneeID != admin.ID {
		t.Fatalf("claim: %+v %v", claimed, err)
	}
	res, err := st.ImportIssues(admin.ID, "NOU", &ImportBatch{Source: "qa", Issues: []ImportIssue{
		{ExternalID: "x#1", Title: "plain"},
		{ExternalID: "x#2", Title: "done", StateCategory: "completed"},
		{ExternalID: "x#3", Title: "by name", State: "DOING"},
	}}, false)
	if err != nil {
		t.Fatalf("batch import: %v", err)
	}
	for i, want := range []string{"Ideas", "Fin", "Doing"} {
		if got, _ := st.GetIssue(res.Issues[i].Identifier); got == nil || got.StateName != want {
			t.Errorf("batch issue %d: %+v, want %s", i, got, want)
		}
	}
	if _, err := st.ImportIssues(admin.ID, "NOU", &ImportBatch{Source: "qa", Issues: []ImportIssue{{ExternalID: "x#9", Title: "t", StateCategory: "unstarted"}}}, false); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "unstarted") {
		t.Fatalf("batch issue in a missing category: %v", err)
	}

	// No started state: claim assigns and leaves the state alone.
	_, err = st.ImportProjectJSON(admin.ID, &ExportBundle{
		Project: Project{Key: "NOS", Name: "No started"},
		States:  []WorkflowState{{Name: "Open", Category: "unstarted"}, {Name: "Closed", Category: "completed"}},
		Issues:  []ExportIssue{{Identifier: "O-1", Title: "a"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if next, err := st.NextIssue(IssueFilter{ProjectRef: "NOS"}); err != nil || next == nil || next.Identifier != "NOS-1" {
		t.Fatalf("next: %+v %v", next, err)
	}
	claimed, err = st.ClaimIssue(admin.ID, "NOS-1")
	if err != nil || claimed.StateName != "Open" || claimed.AssigneeID != admin.ID {
		t.Fatalf("claim with no started state: %+v %v", claimed, err)
	}

	// No completed state: CompletedStateID says so.
	nc, err := st.ImportProjectJSON(admin.ID, &ExportBundle{
		Project: Project{Key: "NOC", Name: "No completed"},
		States:  []WorkflowState{{Name: "Open", Category: "unstarted"}, {Name: "Doing", Category: "started"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CompletedStateID(nc.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CompletedStateID: %v", err)
	}
}

// A state the import created takes part in later state changes like any
// other: renaming, creating with no position (goes after the highest) and
// moving issues by name.
func TestQAImportDefaultStatesLaterEdits(t *testing.T) {
	st := newTestStore(t)
	admin := qadsAdmin(t, st)
	proj, err := st.ImportProjectJSON(admin.ID, &ExportBundle{
		Project: Project{Key: "ED", Name: "Edits"},
		States:  []WorkflowState{{Name: "Open", Category: "unstarted", Position: 50}, {Name: "Closed", Category: "completed", Position: 9000}},
		Issues:  []ExportIssue{{Identifier: "O-1", Title: "a", StateName: "open"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	created, err := st.CreateWorkflowState(proj.ID, "Later", "started", "", 0)
	if err != nil || created.Position != 10000 {
		t.Fatalf("state created after import: %+v %v", created, err)
	}
	closed := "Closed"
	iss, err := st.UpdateIssue(admin.ID, "ED-1", UpdateIssueInput{StateID: &closed})
	if err != nil || iss.StateName != "Closed" {
		t.Fatalf("move by name: %+v %v", iss, err)
	}
	done := "Done"
	if _, err := st.UpdateIssue(admin.ID, "ED-1", UpdateIssueInput{StateID: &done}); err == nil {
		t.Fatal("moved an issue to a default the import did not create")
	}
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "ED", Title: "b", StateID: "Todo"}); err == nil {
		t.Fatal("created an issue in a default the import did not create")
	}
}

// Concurrent imports: different keys each get exactly their own states;
// the same key is created once, with exactly the bundle's states, and the
// other attempts are conflicts.
func TestQAImportDefaultStatesConcurrent(t *testing.T) {
	st := newTestStore(t)
	admin := qadsAdmin(t, st)
	bundle := func(key string, n int) *ExportBundle {
		b := &ExportBundle{Project: Project{Key: key, Name: key}}
		for i := range n {
			b.States = append(b.States, WorkflowState{Name: fmt.Sprintf("%s-s%d", key, i), Category: "started"})
			b.Issues = append(b.Issues, ExportIssue{Identifier: fmt.Sprintf("O-%d", i), Title: "t", StateName: fmt.Sprintf("%s-s%d", key, i)})
		}
		return b
	}
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = st.ImportProjectJSON(admin.ID, bundle(fmt.Sprintf("K%d", i), i+1))
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("K%d: %v", i, err)
		}
		proj, _ := st.GetProject(fmt.Sprintf("K%d", i))
		ss, _ := st.ListWorkflowStates(proj.ID)
		if len(ss) != i+1 {
			t.Fatalf("K%d: %d states, want %d", i, len(ss), i+1)
		}
		for _, s := range ss {
			if !strings.HasPrefix(s.Name, fmt.Sprintf("K%d-", i)) {
				t.Fatalf("K%d has state %s", i, s.Name)
			}
		}
	}

	errs = make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = st.ImportProjectJSON(admin.ID, bundle("SAME", 3))
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, ErrConflict):
			t.Fatalf("same key: want conflict, got %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("same key imported %d times", ok)
	}
	proj, _ := st.GetProject("SAME")
	if got := qadsStates(t, st, proj.ID); len(got) != 3 {
		t.Fatalf("SAME states: %v", got)
	}
	if proj.IssueCount != 3 {
		t.Fatalf("SAME issues: %d", proj.IssueCount)
	}
}
