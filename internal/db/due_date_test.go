package db

import (
	"errors"
	"slices"
	"testing"
)

// #5: an optional due date on issues.

func dueStore(t *testing.T) (*Store, string) {
	t.Helper()
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	return st, admin.ID
}

func TestDueDateCreateUpdateClear(t *testing.T) {
	st, admin := dueStore(t)
	iss, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "a", DueDate: "2026-12-31"})
	if err != nil {
		t.Fatal(err)
	}
	if iss.DueDate != "2026-12-31" {
		t.Fatalf("created due_date = %q", iss.DueDate)
	}
	plain, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if plain.DueDate != "" {
		t.Fatalf("no due date given, got %q", plain.DueDate)
	}
	d := "2027-01-15"
	up, err := st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{DueDate: &d})
	if err != nil {
		t.Fatal(err)
	}
	if up.DueDate != d {
		t.Fatalf("updated due_date = %q", up.DueDate)
	}
	empty := ""
	up, err = st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{DueDate: &empty})
	if err != nil {
		t.Fatal(err)
	}
	if up.DueDate != "" {
		t.Fatalf("cleared due_date = %q", up.DueDate)
	}
	want := []string{"due_date: 2026-12-31 -> 2027-01-15", "due_date: 2027-01-15 -> "}
	if got := activityLog(t, st, iss.Identifier); !slices.Equal(got, want) {
		t.Fatalf("activity = %q, want %q", got, want)
	}
}

func TestDueDateRejectsInvalid(t *testing.T) {
	st, admin := dueStore(t)
	for _, bad := range []string{"2026-13-01", "2026-02-30", "2026-1-5", "31/12/2026", "2026-12-31T00:00:00Z", "tomorrow", " 2026-12-31"} {
		if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "x", DueDate: bad}); !errors.Is(err, ErrValidation) {
			t.Errorf("create with due_date %q: err = %v, want ErrValidation", bad, err)
		}
	}
	iss, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "y"})
	if err != nil {
		t.Fatal(err)
	}
	bad := "2026-02-30"
	if _, err := st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{DueDate: &bad}); !errors.Is(err, ErrValidation) {
		t.Fatalf("update with bad due_date: err = %v, want ErrValidation", err)
	}
}

func TestDueDateQueries(t *testing.T) {
	st, admin := dueStore(t)
	defer func(f func() string) { today = f }(today)
	today = func() string { return "2026-06-15" }

	mk := func(title, due string) {
		t.Helper()
		if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: title, DueDate: due}); err != nil {
			t.Fatal(err)
		}
	}
	mk("past open", "2026-06-14")
	mk("today", "2026-06-15")
	mk("future", "2026-07-01")
	mk("undated", "")
	mk("past done", "2026-01-01")
	mk("past canceled", "2026-01-02")
	for title, state := range map[string]string{"past done": "Done", "past canceled": "Canceled"} {
		issues, err := st.ListIssues(IssueFilter{ProjectRef: "DEV", Query: title})
		if err != nil || len(issues) != 1 {
			t.Fatalf("find %q: %v %v", title, issues, err)
		}
		if _, err := st.UpdateIssue(admin, issues[0].Identifier, UpdateIssueInput{StateID: &state}); err != nil {
			t.Fatal(err)
		}
	}
	titles := func(q string) []string {
		t.Helper()
		f, err := ParseIssueQuery(q)
		if err != nil {
			t.Fatalf("parse %q: %v", q, err)
		}
		f.ProjectRef = "DEV"
		issues, err := st.ListIssues(f)
		if err != nil {
			t.Fatalf("list %q: %v", q, err)
		}
		var out []string
		for _, it := range issues {
			out = append(out, it.Title)
		}
		slices.Sort(out)
		return out
	}
	if got, want := titles("is:overdue"), []string{"past open"}; !slices.Equal(got, want) {
		t.Errorf("is:overdue = %q, want %q", got, want)
	}
	if got, want := titles("has:due"), []string{"future", "past canceled", "past done", "past open", "today"}; !slices.Equal(got, want) {
		t.Errorf("has:due = %q, want %q", got, want)
	}
	if got, want := titles("no:due"), []string{"undated"}; !slices.Equal(got, want) {
		t.Errorf("no:due = %q, want %q", got, want)
	}
	if got, want := titles("has:due has:parent"), []string(nil); !slices.Equal(got, want) {
		t.Errorf("has:due has:parent = %q, want none", got)
	}
	for _, bad := range []string{"has:due no:due", "has:due has:due", "has:deadline"} {
		if _, err := ParseIssueQuery(bad); !errors.Is(err, ErrValidation) {
			t.Errorf("parse %q: err = %v, want ErrValidation", bad, err)
		}
	}
}

