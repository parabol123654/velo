package db

import (
	"errors"
	"strings"
	"testing"
)

// Known gap 1: an issue naming a cycle the bundle does not define, or a
// bundle cycle CreateCycle would refuse, fails the import before anything
// is created, instead of importing the issue with no cycle.
func TestImportRejectsBadCycles(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	for _, tc := range []struct {
		cycles []Cycle
		issues []ExportIssue
		want   string
	}{
		{nil, []ExportIssue{{Identifier: "OLD-1", Title: "ok"}, {Identifier: "OLD-2", Title: "bad", CycleName: "Sprint 9"}}, `OLD-2: "Sprint 9"`},
		{[]Cycle{{Name: "Sprint 1"}}, []ExportIssue{{Identifier: "OLD-1", Title: "a", CycleName: "Sprint 2"}}, `issues use cycles the bundle does not define: OLD-1: "Sprint 2"`},
		{[]Cycle{{Name: " ", Status: "active"}}, []ExportIssue{{Identifier: "OLD-1", Title: "a"}}, "cycle with no name"},
		{[]Cycle{{Name: "Sprint 1", Status: "done"}}, []ExportIssue{{Identifier: "OLD-1", Title: "a"}}, `cycle "Sprint 1" has an unknown status "done"`},
	} {
		b := &ExportBundle{Project: Project{Key: "IMP", Name: "Imported"}, Cycles: tc.cycles, Issues: tc.issues}
		_, err := st.ImportProjectJSON(admin.ID, b)
		if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("want validation error containing %q, got %v", tc.want, err)
		}
		if _, err := st.GetProject("IMP"); err == nil {
			t.Fatalf("%q: refused import created the project", tc.want)
		}
	}
}

// Issues find their bundle cycle ignoring case, Unicode included, and a
// cycle with no status imports as active, as CreateCycle makes it.
func TestImportMatchesCyclesIgnoringUnicodeCase(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	b := &ExportBundle{
		Project: Project{Key: "IMP", Name: "Imported"},
		Cycles: []Cycle{
			{Name: "Đợt 1", Status: "completed", StartDate: "2026-01-01", EndDate: "2026-01-14"},
			{Name: "Next"},
		},
		Issues: []ExportIssue{
			{Identifier: "OLD-1", Title: "other case", CycleName: "ĐỢT 1"},
			{Identifier: "OLD-2", Title: "no status", CycleName: "next"},
			{Identifier: "OLD-3", Title: "no cycle"},
		},
	}
	proj, err := st.ImportProjectJSON(admin.ID, b)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	cycles, err := st.ListCycles(proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	status := map[string]string{}
	for _, c := range cycles {
		status[c.Name] = c.Status
	}
	if len(cycles) != 2 || status["Đợt 1"] != "completed" || status["Next"] != "active" {
		t.Fatalf("cycles: %+v", cycles)
	}
	for ident, want := range map[string]string{"IMP-1": "Đợt 1", "IMP-2": "Next", "IMP-3": ""} {
		iss, err := st.GetIssue(ident)
		if err != nil {
			t.Fatal(err)
		}
		if iss.CycleName != want {
			t.Fatalf("%s: want cycle %q, got %q", ident, want, iss.CycleName)
		}
	}
}
