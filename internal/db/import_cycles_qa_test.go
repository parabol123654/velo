package db

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// qaCycImport imports b and fails unless it is refused with a validation
// error containing every want, leaving no project with b's key.
func qaCycRefused(t *testing.T, st *Store, actor string, b *ExportBundle, want ...string) {
	t.Helper()
	_, err := st.ImportProjectJSON(actor, b)
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("want ErrValidation, got %v", err)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Fatalf("error %q does not contain %q", err, w)
		}
	}
	if _, err := st.GetProject(b.Project.Key); err == nil {
		t.Fatalf("refused import (%v) created project %s", err, b.Project.Key)
	}
}

func qaCycByName(t *testing.T, st *Store, projectID string) map[string]Cycle {
	t.Helper()
	cycles, err := st.ListCycles(projectID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Cycle{}
	for _, c := range cycles {
		out[c.Name] = c
	}
	return out
}

// Export then import (through JSON, as on the wire) keeps every cycle with
// its status, description and dates, and every issue in its cycle.
func TestQAImportCyclesRoundTrip(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	src, err := st.CreateProject("SRC", "Source", "")
	if err != nil {
		t.Fatal(err)
	}
	type cyc struct{ name, desc, start, end, status string }
	want := []cyc{
		{"Sprint 1", "first", "2026-01-01", "2026-01-14", "completed"},
		{"Đợt 2", "thứ hai", "2026-01-15", "2026-01-28", "active"},
		{"Τέλος", "", "", "", "upcoming"},
	}
	ids := map[string]string{}
	for _, c := range want {
		created, err := st.CreateCycle(src.ID, c.name, c.desc, c.start, c.end, c.status)
		if err != nil {
			t.Fatal(err)
		}
		ids[c.name] = created.ID
	}
	issueCycle := []string{"Sprint 1", "Sprint 1", "Đợt 2", "Τέλος", ""}
	for i, name := range issueCycle {
		if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "SRC", Title: "issue " + string(rune('A'+i)), CycleID: ids[name]}); err != nil {
			t.Fatal(err)
		}
	}
	b, err := st.ExportProjectJSON("SRC")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	var back ExportBundle
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	back.Project.Key = "DST"
	proj, err := st.ImportProjectJSON(admin.ID, &back)
	if err != nil {
		t.Fatalf("round trip import: %v", err)
	}
	got := qaCycByName(t, st, proj.ID)
	if len(got) != len(want) {
		t.Fatalf("want %d cycles, got %+v", len(want), got)
	}
	for _, w := range want {
		g, ok := got[w.name]
		if !ok || g.Status != w.status || g.Description != w.desc || g.StartDate != w.start || g.EndDate != w.end {
			t.Fatalf("cycle %q: want %+v, got %+v", w.name, w, g)
		}
	}
	if got["Sprint 1"].IssueCount != 2 || got["Đợt 2"].IssueCount != 1 || got["Τέλος"].IssueCount != 1 {
		t.Fatalf("issue counts: %+v", got)
	}
	for i, name := range issueCycle {
		ident := "DST-" + string(rune('1'+i))
		iss, err := st.GetIssue(ident)
		if err != nil {
			t.Fatal(err)
		}
		if iss.CycleName != name {
			t.Fatalf("%s: want cycle %q, got %q", ident, name, iss.CycleName)
		}
	}
}

// A status is matched exactly, as CreateCycle and UpdateCycle match it:
// other case or surrounding spaces are refused with the status quoted.
func TestQAImportCycleStatusVariants(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	for _, status := range []string{"Active", "ACTIVE", " active", "active ", "completed\n", "upcoming\t", "done", "null", "planned"} {
		b := &ExportBundle{
			Project: Project{Key: "IMP", Name: "Imported"},
			Cycles:  []Cycle{{Name: "  Sprint 1  ", Status: status}},
			Issues:  []ExportIssue{{Identifier: "OLD-1", Title: "a", CycleName: "Sprint 1"}},
		}
		quoted, _ := json.Marshal(status) // %q and JSON agree for these
		qaCycRefused(t, st, admin.ID, b, `cycle "Sprint 1" has an unknown status `+string(quoted))
	}
	// The three valid statuses and none (active) import.
	b := &ExportBundle{
		Project: Project{Key: "IMP", Name: "Imported"},
		Cycles: []Cycle{
			{Name: "u", Status: "upcoming"}, {Name: "a", Status: "active"},
			{Name: "c", Status: "completed"}, {Name: "n"},
		},
	}
	proj, err := st.ImportProjectJSON(admin.ID, b)
	if err != nil {
		t.Fatalf("valid statuses: %v", err)
	}
	got := qaCycByName(t, st, proj.ID)
	if got["u"].Status != "upcoming" || got["a"].Status != "active" || got["c"].Status != "completed" || got["n"].Status != "active" {
		t.Fatalf("statuses: %+v", got)
	}
}

