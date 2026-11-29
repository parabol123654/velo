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
