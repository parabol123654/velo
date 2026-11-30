package db

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// A project import that fails part way must leave no project behind, so a
// fixed bundle can be imported again under the same key. Bad titles and
// priorities are refused before anything is created, naming the issue.
func TestFailedImportLeavesNoProject(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	for _, tc := range []struct {
		name   string
		issues []ExportIssue
		want   string
	}{
		{"priority", []ExportIssue{{Identifier: "OLD-1", Title: "ok"}, {Identifier: "OLD-2", Title: "bad", Priority: 5}}, "OLD-2"},
		{"title", []ExportIssue{{Identifier: "OLD-1", Title: "ok"}, {Identifier: "OLD-2", Title: "  "}}, "OLD-2"},
		{"parent loop", []ExportIssue{
			{Identifier: "OLD-1", Title: "a", ParentIdent: "OLD-2"},
			{Identifier: "OLD-2", Title: "b", ParentIdent: "OLD-1"},
		}, "parent of OLD-"},
		{"unknown parent", []ExportIssue{{Identifier: "OLD-1", Title: "a", ParentIdent: "OLD-9"}}, `OLD-1 has parent "OLD-9"`},
		{"own parent", []ExportIssue{{Identifier: "OLD-1", Title: "a", ParentIdent: "OLD-1"}}, `OLD-1 has parent "OLD-1"`},
		{"blank comment", []ExportIssue{{Identifier: "OLD-1", Title: "a", Comments: []struct {
			Author    string    `json:"author"`
			Body      string    `json:"body"`
			CreatedAt time.Time `json:"created_at"`
		}{{Body: " "}}}}, "a comment on OLD-1 has no text"},
	} {
		b := &ExportBundle{Project: Project{Key: "IMP", Name: "Imported"}, Issues: tc.issues}
		_, err := st.ImportProjectJSON(admin.ID, b)
		if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: want a validation error naming %q, got %v", tc.name, tc.want, err)
		}
		if _, err := st.GetProject("IMP"); err == nil {
			t.Fatalf("%s: the failed import left project IMP behind", tc.name)
		}
	}
	ok := &ExportBundle{Project: Project{Key: "IMP", Name: "Imported"}, Issues: []ExportIssue{{Identifier: "OLD-1", Title: "ok"}}}
	if _, err := st.ImportProjectJSON(admin.ID, ok); err != nil {
		t.Fatalf("import after failed attempts: %v", err)
	}
}
