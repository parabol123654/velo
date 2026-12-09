package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// qaAtomicBundle is a bundle that exercises every import stage: custom
// states, labels, two cycles, three issues (a grandchild listed before its
// parents), comments on two issues, and two links. Titles carry a word that
// appears nowhere else, so a leftover search row can be found.
func qaAtomicBundle(t *testing.T, key string) *ExportBundle {
	t.Helper()
	raw := `{
	"project": {"key": "` + key + `", "name": "Atomic"},
	"states": [
		{"name": "Open", "category": "unstarted"},
		{"name": "Review", "category": "started"},
		{"name": "Closed", "category": "completed"}
	],
	"labels": [{"name": "first label"}, {"name": "second label"}],
	"cycles": [{"name": "Sprint 1"}, {"name": "Sprint 2", "status": "upcoming"}],
	"issues": [
		{"identifier": "OLD-3", "title": "grandchild qaatomicword", "state_name": "Open", "parent_identifier": "OLD-2", "priority": 4,
		 "comments": [{"body": "first comment"}, {"body": "second comment"}]},
		{"identifier": "OLD-2", "title": "second qaatomicword", "state_name": "Review", "parent_identifier": "OLD-1", "labels": ["second label"], "cycle_name": "Sprint 2"},
		{"identifier": "OLD-1", "title": "root qaatomicword", "state_name": "Closed", "labels": ["first label"], "cycle_name": "Sprint 1",
		 "comments": [{"body": "third comment"}]}
	],
	"links": [
		{"source": "OLD-1", "kind": "blocks", "target": "OLD-3"},
		{"source": "OLD-2", "kind": "relates", "target": "OLD-3"}
	]
}`
	var b ExportBundle
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatal(err)
	}
	return &b
}

var qaAtomicTables = []string{"projects", "workflow_states", "labels", "cycles", "issues", "issue_labels",
	"issue_links", "comments", "activities", "attachments", "import_refs"}

func qaAtomicCounts(t *testing.T, st *Store) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, table := range qaAtomicTables {
		var n int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		out[table] = n
	}
	return out
}

