package db

import (
	"encoding/json"
	"errors"
	"testing"
)

// A bundle repeating states and cycles (any case, outer spaces): the first
// of each counts, with its fields, and every issue lands in it.
func TestQAUniqueNamesBundleDuplicates(t *testing.T) {
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("a@velo.dev", "Admin", "password123")
	if err != nil {
		t.Fatal(err)
	}
	var b ExportBundle
	if err := json.Unmarshal([]byte(`{
		"project": {"key": "DUP", "name": "Dup"},
		"states": [
			{"name": "Doing", "category": "started", "color": "#111111"},
			{"name": " DOING ", "category": "completed", "color": "#222222"},
			{"name": "Done", "category": "completed"}
		],
		"cycles": [
			{"name": "Đợt 1", "description": "first", "start_date": "2026-01-01", "status": "upcoming"},
			{"name": " ĐỢT 1 ", "description": "second", "start_date": "2026-02-01", "status": "completed"},
			{"name": "đợt 1", "description": "third", "status": "active"}
		],
		"issues": [
			{"identifier": "DUP-1", "number": 1, "title": "a", "cycle_name": "Đợt 1", "state_name": "doing"},
			{"identifier": "DUP-2", "number": 2, "title": "b", "cycle_name": "ĐỢT 1", "state_name": "DOING"},
			{"identifier": "DUP-3", "number": 3, "title": "c", "cycle_name": " đợt 1", "state_name": "Done"}
		]
	}`), &b); err != nil {
		t.Fatal(err)
	}
	res, err := st.ImportProjectBundle(admin.ID, &b)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	cycles, _ := st.ListCycles(res.Project.ID)
	if len(cycles) != 1 {
		t.Fatalf("cycles: %+v", cycles)
	}
	c := cycles[0]
	if c.Name != "Đợt 1" || c.Description != "first" || c.StartDate != "2026-01-01" || c.Status != "upcoming" || c.IssueCount != 3 {
		t.Errorf("merged cycle: %+v", c)
	}
	states, _ := st.ListWorkflowStates(res.Project.ID)
	if len(states) != 2 || states[0].Name != "Doing" || states[0].Category != "started" || states[0].Color != "#111111" {
		t.Errorf("states: %+v", states)
	}
	// The imported project then refuses new duplicates.
	if _, err := st.CreateCycle(res.Project.ID, "đỢt 1", "", "", "", ""); !errors.Is(err, ErrConflict) {
		t.Errorf("create after import: %v", err)
	}
	if _, err := st.CreateWorkflowState(res.Project.ID, "doing", "started", "", 0); !errors.Is(err, ErrConflict) {
		t.Errorf("create state after import: %v", err)
	}
}

// Export then import of a project an older version left with a same-named
// pair of cycles and of states: the import succeeds with one of each, keeps
// every issue, and a second round trip changes nothing more.
func TestQAUniqueNamesLegacyRoundTrip(t *testing.T) {
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("a@velo.dev", "Admin", "password123")
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject("SRC", "Src", "")
	if err != nil {
		t.Fatal(err)
	}
	first, err := st.CreateCycle(p.ID, "Sprint", "a", "", "", "active")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO cycles (id, project_id, name, description, start_date, end_date, status, created_at) VALUES ('legacy-c', ?, 'SPRINT', 'b', '', '', 'completed', '2000-01-01 00:00:00')`,
		`INSERT INTO workflow_states (id, project_id, name, category, color, position) VALUES ('legacy-s', ?, 'todo', 'started', '#64748b', 99000)`,
	} {
		if _, err := st.DB().Exec(q, p.ID); err != nil {
			t.Fatal(err)
		}
	}
	for _, in := range []CreateIssueInput{
		{ProjectRef: "SRC", Title: "one", CycleID: first.ID},
		{ProjectRef: "SRC", Title: "two", CycleID: "legacy-c", StateID: "legacy-s"},
	} {
		if _, err := st.CreateIssue(admin.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	key := "SRC"
	for _, next := range []string{"RT1", "RT2"} {
		b, err := st.ExportProjectJSON(key)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(b)
		var again ExportBundle
		if err := json.Unmarshal(raw, &again); err != nil {
			t.Fatal(err)
		}
		again.Project.Key = next
		np, err := st.ImportProjectJSON(admin.ID, &again)
		if err != nil {
			t.Fatalf("import %s: %v", next, err)
		}
		cycles, _ := st.ListCycles(np.ID)
		if len(cycles) != 1 || cycles[0].IssueCount != 2 {
			t.Errorf("%s cycles: %+v", next, cycles)
		}
		states, _ := st.ListWorkflowStates(np.ID)
		n := 0
		for _, s := range states {
			if foldKey(s.Name) == "todo" {
				n++
			}
		}
		if n != 1 || len(states) != 6 {
			t.Errorf("%s states: %+v", next, states)
		}
		key = next
	}
}
