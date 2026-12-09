package db

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Gap 31: deleting a label or a user looks up these columns; without an index
// each lookup scans the whole table.
func TestLookupColumnsHaveIndexes(t *testing.T) {
	checkLookupIndexes(t, newTestStore(t))
}

// A database made before these indexes gets them when it is opened.
func TestMigrateAddsLookupIndexes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, idx := range []string{"idx_issue_labels_label", "idx_issues_creator", "idx_comments_author", "idx_activities_actor", "idx_notifications_actor"} {
		if _, err := st.DB().Exec("DROP INDEX " + idx); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	checkLookupIndexes(t, st)
}

func checkLookupIndexes(t *testing.T, st *Store) {
	t.Helper()
	for _, q := range []string{
		`SELECT 1 FROM issue_labels WHERE label_id = 'x'`,
		`SELECT 1 FROM issues WHERE creator_id = 'x'`,
		`SELECT 1 FROM issues WHERE assignee_id = 'x'`,
		`SELECT 1 FROM comments WHERE author_id = 'x'`,
		`SELECT 1 FROM activities WHERE actor_id = 'x'`,
		`SELECT 1 FROM notifications WHERE actor_id = 'x'`,
		`SELECT 1 FROM notifications WHERE user_id = 'x'`,
	} {
		rows, err := st.DB().Query("EXPLAIN QUERY PLAN " + q)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		if p := strings.Join(plan, "; "); !strings.Contains(p, "INDEX") {
			t.Errorf("%s scans the table: %s", q, p)
		}
	}
}

// seedOpen adds n open, unassigned issues to project key straight through SQL.
func seedOpen(t *testing.T, st *Store, key string, n int) {
	t.Helper()
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject(key, key, "")
	if err != nil {
		t.Fatal(err)
	}
	var todo string
	if err := st.DB().QueryRow(`SELECT id FROM workflow_states WHERE project_id = ? AND category = 'unstarted' ORDER BY position LIMIT 1`, p.ID).Scan(&todo); err != nil {
		t.Fatal(err)
	}
	tx, err := st.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	ins, err := tx.Prepare(`INSERT INTO issues (id, project_id, number, identifier, title, description, state_id, priority, position, creator_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, 't', '', ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i := 1; i <= n; i++ {
		if _, err := ins.Exec(fmt.Sprintf("%s-id-%d", key, i), p.ID, i, fmt.Sprintf("%s-%d", key, i), todo, i%5, float64(n-i), admin.ID, now, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(`UPDATE projects SET issue_seq = ? WHERE id = ?`, n, p.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// NextIssue orders and limits in SQL: its cost does not grow with the number
// of open issues it passes over.
func TestNextIssueDoesNotLoadEveryCandidate(t *testing.T) {
	st := newTestStore(t)
	seedOpen(t, st, "BIG", 3000)
	iss, err := st.NextIssue(IssueFilter{ProjectRef: "BIG"})
	if err != nil || iss == nil {
		t.Fatalf("next: %v %v", iss, err)
	}
	// Priority 4 (urgent) wins; among those, the lowest position: the highest
	// number with i%5 == 4 has the lowest position (n-i).
	if iss.Identifier != "BIG-2999" {
		t.Fatalf("next = %s, want BIG-2999", iss.Identifier)
	}
	allocs := testing.AllocsPerRun(3, func() {
		if _, err := st.NextIssue(IssueFilter{ProjectRef: "BIG"}); err != nil {
			t.Fatal(err)
		}
	})
	if allocs > 2000 {
		t.Fatalf("NextIssue made %.0f allocations over 3000 open issues: it loads every candidate", allocs)
	}
}

// Ties are broken as before: no priority last, then priority, position, number.
func TestNextIssueTies(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	st.CreateProject("DEV", "Dev", "")
	for _, prio := range []int{0, 1, 1} {
		if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "t", Priority: prio}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.DB().Exec(`UPDATE issues SET position = 5`); err != nil {
		t.Fatal(err)
	}
	iss, err := st.NextIssue(IssueFilter{ProjectRef: "DEV"})
	if err != nil || iss == nil || iss.Identifier != "DEV-2" {
		t.Fatalf("next = %v %v, want DEV-2 (low beats none; same position, lower number)", iss, err)
	}
}

// Resolving a project for a filter or a write does not count its issues.
func TestListIssuesByProjectDoesNotCountIssues(t *testing.T) {
	st := newTestStore(t)
	seedOpen(t, st, "BIG", 3000)
	p, err := st.ResolveProject(" big ")
	if err != nil || p.Key != "BIG" || p.IssueCount != 0 {
		t.Fatalf("ResolveProject = %+v %v, want BIG without counts", p, err)
	}
	if q, err := st.ResolveProject(p.ID); err != nil || q.Key != "BIG" {
		t.Fatalf("ResolveProject by id = %+v %v", q, err)
	}
	if _, err := st.ResolveProject("NOPE"); err != ErrNotFound {
		t.Fatalf("ResolveProject NOPE = %v, want ErrNotFound", err)
	}
	if _, err := st.ResolveProject(""); err != ErrNotFound {
		t.Fatalf("ResolveProject empty = %v, want ErrNotFound", err)
	}
	full, err := st.GetProject("BIG")
	if err != nil || full.IssueCount != 3000 || full.OpenIssueCount != 3000 {
		t.Fatalf("GetProject still counts: %+v %v", full, err)
	}
}
