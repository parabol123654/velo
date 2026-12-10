package db

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

// Timeline: an optional start date on issues, no later than the due date.

func TestStartDateCreateUpdateClear(t *testing.T) {
	st, admin := dueStore(t)
	iss, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "a", StartDate: "2026-12-01", DueDate: "2026-12-31"})
	if err != nil {
		t.Fatal(err)
	}
	if iss.StartDate != "2026-12-01" || iss.DueDate != "2026-12-31" {
		t.Fatalf("created start/due = %q/%q", iss.StartDate, iss.DueDate)
	}
	if got, _ := st.GetIssue(iss.Identifier); got.StartDate != "2026-12-01" {
		t.Fatalf("read back start_date = %q", got.StartDate)
	}
	d := "2026-12-10"
	up, err := st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{StartDate: &d})
	if err != nil {
		t.Fatal(err)
	}
	if up.StartDate != d {
		t.Fatalf("updated start_date = %q", up.StartDate)
	}
	empty := ""
	if up, err = st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{StartDate: &empty}); err != nil || up.StartDate != "" {
		t.Fatalf("cleared start_date = %q %v", up.StartDate, err)
	}
	// Only a start date is allowed too.
	if only, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "b", StartDate: "2026-11-01"}); err != nil || only.StartDate != "2026-11-01" {
		t.Fatalf("start only: %+v %v", only, err)
	}
	want := []string{"start_date: 2026-12-01 -> 2026-12-10", "start_date: 2026-12-10 -> "}
	if got := activityLog(t, st, iss.Identifier); !slices.Equal(got, want) {
		t.Fatalf("activity = %q, want %q", got, want)
	}
}

func TestStartDateRejectsInvalid(t *testing.T) {
	st, admin := dueStore(t)
	for _, bad := range []string{"2026-02-30", "2026-1-5", "soon"} {
		if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "x", StartDate: bad}); !errors.Is(err, ErrValidation) {
			t.Errorf("create with start_date %q: err = %v, want ErrValidation", bad, err)
		}
	}
	if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "x", StartDate: "2026-12-02", DueDate: "2026-12-01"}); !errors.Is(err, ErrValidation) {
		t.Errorf("create with start after due: err = %v, want ErrValidation", err)
	}
	iss, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "y", StartDate: "2026-12-05", DueDate: "2026-12-10"})
	if err != nil {
		t.Fatal(err)
	}
	// Either field alone may not cross the other one.
	late, early := "2026-12-11", "2026-12-04"
	if _, err := st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{StartDate: &late}); !errors.Is(err, ErrValidation) {
		t.Errorf("start moved after due: err = %v, want ErrValidation", err)
	}
	if _, err := st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{DueDate: &early}); !errors.Is(err, ErrValidation) {
		t.Errorf("due moved before start: err = %v, want ErrValidation", err)
	}
	// Both at once, past each other, is fine, and so is a single day.
	if up, err := st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{StartDate: &late, DueDate: &late}); err != nil || up.StartDate != late || up.DueDate != late {
		t.Errorf("move both: %+v %v", up, err)
	}
}

func TestStartDateExportImport(t *testing.T) {
	st, admin := dueStore(t)
	if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "a", StartDate: "2026-12-01", DueDate: "2026-12-31"}); err != nil {
		t.Fatal(err)
	}
	b, err := st.ExportProjectJSON("DEV")
	if err != nil {
		t.Fatal(err)
	}
	if b.Issues[0].StartDate != "2026-12-01" {
		t.Fatalf("exported start_date = %q", b.Issues[0].StartDate)
	}
	b.Project.Key, b.Project.Name = "CPY", "Copy"
	if _, err := st.ImportProjectBundle(admin, b); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetIssue("CPY-1"); err != nil || got.StartDate != "2026-12-01" {
		t.Fatalf("imported: %+v %v", got, err)
	}
	b.Project.Key = "BAD"
	b.Issues[0].StartDate = "2027-01-01" // after its due date
	if _, err := st.ImportProjectBundle(admin, b); !errors.Is(err, ErrValidation) {
		t.Fatalf("bundle with start after due: err = %v, want ErrValidation", err)
	}

	batch := &ImportBatch{Source: "s", Issues: []ImportIssue{{ExternalID: "1", Title: "t", StartDate: "2026-05-01", DueDate: "2026-05-03"}}}
	if _, err := st.ImportIssues(admin, "DEV", batch, false); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetIssue("DEV-2"); err != nil || got.StartDate != "2026-05-01" {
		t.Fatalf("batch import: %+v %v", got, err)
	}
	batch.Issues[0] = ImportIssue{ExternalID: "2", Title: "t", StartDate: "2026-05-04", DueDate: "2026-05-03"}
	if _, err := st.ImportIssues(admin, "DEV", batch, true); !errors.Is(err, ErrValidation) {
		t.Fatalf("batch with start after due: err = %v, want ErrValidation", err)
	}
}

// A database from before start_date gets the column when opened, twice
// without harm, and its issues read, update and export.
func TestStartDateMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "velo.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "old", DueDate: "2026-05-02"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`ALTER TABLE issues DROP COLUMN start_date`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if st, err = Open(path); err != nil {
			t.Fatalf("open previous-schema db: %v", err)
		}
		if err := st.Close(); err != nil {
			t.Fatal(err)
		}
	}
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if got, err := st.GetIssue("DEV-1"); err != nil || got.StartDate != "" || got.DueDate != "2026-05-02" {
		t.Fatalf("read after migrate: %+v %v", got, err)
	}
	d := "2026-05-01"
	if up, err := st.UpdateIssue(admin.ID, "DEV-1", UpdateIssueInput{StartDate: &d}); err != nil || up.StartDate != d {
		t.Fatalf("update after migrate: %+v %v", up, err)
	}
	if b, err := st.ExportProjectJSON("DEV"); err != nil || b.Issues[0].StartDate != d {
		t.Fatalf("export after migrate: %v", err)
	}
}
