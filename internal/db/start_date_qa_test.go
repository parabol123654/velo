package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
)

// QA for the Timeline start date: validation edges, atomic refusals,
// concurrent writers, old exports and the batch import's dry run.

func qaSDIssue(t *testing.T, st *Store, admin, start, due string) string {
	t.Helper()
	iss, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "x", StartDate: start, DueDate: due})
	if err != nil {
		t.Fatal(err)
	}
	return iss.Identifier
}

func TestQAStartDatePatchEdges(t *testing.T) {
	st, admin := dueStore(t)
	p := func(s string) *string { return &s }

	// Equal dates are a one-day bar.
	ref := qaSDIssue(t, st, admin, "2026-06-01", "2026-06-01")
	// Clearing the due date while the start is set keeps the start.
	up, err := st.UpdateIssue(admin, ref, UpdateIssueInput{DueDate: p("")})
	if err != nil || up.StartDate != "2026-06-01" || up.DueDate != "" {
		t.Fatalf("clear due: %+v %v", up, err)
	}
	// With no due date, any start is fine; then a due before it is refused.
	if _, err := st.UpdateIssue(admin, ref, UpdateIssueInput{StartDate: p("2030-01-01")}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateIssue(admin, ref, UpdateIssueInput{DueDate: p("2029-12-31")}); !errors.Is(err, ErrValidation) {
		t.Fatalf("due before start: err = %v", err)
	}
	// Clearing the start while the due is set.
	if _, err := st.UpdateIssue(admin, ref, UpdateIssueInput{StartDate: p(""), DueDate: p("2029-12-31")}); err != nil {
		t.Fatal(err)
	}

	// An invalid start with a valid due changes nothing and logs nothing.
	ref2 := qaSDIssue(t, st, admin, "2026-06-01", "2026-06-10")
	before := activityLog(t, st, ref2)
	for _, bad := range []string{"2026-6-2", " 2026-06-02", "2026-06-02T00:00:00Z", "2026-13-01", "0000-00-00", "20260602"} {
		if _, err := st.UpdateIssue(admin, ref2, UpdateIssueInput{StartDate: p(bad), DueDate: p("2026-06-20")}); !errors.Is(err, ErrValidation) {
			t.Errorf("start %q: err = %v, want ErrValidation", bad, err)
		}
	}
	got, _ := st.GetIssue(ref2)
	if got.StartDate != "2026-06-01" || got.DueDate != "2026-06-10" {
		t.Fatalf("after refused patches: start %q due %q", got.StartDate, got.DueDate)
	}
	if after := activityLog(t, st, ref2); !slices.Equal(before, after) {
		t.Fatalf("refused patches logged activity: %q", after)
	}
	// Moving the whole bar past its old due date in one patch.
	if up, err := st.UpdateIssue(admin, ref2, UpdateIssueInput{StartDate: p("2026-07-01"), DueDate: p("2026-07-05")}); err != nil || up.StartDate != "2026-07-01" {
		t.Fatalf("move both: %+v %v", up, err)
	}
	want := []string{"start_date: 2026-06-01 -> 2026-07-01", "due_date: 2026-06-10 -> 2026-07-05"}
	if after := activityLog(t, st, ref2); !slices.Equal(after, want) {
		t.Fatalf("activity = %q, want %q", after, want)
	}
	// A patch setting the same start logs nothing.
	if _, err := st.UpdateIssue(admin, ref2, UpdateIssueInput{StartDate: p("2026-07-01")}); err != nil {
		t.Fatal(err)
	}
	if after := activityLog(t, st, ref2); !slices.Equal(after, want) {
		t.Fatalf("no-op patch logged: %q", after)
	}
	// Far years still compare as dates.
	if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "y", StartDate: "9999-12-31", DueDate: "0001-01-01"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("start 9999 after due 0001: err = %v", err)
	}
}

