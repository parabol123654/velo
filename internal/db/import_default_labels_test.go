package db

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func labelSummary(t *testing.T, st *Store, projectID string) string {
	t.Helper()
	labels, err := st.ListLabels(projectID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range labels {
		out = append(out, l.Name+"/"+l.Color)
	}
	return strings.Join(out, ",")
}

// Known gap: a bundle that lists its labels gives the new project exactly
// those labels; defaults the bundle omits are not added back.
func TestImportKeepsOnlyBundleLabels(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	b := &ExportBundle{
		Project: Project{Key: "IMP", Name: "Imported"},
		Labels:  []Label{{Name: " infra ", Color: "#111111"}, {Name: "Feature", Color: "#222222"}, {Name: "FEATURE", Color: "#333333"}, {Name: "docs"}},
		Issues:  []ExportIssue{{Identifier: "OLD-1", Title: "a", Labels: []string{"INFRA", "feature"}}},
	}
	proj, err := st.ImportProjectJSON(admin.ID, b)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if got := labelSummary(t, st, proj.ID); got != "Feature/#222222,docs/#6366f1,infra/#111111" {
		t.Fatalf("labels: %s", got)
	}
	iss, err := st.GetIssue("IMP-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(iss.Labels) != 2 {
		t.Fatalf("issue labels: %+v", iss.Labels)
	}
}

// An issue naming a default label the bundle omits is refused before
// anything is created.
func TestImportRejectsIssueWithOmittedDefaultLabel(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	b := &ExportBundle{
		Project: Project{Key: "IMP", Name: "Imported"},
		Labels:  []Label{{Name: "infra"}},
		Issues:  []ExportIssue{{Identifier: "OLD-1", Title: "ok", Labels: []string{"infra"}}, {Identifier: "OLD-2", Title: "gone", Labels: []string{"bug"}}},
	}
	_, err := st.ImportProjectJSON(admin.ID, b)
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), `OLD-2: "bug"`) || strings.Contains(err.Error(), "OLD-1") {
		t.Fatalf("want validation error naming OLD-2 only, got %v", err)
	}
	if _, err := st.GetProject("IMP"); err == nil {
		t.Fatal("refused import created the project")
	}
}

// Export then import (through JSON, as the API does) of a project that
// deleted a default label keeps its labels as they were; a project with no
// labels stays without. A bundle with no labels key (hand-written, or from
// before labels were exported) still gets the defaults.
func TestImportRoundTripOfChangedLabels(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	roundTrip := func(src, dst string) *Project {
		t.Helper()
		b, err := st.ExportProjectJSON(src)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(b)
		var back ExportBundle
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatal(err)
		}
		back.Project.Key, back.Project.Name = dst, dst
		p, err := st.ImportProjectJSON(admin.ID, &back)
		if err != nil {
			t.Fatalf("import %s: %v", dst, err)
		}
		return p
	}
	deleteAll := func(projectID string, keep func(string) bool) {
		labels, _ := st.ListLabels(projectID)
		for _, l := range labels {
			if !keep(l.Name) {
				if err := st.DeleteLabel(l.ID); err != nil {
					t.Fatal(err)
				}
			}
		}
	}

	src, _ := st.CreateProject("SRC", "Source", "")
	deleteAll(src.ID, func(n string) bool { return n != "bug" })
	if got := labelSummary(t, st, roundTrip("SRC", "DST").ID); got != "chore/#64748b,feature/#6366f1,improvement/#0ea5e9" {
		t.Fatalf("after deleting bug: %s", got)
	}

	none, _ := st.CreateProject("NONE", "None", "")
	deleteAll(none.ID, func(string) bool { return false })
	if got := labelSummary(t, st, roundTrip("NONE", "NONE2").ID); got != "" {
		t.Fatalf("project without labels: %s", got)
	}

	// An empty list is a project without labels, so even a default one is
	// refused.
	var empty ExportBundle
	if err := json.Unmarshal([]byte(`{"project":{"key":"EMPTY","name":"Empty"},"labels":[],"issues":[{"identifier":"X-1","title":"t","labels":["bug"]}]}`), &empty); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportProjectJSON(admin.ID, &empty); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), `X-1: "bug"`) {
		t.Fatalf("empty labels list with an issue labeled bug: %v", err)
	}

	var bare ExportBundle
	if err := json.Unmarshal([]byte(`{"project":{"key":"BARE","name":"Bare"},"issues":[{"identifier":"X-1","title":"t","labels":["bug"]}]}`), &bare); err != nil {
		t.Fatal(err)
	}
	p, err := st.ImportProjectJSON(admin.ID, &bare)
	if err != nil {
		t.Fatalf("bundle without labels: %v", err)
	}
	if got := labelSummary(t, st, p.ID); got != "bug/#ef4444,chore/#64748b,feature/#6366f1,improvement/#0ea5e9" {
		t.Fatalf("bundle without labels: %s", got)
	}
}
