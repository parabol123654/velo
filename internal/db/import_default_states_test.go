package db

import (
	"errors"
	"strings"
	"testing"
)

// Known gap: a bundle with states gives the new project exactly those
// states; defaults the bundle omits are not added back.
func TestImportKeepsOnlyBundleStates(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	b := &ExportBundle{
		Project: Project{Key: "IMP", Name: "Imported"},
		States: []WorkflowState{
			{Name: "todo", Category: "unstarted", Color: "#111111", Position: 10},
			{Name: "Shipped", Category: "completed", Color: "#222222", Position: 20},
		},
		Issues: []ExportIssue{
			{Identifier: "OLD-1", Title: "shipped", StateName: "SHIPPED"},
			{Identifier: "OLD-2", Title: "no state"},
		},
	}
	proj, err := st.ImportProjectJSON(admin.ID, b)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	states, err := st.ListWorkflowStates(proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range states {
		got = append(got, s.Name+"/"+s.Category+"/"+s.Color)
	}
	if strings.Join(got, ",") != "todo/unstarted/#111111,Shipped/completed/#222222" {
		t.Fatalf("states: %v", got)
	}
	for ident, want := range map[string]string{"IMP-1": "Shipped", "IMP-2": "todo"} {
		iss, err := st.GetIssue(ident)
		if err != nil {
			t.Fatal(err)
		}
		if iss.StateName != want {
			t.Fatalf("%s: want state %q, got %q", ident, want, iss.StateName)
		}
	}
}

// An issue in a default state the bundle omits is refused before anything
// is created.
func TestImportRejectsIssueInOmittedDefault(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	b := &ExportBundle{
		Project: Project{Key: "IMP", Name: "Imported"},
		States:  []WorkflowState{{Name: "Todo", Category: "unstarted"}, {Name: "Shipped", Category: "completed"}},
		Issues:  []ExportIssue{{Identifier: "OLD-1", Title: "ok", StateName: "Todo"}, {Identifier: "OLD-2", Title: "gone", StateName: "Done"}},
	}
	_, err := st.ImportProjectJSON(admin.ID, b)
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), `OLD-2: "Done"`) || strings.Contains(err.Error(), "OLD-1") {
		t.Fatalf("want validation error naming OLD-2 only, got %v", err)
	}
	if _, err := st.GetProject("IMP"); err == nil {
		t.Fatal("refused import created the project")
	}
}

// Export then import of a project that renamed Done and dropped In Review
// keeps its states as they were. A bundle with no states (hand-written, or
// from a version that did not export them) still gets the defaults.
func TestImportRoundTripOfChangedStates(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	src, err := st.CreateProject("SRC", "Source", "")
	if err != nil {
		t.Fatal(err)
	}
	states, _ := st.ListWorkflowStates(src.ID)
	for _, s := range states {
		if s.Name == "Done" {
			if _, err := st.UpdateWorkflowState(s.ID, "Shipped", "", "", nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	b, err := st.ExportProjectJSON("SRC")
	if err != nil {
		t.Fatal(err)
	}
	var kept []WorkflowState
	for _, s := range b.States {
		if s.Name != "In Review" {
			kept = append(kept, s)
		}
	}
	b.States = kept
	b.Project.Key, b.Project.Name = "DST", "Dest"
	dst, err := st.ImportProjectJSON(admin.ID, b)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	names := func(projectID string) string {
		ss, _ := st.ListWorkflowStates(projectID)
		var out []string
		for _, s := range ss {
			out = append(out, s.Name)
		}
		return strings.Join(out, ",")
	}
	if got := names(dst.ID); got != "Backlog,Todo,In Progress,Shipped,Canceled" {
		t.Fatalf("states after round trip: %s", got)
	}

	bare, err := st.ImportProjectJSON(admin.ID, &ExportBundle{Project: Project{Key: "BARE", Name: "Bare"}, Issues: []ExportIssue{{Identifier: "X-1", Title: "t", StateName: "In Review"}}})
	if err != nil {
		t.Fatalf("bundle without states: %v", err)
	}
	if got := names(bare.ID); got != "Backlog,Todo,In Progress,In Review,Done,Canceled" {
		t.Fatalf("bundle without states: %s", got)
	}
}