// Two writers move the start later and the due date earlier at the same
// time. Each patch alone is valid against what it read; the result must
// never have start after due.
func TestQAStartDateConcurrentWritersNeverCross(t *testing.T) {
	st, admin := dueStore(t)
	ref := qaSDIssue(t, st, admin, "2026-01-01", "2026-03-01")
	const n = 60
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for k := 1; k <= n; k++ {
			s := fmt.Sprintf("2026-01-%02d", 1+k%28)
			if k > 28 {
				s = fmt.Sprintf("2026-02-%02d", 1+k%28)
			}
			_, _ = st.UpdateIssue(admin, ref, UpdateIssueInput{StartDate: &s})
		}
	}()
	go func() {
		defer wg.Done()
		for k := 1; k <= n; k++ {
			d := fmt.Sprintf("2026-02-%02d", 28-k%28)
			if k > 28 {
				d = fmt.Sprintf("2026-01-%02d", 28-k%28)
			}
			_, _ = st.UpdateIssue(admin, ref, UpdateIssueInput{DueDate: &d})
		}
	}()
	wg.Wait()
	got, err := st.GetIssue(ref)
	if err != nil {
		t.Fatal(err)
	}
	if got.StartDate > got.DueDate {
		t.Fatalf("start %s is after due %s", got.StartDate, got.DueDate)
	}
	var bad int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM issues WHERE start_date > due_date`).Scan(&bad); err != nil || bad != 0 {
		t.Fatalf("rows with start after due: %d %v", bad, err)
	}
}

// An export written before start_date existed has no such key; it imports,
// and the issues have no start date.
func TestQAStartDateOldExportImports(t *testing.T) {
	st, admin := dueStore(t)
	qaSDIssue(t, st, admin, "", "2026-05-02")
	b, err := st.ExportProjectJSON("DEV")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	var generic map[string]any
	_ = json.Unmarshal(raw, &generic)
	for _, it := range generic["issues"].([]any) {
		delete(it.(map[string]any), "start_date")
	}
	generic["project"].(map[string]any)["key"] = "OLD"
	raw, _ = json.Marshal(generic)
	var old ExportBundle
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportProjectBundle(admin, &old); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetIssue("OLD-1")
	if err != nil || got.StartDate != "" || got.DueDate != "2026-05-02" {
		t.Fatalf("imported: %+v %v", got, err)
	}
	// And a round trip of a start-only issue keeps it.
	qaSDIssue(t, st, admin, "2026-04-01", "")
	b, _ = st.ExportProjectJSON("DEV")
	b.Project.Key, b.Project.Name = "RT", "RT"
	if _, err := st.ImportProjectBundle(admin, b); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetIssue("RT-2"); got.StartDate != "2026-04-01" || got.DueDate != "" {
		t.Fatalf("round trip start-only: start %q due %q", got.StartDate, got.DueDate)
	}
}

func TestQAStartDateBatchImportDryRun(t *testing.T) {
	st, admin := dueStore(t)
	ok := &ImportBatch{Source: "s", Issues: []ImportIssue{
		{ExternalID: "a", Title: "both", StartDate: "2026-05-01", DueDate: "2026-05-01"},
		{ExternalID: "b", Title: "start only", StartDate: "2026-05-01"},
	}}
	if _, err := st.ImportIssues(admin, "DEV", ok, true); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if _, err := st.GetIssue("DEV-1"); err == nil {
		t.Fatal("the dry run created an issue")
	}
	for _, bad := range []ImportIssue{
		{ExternalID: "c", Title: "t", StartDate: "2026-02-30"},
		{ExternalID: "d", Title: "t", StartDate: "2026-05-02", DueDate: "2026-05-01"},
	} {
		b := &ImportBatch{Source: "s", Issues: []ImportIssue{ok.Issues[0], bad}}
		if _, err := st.ImportIssues(admin, "DEV", b, true); !errors.Is(err, ErrValidation) {
			t.Errorf("dry run with %+v: err = %v", bad, err)
		}
		if _, err := st.ImportIssues(admin, "DEV", b, false); !errors.Is(err, ErrValidation) {
			t.Errorf("import with %+v: err = %v", bad, err)
		}
	}
	if _, err := st.GetIssue("DEV-1"); err == nil {
		t.Fatal("a refused batch created an issue")
	}
	if _, err := st.ImportIssues(admin, "DEV", ok, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetIssue("DEV-2"); got.StartDate != "2026-05-01" || got.DueDate != "" {
		t.Fatalf("start only: %+v", got)
	}
}
