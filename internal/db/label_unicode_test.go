package db

import (
	"errors"
	"testing"
)

// Known gap: SQLite's NOCASE folds ASCII only, so CreateLabel let "lỗi" and
// "LỖI" both into one project. A name equal to another label's ignoring
// case, Unicode included, is now a conflict.
func TestCreateLabelRefusesUnicodeCaseDuplicates(t *testing.T) {
	st := newTestStore(t)
	p, err := st.CreateProject("DEV", "Dev", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"lỗi", "Τέλος"} {
		if _, err := st.CreateLabel(p.ID, name, ""); err != nil {
			t.Fatalf("create %q: %v", name, err)
		}
	}
	for _, name := range []string{"LỖI", " Lỗi ", "ΤΈΛΟΣ", "τέλοσ", "BUG"} {
		if _, err := st.CreateLabel(p.ID, name, ""); !errors.Is(err, ErrConflict) {
			t.Fatalf("create %q next to its other case: want ErrConflict, got %v", name, err)
		}
	}
	if _, err := st.CreateLabel(p.ID, "lôi", ""); err != nil { // another word, not another case
		t.Fatalf("create lôi: %v", err)
	}
	other, _ := st.CreateProject("OPS", "Ops", "")
	if _, err := st.CreateLabel(other.ID, "LỖI", ""); err != nil { // other project
		t.Fatalf("create LỖI in another project: %v", err)
	}
}

// Label filters without a project: an exact name in one project does not
// hide another case of it in another project; a reference with spaces
// around it still prefers the exact name.
func TestLabelFilterAcrossProjects(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("a@velo.dev", "A", "secret123")
	dev, _ := st.CreateProject("DEV", "Dev", "")
	ops, _ := st.CreateProject("OPS", "Ops", "")
	if _, err := st.CreateLabel(dev.ID, "lỗi", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateLabel(ops.ID, "LỖI", ""); err != nil {
		t.Fatal(err)
	}
	// An older version could leave OPS with both spellings.
	if _, err := st.db.Exec(`INSERT INTO labels (id, project_id, name, color) VALUES (?, ?, ?, ?)`, newID(), ops.ID, "lỗi", "#000000"); err != nil {
		t.Fatal(err)
	}
	for _, in := range []CreateIssueInput{
		{ProjectRef: "DEV", Title: "dev lower", LabelIDs: []string{"lỗi"}},
		{ProjectRef: "OPS", Title: "ops upper", LabelIDs: []string{" LỖI "}},
		{ProjectRef: "OPS", Title: "ops lower", LabelIDs: []string{"lỗi"}},
	} {
		if _, err := st.CreateIssue(admin.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	titles := func(ref string) map[string]bool {
		got, err := st.ListIssues(IssueFilter{Labels: []string{ref}})
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]bool{}
		for _, i := range got {
			m[i.Title] = true
		}
		return m
	}
	if got := titles(" LỖI "); len(got) != 2 || !got["dev lower"] || !got["ops upper"] {
		t.Fatalf("label LỖI across projects: %v", got)
	}
	if got := titles("lỗi"); len(got) != 2 || !got["dev lower"] || !got["ops lower"] {
		t.Fatalf("label lỗi across projects: %v", got)
	}
}