// Names: surrounding whitespace is ignored, case is ignored with Unicode
// (final sigma, Vietnamese, German sharp s), a blank cycle_name means no
// cycle, and a blank cycle name (NBSP, tabs) is refused.
func TestQAImportCycleNameVariants(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	b := &ExportBundle{
		Project: Project{Key: "IMP", Name: "Imported"},
		Cycles: []Cycle{
			{Name: "  Τέλος  ", Status: "active"},
			{Name: "\tĐợt Một\n", Status: "upcoming"},
			{Name: "Straße", Status: "completed"},
			{Name: strings.Repeat("x", 5000)},
		},
		Issues: []ExportIssue{
			{Identifier: "OLD-1", Title: "sigma", CycleName: "ΤΈΛΟΣ"},
			{Identifier: "OLD-2", Title: "vi", CycleName: "  đợt một "},
			{Identifier: "OLD-3", Title: "blank", CycleName: "   \t "},
			{Identifier: "OLD-4", Title: "sharp s", CycleName: "STRAẞE"},
			{Identifier: "OLD-5", Title: "long", CycleName: strings.Repeat("X", 5000)},
			{Identifier: "OLD-6", Title: "lower sigma", CycleName: "τέλοσ"},
		},
	}
	proj, err := st.ImportProjectJSON(admin.ID, b)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	got := qaCycByName(t, st, proj.ID)
	if len(got) != 4 || got["Τέλος"].Status != "active" || got["Đợt Một"].Status != "upcoming" || got["Straße"].Status != "completed" {
		t.Fatalf("cycles (names should be trimmed): %+v", got)
	}
	for ident, want := range map[string]string{
		"IMP-1": "Τέλος", "IMP-2": "Đợt Một", "IMP-3": "", "IMP-4": "Straße",
		"IMP-5": strings.Repeat("x", 5000), "IMP-6": "Τέλος",
	} {
		iss, err := st.GetIssue(ident)
		if err != nil {
			t.Fatal(err)
		}
		if iss.CycleName != want {
			t.Fatalf("%s: want cycle %.20q, got %.20q", ident, want, iss.CycleName)
		}
	}

	for _, name := range []string{"", "   ", "\t\n", " ", "　"} {
		bad := &ExportBundle{Project: Project{Key: "BAD", Name: "Bad"}, Cycles: []Cycle{{Name: "ok"}, {Name: name, Status: "active"}}}
		qaCycRefused(t, st, admin.ID, bad, "cycle with no name")
	}
}

