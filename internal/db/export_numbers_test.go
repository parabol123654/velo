package db

import (
	"errors"
	"strings"
	"testing"
)

// Export, delete and import keep every issue's KEY-N, gaps included, so the
// "DEV-n" written in descriptions and comments still points at the same issue.
func TestJSONRoundTripKeepsIssueNumbers(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	p, err := st.CreateProject("DEV", "Dev", "")
	if err != nil {
		t.Fatal(err)
	}
	states, _ := st.ListWorkflowStates(p.ID)
	stateOf := map[string]string{}
	for _, s := range states {
		stateOf[s.Name] = s.ID
	}
	// DEV-1 in Todo, DEV-2 in Backlog (board order puts DEV-2 first),
	// DEV-3 deleted (a gap), DEV-4 in Done mentioning DEV-1.
	for _, in := range []CreateIssueInput{
		{ProjectRef: "DEV", Title: "first", StateID: stateOf["Todo"]},
		{ProjectRef: "DEV", Title: "second", StateID: stateOf["Backlog"], Description: "see DEV-1"},
		{ProjectRef: "DEV", Title: "deleted"},
		{ProjectRef: "DEV", Title: "fourth", StateID: stateOf["Done"], Description: "after DEV-1"},
	} {
		if _, err := st.CreateIssue(admin.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DeleteIssue("DEV-3"); err != nil {
		t.Fatal(err)
	}
	b, err := st.ExportProjectJSON("DEV")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportProjectJSON(admin.ID, b); err != nil {
		t.Fatal(err)
	}
	for ref, title := range map[string]string{"DEV-1": "first", "DEV-2": "second", "DEV-4": "fourth"} {
		iss, err := st.GetIssue(ref)
		if err != nil || iss.Title != title {
			t.Errorf("%s: %+v %v, want %q", ref, iss, err, title)
		}
	}
	if _, err := st.GetIssue("DEV-3"); err == nil {
		t.Error("DEV-3 exists after import; it was deleted before the export")
	}
	// The next issue gets a number never used before.
	next, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "new"})
	if err != nil || next.Identifier != "DEV-5" {
		t.Errorf("next issue %v %v, want DEV-5", next, err)
	}
}

// A bundle without distinct positive numbers (an older or hand-written one)
// is numbered in order; parents and links follow the issues either way, and
// a copy under another key keeps the numbers.
func TestJSONImportNumberingEdgeCases(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	mk := func(key string, nums ...int) *ExportBundle {
		b := &ExportBundle{Project: Project{Key: key, Name: key}}
		for i, n := range nums {
			b.Issues = append(b.Issues, ExportIssue{Identifier: "OLD-" + string(rune('a'+i)), Number: n, Title: "t" + string(rune('a'+i))})
		}
		return b
	}
	for name, nums := range map[string][]int{"missing": {3, 0}, "duplicate": {4, 4}, "negative": {2, -1}} {
		b := mk(strings.ToUpper(name[:3]), nums...)
		if _, err := st.ImportProjectJSON(admin.ID, b); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for i, want := range []string{"ta", "tb"} {
			ref := b.Project.Key + "-" + string(rune('1'+i))
			if iss, err := st.GetIssue(ref); err != nil || iss.Title != want {
				t.Errorf("%s: %s = %v %v, want %q", name, ref, iss, err, want)
			}
		}
	}

	// Numbers out of board order, a parent and a blocks link, under a new key.
	b := mk("CPY", 7, 2)
	b.Issues[0].ParentIdent = b.Issues[1].Identifier
	b.Links = []ExportLink{{Source: b.Issues[1].Identifier, Kind: "blocks", Target: b.Issues[0].Identifier}}
	if _, err := st.ImportProjectJSON(admin.ID, b); err != nil {
		t.Fatal(err)
	}
	child, err := st.GetIssue("CPY-7")
	if err != nil || child.Title != "ta" || child.ParentIdentifier != "CPY-2" {
		t.Fatalf("CPY-7 = %+v %v", child, err)
	}
	if child.BlockedByCount != 1 {
		t.Errorf("CPY-7 blocked by %d, want 1 (CPY-2)", child.BlockedByCount)
	}
}

// Numbers that would overflow the project's counter are refused.
func TestJSONImportRefusesHugeNumbers(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	for _, b := range []*ExportBundle{
		{Project: Project{Key: "BIG", Name: "Big"}, Issues: []ExportIssue{{Identifier: "OLD-1", Number: 1 << 62, Title: "t"}}},
		{Project: Project{Key: "SEQ", Name: "Seq", IssueSeq: 1 << 62}, Issues: []ExportIssue{{Identifier: "OLD-1", Number: 1, Title: "t"}}},
	} {
		if _, err := st.ImportProjectJSON(admin.ID, b); !errors.Is(err, ErrValidation) {
			t.Errorf("%s: %v, want a validation error", b.Project.Key, err)
		}
		if _, err := st.GetProject(b.Project.Key); err == nil {
			t.Errorf("%s was created", b.Project.Key)
		}
	}
}
