package db

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// QA for Known gap 20: JSON import keeps issue numbers.

func qaNumTitles(t *testing.T, st *Store, key string) []string {
	t.Helper()
	issues, err := st.ListIssues(IssueFilter{ProjectRef: key})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, it := range issues {
		out = append(out, it.StateName+":"+it.Identifier+"="+it.Title)
	}
	return out
}

// In one column, numbers out of order (and equal positions, which the board
// breaks by number, highest first) keep the same board order after export
// and import under a new key.
func TestQAImportNumbersKeepBoardOrder(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 6; i++ {
		if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: fmt.Sprintf("t%d", i), StateID: "Todo"}); err != nil {
			t.Fatal(err)
		}
	}
	// DEV-5 and DEV-2 share a position; DEV-6 on top; DEV-3 deleted.
	for ref, pos := range map[string]float64{"DEV-6": 1, "DEV-5": 1500, "DEV-2": 1500} {
		p := pos
		if _, err := st.UpdateIssue(admin.ID, ref, UpdateIssueInput{Position: &p}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DeleteIssue("DEV-3"); err != nil {
		t.Fatal(err)
	}
	before := strings.Join(qaNumTitles(t, st, "DEV"), ",")
	b, err := st.ExportProjectJSON("DEV")
	if err != nil {
		t.Fatal(err)
	}
	b.Project.Key = "CPY"
	if _, err := st.ImportProjectJSON(admin.ID, b); err != nil {
		t.Fatal(err)
	}
	after := strings.ReplaceAll(strings.Join(qaNumTitles(t, st, "CPY"), ","), "CPY-", "DEV-")
	if after != before {
		t.Errorf("board order changed:\nbefore %s\nafter  %s", before, after)
	}
}

// Where the next issue number comes from: the highest of the bundle's
// numbers and its issue_seq; a negative or zero issue_seq is ignored; a
// bundle without issues keeps its issue_seq; a bundle that falls back to
// sequential numbering ignores issue_seq.
func TestQAImportNumbersNextNumber(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	for _, tc := range []struct {
		key  string
		seq  int
		nums []int
		want string
	}{
		{"LOW", 2, []int{5, 9}, "LOW-10"},
		{"HIGH", 40, []int{5, 9}, "HIGH-41"},
		{"NEG", -7, []int{3}, "NEG-4"},
		{"EMPTY", 7, nil, "EMPTY-8"},
		{"FALL", 40, []int{5, 5}, "FALL-3"},
		{"ZERO", 40, []int{0, 0}, "ZERO-3"},
	} {
		b := &ExportBundle{Project: Project{Key: tc.key, Name: tc.key, IssueSeq: tc.seq}}
		for i, n := range tc.nums {
			b.Issues = append(b.Issues, ExportIssue{Identifier: fmt.Sprintf("OLD-x%d", i), Number: n, Title: fmt.Sprint("t", i)})
		}
		p, err := st.ImportProjectJSON(admin.ID, b)
		if err != nil {
			t.Fatalf("%s: %v", tc.key, err)
		}
		iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: tc.key, Title: "next"})
		if err != nil || iss.Identifier != tc.want {
			t.Errorf("%s (answer issue_seq %d): next issue %v %v, want %s", tc.key, p.IssueSeq, iss, err, tc.want)
		}
	}
}

// Numbers that look like identifiers of another project, or that disagree
// with the identifiers, follow the number field; parents and links follow
// the identifiers.
func TestQAImportNumbersFollowNumberField(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	b := &ExportBundle{
		Project: Project{Key: "NEW", Name: "New"},
		Issues: []ExportIssue{
			{Identifier: "OLD-1", Number: 3, Title: "was one"},
			{Identifier: "OLD-3", Number: 1, Title: "was three", ParentIdent: "OLD-1"},
		},
		Links: []ExportLink{{Source: "OLD-1", Kind: "relates", Target: "OLD-3"}},
	}
	if _, err := st.ImportProjectJSON(admin.ID, b); err != nil {
		t.Fatal(err)
	}
	one, err := st.GetIssue("NEW-1")
	if err != nil || one.Title != "was three" || one.ParentIdentifier != "NEW-3" {
		t.Errorf("NEW-1 = %+v %v", one, err)
	}
}

// A refused or failed import with numbers changes nothing elsewhere: an
// existing project with the bundle's key keeps its issues and counter.
func TestQAImportNumbersKeyTakenChangesNothing(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "mine"}); err != nil {
		t.Fatal(err)
	}
	b := &ExportBundle{Project: Project{Key: "DEV", Name: "Dev", IssueSeq: 50}, Issues: []ExportIssue{{Identifier: "DEV-1", Number: 1, Title: "theirs"}, {Identifier: "DEV-40", Number: 40, Title: "x"}}}
	if _, err := st.ImportProjectJSON(admin.ID, b); !errors.Is(err, ErrConflict) {
		t.Fatalf("import over DEV: %v, want a conflict", err)
	}
	if iss, err := st.GetIssue("DEV-1"); err != nil || iss.Title != "mine" {
		t.Errorf("DEV-1 = %v %v", iss, err)
	}
	if iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "n"}); err != nil || iss.Identifier != "DEV-2" {
		t.Errorf("next DEV issue %v %v, want DEV-2", iss, err)
	}
}

// Someone creates issues in the new project while it is being imported (it
// is listed as soon as it exists). The import must still succeed and keep
// every bundle number; the other issues get numbers no bundle issue has.
// Before the change, such an import succeeded (with shifted numbers). The
// race needs the interleaving, so a run may pass by luck on broken code,
// never fail on correct code.
func TestQAImportNumbersConcurrentCreate(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	const n = 300
	b := &ExportBundle{Project: Project{Key: "RACE", Name: "Race"}}
	for i := 0; i < n; i++ {
		// Highest number first, as a board often lists them.
		b.Issues = append(b.Issues, ExportIssue{Identifier: fmt.Sprintf("OLD-%d", n-i), Number: n - i, Title: fmt.Sprintf("bundle %d", n-i)})
	}
	var done atomic.Bool
	var wg sync.WaitGroup
	var made atomic.Int64
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !done.Load() {
				if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "RACE", Title: "racer"}); err == nil {
					made.Add(1)
				}
			}
		}()
	}
	_, err := st.ImportProjectJSON(admin.ID, b)
	done.Store(true)
	wg.Wait()
	if err != nil {
		t.Fatalf("import with concurrent creates (%d racer issues made): %v", made.Load(), err)
	}
	for i := 1; i <= n; i++ {
		iss, err := st.GetIssue(fmt.Sprintf("RACE-%d", i))
		if err != nil || iss.Title != fmt.Sprintf("bundle %d", i) {
			t.Fatalf("RACE-%d = %v %v, want title %q (%d racer issues made)", i, iss, err, fmt.Sprintf("bundle %d", i), made.Load())
		}
	}
}