// Every issue naming an undefined cycle is listed, in bundle order, with
// its cycle_name as written; names differing inside (two spaces, other
// accent) do not match; the check runs whatever else the bundle holds.
func TestQAImportUnknownCyclesListed(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	b := &ExportBundle{
		Project: Project{Key: "IMP", Name: "Imported"},
		Labels:  []Label{{Name: "lỗi", Color: "#ff0000"}},
		Cycles:  []Cycle{{Name: "Sprint 1"}, {Name: "Đợt 1"}},
		Issues: []ExportIssue{
			{Identifier: "OLD-1", Title: "ok", CycleName: "sprint 1", Labels: []string{"LỖI"}},
			{Identifier: "OLD-2", Title: "two spaces", CycleName: "Sprint  1"},
			{Identifier: "OLD-3", Title: "ok"},
			{Identifier: "OLD-4", Title: "other accent", CycleName: "Đốt 1"},
			{Identifier: "OLD-5", Title: "no d-stroke", CycleName: "Dot 1"},
		},
		Links: []ExportLink{{Source: "OLD-1", Kind: "blocks", Target: "OLD-3"}},
	}
	qaCycRefused(t, st, admin.ID, b,
		`issues use cycles the bundle does not define: OLD-2: "Sprint  1", OLD-4: "Đốt 1", OLD-5: "Dot 1"`)
	if strings.Contains(func() string { _, err := st.ImportProjectJSON(admin.ID, b); return err.Error() }(), "OLD-1") {
		t.Fatal("matching issue OLD-1 listed as unknown")
	}

	// Cycles are checked before links: an unknown cycle is reported even
	// when a link is bad too, and nothing is created either way.
	b.Issues = b.Issues[:3]
	b.Links = []ExportLink{{Source: "OLD-1", Kind: "blocks", Target: "OLD-9"}}
	qaCycRefused(t, st, admin.ID, b, `OLD-2: "Sprint  1"`)
}

// The shared status set did not change what CreateCycle and UpdateCycle
// accept.
func TestQACycleStatusesCreateAndUpdate(t *testing.T) {
	st := newTestStore(t)
	p, _ := st.CreateProject("DEV", "Dev", "")
	c, err := st.CreateCycle(p.ID, "S", "", "", "", "")
	if err != nil || c.Status != "active" {
		t.Fatalf("empty status: %+v %v", c, err)
	}
	for _, s := range []string{"upcoming", "active", "completed"} {
		if _, err := st.CreateCycle(p.ID, "S "+s, "", "", "", s); err != nil {
			t.Fatalf("create %q: %v", s, err)
		}
		s := s
		got, err := st.UpdateCycle(c.ID, UpdateCycleInput{Status: &s})
		if err != nil || got.Status != s {
			t.Fatalf("update %q: %+v %v", s, got, err)
		}
	}
	for _, s := range []string{"", "Active", " active", "done", "COMPLETED"} {
		if _, err := st.CreateCycle(p.ID, "bad", "", "", "", s); s != "" && !errors.Is(err, ErrValidation) {
			t.Fatalf("create %q: want validation error, got %v", s, err)
		}
		s := s
		if _, err := st.UpdateCycle(c.ID, UpdateCycleInput{Status: &s}); !errors.Is(err, ErrValidation) {
			t.Fatalf("update %q: want validation error, got %v", s, err)
		}
	}
}

// The batch import (other trackers) accepts and refuses the same statuses
// as before: none means upcoming, wrong case is refused before writing.
func TestQABatchImportCycleStatuses(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	p, _ := st.CreateProject("DEV", "Dev", "")
	for _, s := range []string{"Active", " active", "done", "UPCOMING"} {
		b := &ImportBatch{Source: "qa", Cycles: []ImportCycle{{Name: "Sprint", Status: s}}, Issues: []ImportIssue{{ExternalID: "1", Title: "a", Cycle: "Sprint"}}}
		if _, err := st.ImportIssues(admin.ID, "DEV", b, false); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "invalid status") {
			t.Fatalf("batch status %q: want validation error, got %v", s, err)
		}
	}
	if cycles, _ := st.ListCycles(p.ID); len(cycles) != 0 {
		t.Fatalf("refused batches created cycles: %+v", cycles)
	}
	b := &ImportBatch{Source: "qa",
		Cycles: []ImportCycle{{Name: "None"}, {Name: "Done", Status: "completed"}},
		Issues: []ImportIssue{{ExternalID: "1", Title: "a", Cycle: "none"}, {ExternalID: "2", Title: "b", Cycle: "DONE"}}}
	if _, err := st.ImportIssues(admin.ID, "DEV", b, false); err != nil {
		t.Fatalf("valid batch: %v", err)
	}
	got := qaCycByName(t, st, p.ID)
	// The batch names the cycle as the issue writes it.
	statuses := map[string]string{}
	for _, c := range got {
		statuses[foldKey(c.Name)] = c.Status
	}
	if statuses["none"] != "upcoming" || statuses["done"] != "completed" || len(got) != 2 {
		t.Fatalf("batch cycles: %+v", got)
	}
}
