package db

import (
	"errors"
	"path/filepath"
	"testing"
)

func txBundle() *ExportBundle {
	return &ExportBundle{
		Project: Project{Key: "NEW", Name: "New"},
		Issues: []ExportIssue{
			{Identifier: "OLD-1", Number: 1, Title: "one", StateName: "Todo", Comments: []ExportComment{{Body: "hi"}}},
			{Identifier: "OLD-2", Number: 2, Title: "two", StateName: "Todo", ParentIdent: "OLD-1"},
		},
		Links: []ExportLink{{Source: "OLD-1", Kind: "relates", Target: "OLD-2"}},
	}
}

// Gap 32: a project import is one transaction. Until it commits nobody else
// sees the project, and a crash part way leaves nothing behind.
func TestImportBundleIsOneTransaction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "velo.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	other, err := Open(path) // another connection, as another process would read
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}

	hookRan := false
	testHookImportBundle = func() {
		hookRan = true
		if p, err := other.GetProject("NEW"); !errors.Is(err, ErrNotFound) {
			t.Errorf("the half-imported project is visible: %+v %v", p, err)
		}
		panic("crash")
	}
	t.Cleanup(func() { testHookImportBundle = nil })
	func() {
		defer func() { _ = recover() }()
		_, _ = st.ImportProjectBundle(admin.ID, txBundle())
	}()
	if !hookRan {
		t.Fatal("the hook did not run")
	}
	testHookImportBundle = nil

	if p, err := st.GetProject("NEW"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a crashed import left a project behind: %+v %v", p, err)
	}
	var n int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM issues`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("a crashed import left %d issues (%v)", n, err)
	}
	res, err := st.ImportProjectBundle(admin.ID, txBundle())
	if err != nil {
		t.Fatalf("the key is still taken after a crashed import: %v", err)
	}
	if res.Project.IssueCount != 2 {
		t.Fatalf("imported %d issues, want 2", res.Project.IssueCount)
	}
	iss, err := st.GetIssue("NEW-2")
	if err != nil || iss.ParentIdentifier != "NEW-1" {
		t.Fatalf("NEW-2 = %+v %v, want parent NEW-1", iss, err)
	}
	one, _ := st.GetIssue("NEW-1")
	if cs, err := st.ListComments(one.ID); err != nil || len(cs) != 1 {
		t.Fatalf("NEW-1 comments = %v %v, want 1", cs, err)
	}
	if as, err := st.ListActivities(iss.ID); err != nil || len(as) == 0 {
		t.Fatalf("NEW-2 activities = %v %v, want its history", as, err)
	}
}

// A late failure (parents that form a loop are found only when set) rolls the
// whole import back, with the same error as before.
func TestImportBundleLateFailureLeavesNothing(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	b := txBundle()
	b.Issues[0].ParentIdent = "OLD-2" // OLD-1 and OLD-2 are each other's parent
	if _, err := st.ImportProjectBundle(admin.ID, b); err == nil {
		t.Fatal("a parent loop was imported")
	}
	if _, err := st.GetProject("NEW"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a failed import left the project: %v", err)
	}
	for _, table := range []string{"issues", "comments", "activities", "workflow_states", "labels"} {
		var n int
		if err := st.DB().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil || n != 0 {
			t.Errorf("a failed import left %d rows in %s (%v)", n, table, err)
		}
	}
}