func TestMigrateAddsDueDate(t *testing.T) {
	st, admin := dueStore(t)
	if _, err := st.db.Exec(`ALTER TABLE issues DROP COLUMN due_date`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrate(); err != nil {
		t.Fatalf("migrate old db: %v", err)
	}
	if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "a", DueDate: "2026-12-31"}); err != nil {
		t.Fatalf("create after migrate: %v", err)
	}
}

func TestDueDateExportImport(t *testing.T) {
	st, admin := dueStore(t)
	if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "dated", DueDate: "2026-12-31"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "undated"}); err != nil {
		t.Fatal(err)
	}
	b, err := st.ExportProjectJSON("DEV")
	if err != nil {
		t.Fatal(err)
	}
	b.Project.Key = "CPY"
	b.Project.Name = "Copy"
	if _, err := st.ImportProjectJSON(admin, b); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	issues, err := st.ListIssues(IssueFilter{ProjectRef: "CPY"})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range issues {
		got[it.Title] = it.DueDate
	}
	if got["dated"] != "2026-12-31" || got["undated"] != "" {
		t.Fatalf("imported due dates = %v", got)
	}
	b.Project.Key = "BAD"
	b.Issues[0].DueDate = "2026-02-30"
	if _, err := st.ImportProjectJSON(admin, b); !errors.Is(err, ErrValidation) {
		t.Fatalf("import with bad due_date: err = %v, want ErrValidation", err)
	}
	if _, err := st.GetProject("BAD"); err == nil {
		t.Fatal("a bundle with a bad due date created its project")
	}
}

// The batch importer keeps due_date, and checks it before writing anything,
// in a dry run too.
func TestDueDateBatchImport(t *testing.T) {
	st, admin := dueStore(t)
	b := &ImportBatch{Source: "test", Issues: []ImportIssue{
		{ExternalID: "X-1", Title: "dated", DueDate: "2026-12-31"},
		{ExternalID: "X-2", Title: "undated"},
	}}
	if _, err := st.ImportIssues(admin, "DEV", b, false); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	issues, err := st.ListIssues(IssueFilter{ProjectRef: "DEV"})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range issues {
		got[it.Title] = it.DueDate
	}
	if got["dated"] != "2026-12-31" || got["undated"] != "" {
		t.Fatalf("imported due dates = %v", got)
	}
	bad := &ImportBatch{Source: "test", Issues: []ImportIssue{
		{ExternalID: "Y-1", Title: "fine"},
		{ExternalID: "Y-2", Title: "bad", DueDate: "2026-02-30"},
	}}
	for _, dry := range []bool{true, false} {
		if _, err := st.ImportIssues(admin, "DEV", bad, dry); !errors.Is(err, ErrValidation) {
			t.Fatalf("dry run %v, bad due_date: err = %v, want ErrValidation", dry, err)
		}
	}
	if after, _ := st.ListIssues(IssueFilter{ProjectRef: "DEV"}); len(after) != 2 {
		t.Fatalf("a batch with a bad due date wrote issues: %d now", len(after))
	}
}

// An issue written before the column existed reads back without a due date.
func TestMigrateOldIssueHasNoDueDate(t *testing.T) {
	st, admin := dueStore(t)
	if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "old"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`ALTER TABLE issues DROP COLUMN due_date`); err != nil {
		t.Fatal(err)
	}
	if err := st.migrate(); err != nil {
		t.Fatal(err)
	}
	iss, err := st.GetIssue("DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	if iss.DueDate != "" {
		t.Fatalf("old issue due_date = %q, want none", iss.DueDate)
	}
}
