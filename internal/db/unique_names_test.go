package db

import (
	"encoding/json"
	"errors"
	"testing"
)

// Known gap 21 at the store, plus a bundle exported before names were unique:
// its same-named cycles import as one cycle instead of failing the import.
func TestCycleNamesUniqueAndBundleMergesDuplicates(t *testing.T) {
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("a@velo.dev", "Admin", "password123")
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject("DEV", "Dev", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateCycle(p.ID, "Sprint 1", "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateCycle(p.ID, "SPRINT 1", "", "", "", ""); !errors.Is(err, ErrConflict) {
		t.Errorf("CreateCycle with a taken name: %v, want ErrConflict", err)
	}

	var b ExportBundle
	if err := json.Unmarshal([]byte(`{
		"project": {"key": "OLD", "name": "Old"},
		"cycles": [{"name": "Sprint", "description": "first", "status": "upcoming"}, {"name": "sprint", "description": "second", "status": "completed"}],
		"issues": [
			{"identifier": "OLD-1", "title": "a", "cycle_name": "Sprint"},
			{"identifier": "OLD-2", "title": "b", "cycle_name": "sprint"}
		]
	}`), &b); err != nil {
		t.Fatal(err)
	}
	res, err := st.ImportProjectBundle(admin.ID, &b)
	if err != nil {
		t.Fatalf("import a bundle with same-named cycles: %v", err)
	}
	cycles, err := st.ListCycles(res.Project.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(cycles) != 1 || cycles[0].IssueCount != 2 || cycles[0].Name != "Sprint" || cycles[0].Description != "first" || cycles[0].Status != "upcoming" {
		t.Errorf("want one cycle, the first of the bundle, holding both issues; got %+v", cycles)
	}
}

// States as cycles, Unicode case included; and a same-named pair left by an
// older version still takes its own name in a PATCH.
func TestStateNamesUniqueAndLegacyPairsKeepWorking(t *testing.T) {
	st := newTestStore(t)
	p, err := st.CreateProject("DEV", "Dev", "")
	if err != nil {
		t.Fatal(err)
	}
	doing, err := st.CreateWorkflowState(p.ID, "Đang làm", "started", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateWorkflowState(p.ID, "ĐANG LÀM", "started", "", 0); !errors.Is(err, ErrConflict) {
		t.Errorf("CreateWorkflowState with a taken name: %v, want ErrConflict", err)
	}
	if _, err := st.UpdateWorkflowState(doing.ID, "todo", "", "", nil); !errors.Is(err, ErrConflict) {
		t.Errorf("rename a state onto Todo: %v, want ErrConflict", err)
	}
	if got, err := st.UpdateWorkflowState(doing.ID, "đang LÀM", "", "", nil); err != nil || got.Name != "đang LÀM" {
		t.Errorf("rename a state to its own name in another case: %v %+v", err, got)
	}

	// A legacy pair, as older versions allowed.
	c, err := st.CreateCycle(p.ID, "Sprint", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO cycles (id, project_id, name, description, start_date, end_date, status, created_at) VALUES ('legacy', ?, 'SPRINT', '', '', '', 'active', CURRENT_TIMESTAMP)`,
		`INSERT INTO workflow_states (id, project_id, name, category, color, position) VALUES ('legacy', ?, 'đang làm', 'started', '#64748b', 99000)`,
	} {
		if _, err := st.DB().Exec(q, p.ID); err != nil {
			t.Fatal(err)
		}
	}
	name, status := "sprint", "completed"
	if got, err := st.UpdateCycle(c.ID, UpdateCycleInput{Name: &name, Status: &status}); err != nil || got.Name != "sprint" || got.Status != "completed" {
		t.Errorf("a legacy pair's cycle given its own name: %v %+v", err, got)
	}
	if _, err := st.UpdateWorkflowState(doing.ID, "Đang làm", "", "#ff0000", nil); err != nil {
		t.Errorf("a legacy pair's state given its own name: %v", err)
	}
	other := "Other"
	if _, err := st.UpdateCycle("legacy", UpdateCycleInput{Name: &other}); err != nil {
		t.Errorf("renaming one of a legacy pair away: %v", err)
	}
}
