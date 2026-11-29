package db

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Timestamps come from the wall clock, which can step back (NTP, a VM or
// WSL under load): a later activity or comment can then carry an earlier
// created_at than the one before it. Activities and comments are listed in
// the order they were written, not by that timestamp. This was the cause
// of the flaky TestTokenScopedSSEAndAttribution.
func TestTimelineKeepsWriteOrderWhenTheClockStepsBack(t *testing.T) {
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "b"})
	c, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "c"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(admin.ID, iss.ID, "first"); err != nil {
		t.Fatal(err)
	}
	prio := 3
	if _, err := st.UpdateIssue(admin.ID, iss.Identifier, UpdateIssueInput{Priority: &prio}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(admin.ID, iss.ID, "second"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.LinkIssues(admin.ID, iss.Identifier, "relates", b.Identifier); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.LinkIssues(admin.ID, iss.Identifier, "relates", c.Identifier); err != nil {
		t.Fatal(err)
	}
	// The clock stepped back 10 s before the priority change and the second
	// comment were written.
	earlier := nowUTC().Add(-10 * time.Second)
	for _, q := range []string{
		`UPDATE activities SET created_at = ? WHERE issue_id = ? AND action != 'created'`,
		`UPDATE comments SET created_at = ? WHERE issue_id = ? AND body = 'second'`,
		`UPDATE issue_links SET created_at = ? WHERE target_id = ?`,
	} {
		id := iss.ID
		if strings.Contains(q, "issue_links") {
			id = c.ID
		}
		if _, err := st.db.Exec(q, earlier, id); err != nil {
			t.Fatal(err)
		}
	}
	checkOrder(t, st, iss.ID)

	// velo backup (VACUUM INTO) keeps the order: SQLite does not promise to
	// keep rowids of tables without an INTEGER PRIMARY KEY through VACUUM.
	path := filepath.Join(t.TempDir(), "backup.db")
	if err := st.BackupTo(path); err != nil {
		t.Fatal(err)
	}
	copied, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer copied.Close()
	checkOrder(t, copied, iss.ID)
}

func checkOrder(t *testing.T, st *Store, issueID string) {
	t.Helper()

	acts, err := st.ListActivities(issueID)
	if err != nil {
		t.Fatal(err)
	}
	if len(acts) < 2 || acts[0].Action != "created" || acts[1].Field != "priority" {
		t.Fatalf("activities out of write order: %+v", acts)
	}
	comments, err := st.ListComments(issueID)
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 2 || comments[0].Body != "first" || comments[1].Body != "second" {
		t.Fatalf("comments out of write order: %+v", comments)
	}
	links, err := st.issueLinks(issueID)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 2 || links[0].Issue.Title != "b" || links[1].Issue.Title != "c" {
		t.Fatalf("links out of write order: %+v", links)
	}
}