func qaAtomicFTS(t *testing.T, st *Store) int {
	t.Helper()
	if _, err := st.db.Exec(`INSERT INTO issues_fts(issues_fts) VALUES ('integrity-check')`); err != nil {
		t.Fatalf("FTS integrity check: %v", err)
	}
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM issues_fts WHERE issues_fts MATCH 'qaatomicword'`).Scan(&n); err != nil {
		t.Fatalf("FTS search: %v", err)
	}
	return n
}

// qaAtomicKeep makes an unrelated project with issues, a comment, a parent,
// a link and a cycle, so the cleanup can be shown to leave it alone.
func qaAtomicKeep(t *testing.T, st *Store, actor string) {
	t.Helper()
	keep, err := st.CreateProject("KEEP", "Keep", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateCycle(keep.ID, "Keep sprint", "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	a, err := st.CreateIssue(actor, CreateIssueInput{ProjectRef: "KEEP", Title: "keep a"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateIssue(actor, CreateIssueInput{ProjectRef: "KEEP", Title: "keep b", ParentRef: a.Identifier})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(actor, a.ID, "keep comment"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.LinkIssues(actor, a.Identifier, "blocks", b.Identifier); err != nil {
		t.Fatal(err)
	}
}

// A failure at every stage after the project is created (states, labels,
// cycles, issues, comments, parents, links) leaves nothing behind: no
// project, state, label, cycle, issue, label link, issue link, comment,
// activity or search row, and an unrelated project is untouched. The same
// key then imports cleanly.
func TestQAImportFailureAtEveryStageLeavesNothing(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	qaAtomicKeep(t, st, admin.ID)
	before := qaAtomicCounts(t, st)

	for _, tc := range []struct{ stage, trigger string }{
		{"states", `BEFORE INSERT ON workflow_states WHEN NEW.name = 'Review'`},
		{"labels", `BEFORE INSERT ON labels WHEN NEW.name = 'second label'`},
		{"cycles", `BEFORE INSERT ON cycles WHEN NEW.name = 'Sprint 2'`},
		{"issues", `BEFORE INSERT ON issues WHEN NEW.title = 'second qaatomicword'`},
		{"issue labels", `BEFORE INSERT ON issue_labels WHEN (SELECT title FROM issues WHERE id = NEW.issue_id) = 'root qaatomicword'`},
		{"comments", `BEFORE INSERT ON comments WHEN NEW.body = 'third comment'`},
		{"parents", `BEFORE UPDATE OF parent_id ON issues WHEN NEW.title = 'second qaatomicword'`},
		{"links", `BEFORE INSERT ON issue_links WHEN NEW.kind = 'relates'`},
		{"activities", `BEFORE INSERT ON activities WHEN NEW.field = 'parent' AND NEW.new_value LIKE 'IMP-%' AND (SELECT COUNT(*) FROM activities WHERE field = 'parent' AND new_value LIKE 'IMP-%') >= 1`},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			if _, err := st.db.Exec(`CREATE TRIGGER qa_fail ` + tc.trigger + ` BEGIN SELECT RAISE(ABORT, 'qa injected failure'); END`); err != nil {
				t.Fatal(err)
			}
			_, err := st.ImportProjectJSON(admin.ID, qaAtomicBundle(t, "IMP"))
			if _, derr := st.db.Exec(`DROP TRIGGER qa_fail`); derr != nil {
				t.Fatal(derr)
			}
			if err == nil || !strings.Contains(err.Error(), "qa injected failure") {
				t.Fatalf("want the injected failure, got %v", err)
			}
			if strings.Contains(err.Error(), "removing the half-imported") {
				t.Fatalf("cleanup failed: %v", err)
			}
			if _, gerr := st.GetProject("IMP"); !errors.Is(gerr, ErrNotFound) {
				t.Fatalf("project IMP left behind: %v", gerr)
			}
			after := qaAtomicCounts(t, st)
			for _, table := range qaAtomicTables {
				if after[table] != before[table] {
					t.Errorf("%s: %d rows before, %d after the failed import", table, before[table], after[table])
				}
			}
			if n := qaAtomicFTS(t, st); n != 0 {
				t.Errorf("%d search rows left for the failed import's issues", n)
			}
		})
	}

	proj, err := st.ImportProjectJSON(admin.ID, qaAtomicBundle(t, "IMP"))
	if err != nil {
		t.Fatalf("import after the failures: %v", err)
	}
	if proj.Key != "IMP" || proj.IssueCount != 3 {
		t.Fatalf("imported project: %+v", proj)
	}
	if n := qaAtomicFTS(t, st); n != 3 {
		t.Fatalf("search rows after a good import: %d, want 3", n)
	}
	issues, _ := st.ListIssues(IssueFilter{ProjectRef: "IMP"})
	parents := map[string]string{}
	for _, iss := range issues {
		parents[iss.Title] = iss.ParentIdentifier
	}
	// Issue numbers follow bundle order: OLD-3 -> IMP-1, OLD-2 -> IMP-2, OLD-1 -> IMP-3.
	if parents["grandchild qaatomicword"] != "IMP-2" || parents["second qaatomicword"] != "IMP-3" || parents["root qaatomicword"] != "" {
		t.Fatalf("parents after import: %v", parents)
	}
	links, err := st.projectLinks(proj.ID)
	if err != nil || len(links) != 2 {
		t.Fatalf("links after import: %v %v", links, err)
	}
	keep, _ := st.GetProject("KEEP")
	if keep.IssueCount != 2 {
		t.Fatalf("KEEP issues: %d", keep.IssueCount)
	}
}

// A failed import is rolled back, not cleaned up with a DELETE (gap 32): even
// where projects cannot be deleted, the caller gets only the first error, a
// 400 here, and no project is left.
func TestQAImportFailureNeedsNoCleanup(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if _, err := st.db.Exec(`CREATE TRIGGER qa_nodelete BEFORE DELETE ON projects BEGIN SELECT RAISE(ABORT, 'qa cannot delete'); END`); err != nil {
		t.Fatal(err)
	}
	b := qaAtomicBundle(t, "IMP")
	// A parent loop: OLD-1 under OLD-3 while OLD-3 is under OLD-2 under OLD-1.
	b.Issues[2].ParentIdent = "OLD-3"
	_, err := st.ImportProjectJSON(admin.ID, b)
	if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "would make a loop") {
		t.Fatalf("want the loop's validation error, got %v", err)
	}
	if strings.Contains(err.Error(), "could not be removed") || strings.Contains(err.Error(), "qa cannot delete") {
		t.Fatalf("error %q talks about a cleanup", err)
	}
	if _, err := st.GetProject("IMP"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the failed import left project IMP: %v", err)
	}
}

// A bundle that passes the checks but fails later, under a key that already
// exists, is a conflict and must never delete the existing project.
func TestQAImportFailingBundleNeverDeletesExistingProject(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	qaAtomicKeep(t, st, admin.ID)
	before := qaAtomicCounts(t, st)
	for _, key := range []string{"KEEP", "keep"} {
		b := qaAtomicBundle(t, key)
		b.Issues[2].ParentIdent = "OLD-3" // would fail late, after CreateProject
		_, err := st.ImportProjectJSON(admin.ID, b)
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("key %s: want a conflict, got %v", key, err)
		}
	}
	after := qaAtomicCounts(t, st)
	for _, table := range qaAtomicTables {
		if after[table] != before[table] {
			t.Errorf("%s: %d rows before, %d after", table, before[table], after[table])
		}
	}
}

// The new checks: each a validation error naming the issue, made before
// anything is created; the edges of what is allowed still import.
func TestQAImportPrechecks(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	before := qaAtomicCounts(t, st)
	for _, tc := range []struct{ name, issues, want string }{
		{"priority -1", `[{"identifier":"A-1","title":"t","priority":-1}]`, "issue A-1 has priority -1"},
		{"priority 5", `[{"identifier":"A-1","title":"t"},{"identifier":"A-2","title":"t","priority":5}]`, "issue A-2 has priority 5"},
		{"huge priority", `[{"identifier":"A-1","title":"t","priority":9007199254740993}]`, "issue A-1 has priority"},
		{"empty title", `[{"identifier":"A-1","title":""}]`, "issue A-1 has no title"},
		{"blank title", `[{"identifier":"A-1","title":" \t\n "}]`, "issue A-1 has no title"},
		{"missing title", `[{"identifier":"A-1"}]`, "issue A-1 has no title"},
		{"own parent", `[{"identifier":"A-1","title":"t","parent_identifier":"A-1"}]`, `issue A-1 has parent "A-1"`},
		{"unknown parent", `[{"identifier":"A-1","title":"t","parent_identifier":"B-7"}]`, `issue A-1 has parent "B-7"`},
		{"parent in other case", `[{"identifier":"A-1","title":"t"},{"identifier":"A-2","title":"t","parent_identifier":"a-1"}]`, `issue A-2 has parent "a-1"`},
		{"blank comment", `[{"identifier":"A-1","title":"t","comments":[{"body":"ok"},{"body":"\n\t "}]}]`, "a comment on A-1 has no text"},
		{"empty comment", `[{"identifier":"A-1","title":"t","comments":[{}]}]`, "a comment on A-1 has no text"},
	} {
		var b ExportBundle
		if err := json.Unmarshal([]byte(`{"project":{"key":"PRE","name":"Pre"},"issues":`+tc.issues+`}`), &b); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		_, err := st.ImportProjectJSON(admin.ID, &b)
		if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want a validation error containing %q, got %v", tc.name, tc.want, err)
		}
	}
	after := qaAtomicCounts(t, st)
	for _, table := range qaAtomicTables {
		if after[table] != before[table] {
			t.Errorf("%s: %d rows before, %d after the refused imports", table, before[table], after[table])
		}
	}

	var ok ExportBundle
	_ = json.Unmarshal([]byte(`{"project":{"key":"PRE","name":"Pre"},"issues":[
		{"identifier":"A-1","title":"  padded  ","priority":0,"comments":[{"body":" x "}]},
		{"identifier":"A-2","title":"urgent","priority":4,"parent_identifier":"A-1"},
		{"identifier":"A-3","title":"no parent","parent_identifier":""}]}`), &ok)
	proj, err := st.ImportProjectJSON(admin.ID, &ok)
	if err != nil {
		t.Fatalf("edge-valid bundle: %v", err)
	}
	if proj.IssueCount != 3 {
		t.Fatalf("issues: %d", proj.IssueCount)
	}
	child, err := st.GetIssue("PRE-2")
	if err != nil || child.ParentIdentifier != "PRE-1" || child.Priority != 4 {
		t.Fatalf("PRE-2: %+v %v", child, err)
	}
}

// Many imports of one key at once, half of them failing late (a parent
// loop): every result is a success, a conflict or the loop error; at most
// one succeeds; whatever is left is whole; and nothing else remains. Then a
// good import of the key works if none did.
func TestQAImportConcurrentSameKeyWithFailures(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	qaAtomicKeep(t, st, admin.ID)
	keepCounts := qaAtomicCounts(t, st)

	for round := range 5 {
		const n = 8
		var wg sync.WaitGroup
		errs := make([]error, n)
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				b := qaAtomicBundle(t, fmt.Sprintf("R%d", round))
				if i%2 == 1 {
					b.Issues[2].ParentIdent = "OLD-3"
				}
				_, errs[i] = st.ImportProjectJSON(admin.ID, b)
			}()
		}
		wg.Wait()
		ok := 0
		for i, err := range errs {
			switch {
			case err == nil:
				if i%2 == 1 {
					t.Fatalf("round %d: the looping bundle %d imported", round, i)
				}
				ok++
			case errors.Is(err, ErrConflict):
			case i%2 == 1 && errors.Is(err, ErrValidation) && strings.Contains(err.Error(), "loop"):
				if strings.Contains(err.Error(), "removing") {
					t.Fatalf("round %d: cleanup failed: %v", round, err)
				}
			default:
				t.Fatalf("round %d, import %d: %v", round, i, err)
			}
		}
		if ok > 1 {
			t.Fatalf("round %d: %d imports of one key succeeded", round, ok)
		}
		key := fmt.Sprintf("R%d", round)
		proj, err := st.GetProject(key)
		if ok == 0 {
			if !errors.Is(err, ErrNotFound) {
				t.Fatalf("round %d: no import succeeded but %s exists: %v", round, key, err)
			}
			if proj, err = st.ImportProjectJSON(admin.ID, qaAtomicBundle(t, key)); err != nil {
				t.Fatalf("round %d: good import after the race: %v", round, err)
			}
		} else if err != nil {
			t.Fatalf("round %d: the successful import's project is gone: %v", round, err)
		}
		if proj.IssueCount != 3 {
			t.Fatalf("round %d: %s has %d issues", round, key, proj.IssueCount)
		}
	}
	// Five whole projects (3 states, 2 labels, 2 cycles, 3 issues, 3 comments, 2 links each) plus KEEP.
	after := qaAtomicCounts(t, st)
	if after["projects"] != keepCounts["projects"]+5 || after["issues"] != keepCounts["issues"]+15 ||
		after["comments"] != keepCounts["comments"]+15 || after["issue_links"] != keepCounts["issue_links"]+10 ||
		after["cycles"] != keepCounts["cycles"]+10 || after["labels"] != keepCounts["labels"]+10 ||
		after["workflow_states"] != keepCounts["workflow_states"]+15 {
		t.Fatalf("leftovers from failed imports: before %v, after %v", keepCounts, after)
	}
	if n := qaAtomicFTS(t, st); n != 15 {
		t.Fatalf("search rows: %d, want 15", n)
	}
}

// An exported real project (states, labels, cycles, nested parents,
// comments, links) still imports under another key, whole.
func TestQAImportAtomicRoundTrip(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if _, err := st.ImportProjectJSON(admin.ID, qaAtomicBundle(t, "SRC")); err != nil {
		t.Fatal(err)
	}
	b, err := st.ExportProjectJSON("SRC")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	var back ExportBundle
	_ = json.Unmarshal(raw, &back)
	back.Project.Key = "DST"
	dst, err := st.ImportProjectJSON(admin.ID, &back)
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	again, _ := st.ExportProjectJSON("DST")
	norm := func(b *ExportBundle) string {
		var sb strings.Builder
		for _, ei := range b.Issues {
			fmt.Fprintf(&sb, "%d|%s|%s|%s|%d|%s|%v|%d;", ei.Number, strings.TrimPrefix(ei.ParentIdent, b.Project.Key), ei.Title, ei.StateName, ei.Priority, ei.CycleName, ei.Labels, len(ei.Comments))
		}
		for _, l := range b.Links {
			fmt.Fprintf(&sb, "%s %s %s;", strings.TrimPrefix(l.Source, b.Project.Key), l.Kind, strings.TrimPrefix(l.Target, b.Project.Key))
		}
		return sb.String()
	}
	if norm(b) != norm(again) || dst.IssueCount != 3 {
		t.Fatalf("round trip differs:\n%s\n%s", norm(b), norm(again))
	}
}
