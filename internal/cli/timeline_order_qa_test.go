package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA for fix/timeline-order: `velo backup` copies a database whose
// timestamps run backwards and has rowid gaps; the copy lists comments,
// activities and links in the same write order.
func TestQATimelineBackupCommandKeepsWriteOrder(t *testing.T) {
	data := t.TempDir()
	st, err := db.Open(filepath.Join(data, "velo.db"))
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
	for _, title := range []string{"A", "B", "C", "D"} {
		if _, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "DEV", Title: title}); err != nil {
			t.Fatal(err)
		}
	}
	var ids []string
	for i := range 15 {
		cm, err := st.AddComment(admin.ID, "DEV-1", fmt.Sprintf("c%02d", i))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, cm.ID)
	}
	for _, i := range []int{0, 7, 14} {
		if _, err := st.DeleteComment(admin, ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	for _, l := range [][3]string{{"DEV-4", "relates", "DEV-1"}, {"DEV-1", "blocks", "DEV-2"}, {"DEV-3", "duplicates", "DEV-1"}} {
		if _, _, err := st.LinkIssues(admin.ID, l[0], l[1], l[2]); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC).Format("2006-01-02 15:04:05")
	for _, table := range []string{"comments", "activities", "issue_links"} {
		if _, err := st.DB().Exec(`UPDATE `+table+` SET created_at = datetime(?, '-' || rowid || ' seconds')`, base); err != nil {
			t.Fatal(err)
		}
	}
	iss, _ := st.GetIssue("DEV-1")
	snapshot := func(s *db.Store) string {
		t.Helper()
		cs, err := s.ListComments(iss.ID)
		if err != nil {
			t.Fatal(err)
		}
		as, err := s.ListActivities(iss.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.GetIssue("DEV-1")
		if err != nil {
			t.Fatal(err)
		}
		var parts []string
		for _, c := range cs {
			parts = append(parts, c.ID+":"+c.Body)
		}
		for _, a := range as {
			parts = append(parts, a.ID+":"+a.Field+":"+a.NewValue)
		}
		for _, l := range got.Links {
			parts = append(parts, l.Kind+" "+l.Issue.Identifier)
		}
		return strings.Join(parts, "\n")
	}
	want := snapshot(st)
	cs, _ := st.ListComments(iss.ID)
	var bodies []string
	for _, c := range cs {
		bodies = append(bodies, c.Body)
	}
	wantBodies := []string{"c01", "c02", "c03", "c04", "c05", "c06", "c08", "c09", "c10", "c11", "c12", "c13"}
	if !slices.Equal(bodies, wantBodies) {
		t.Fatalf("source comments: %v", bodies)
	}
	_ = st.Close()

	out := filepath.Join(t.TempDir(), "copy.db")
	text, err := captureStdout(t, func() error { return Run([]string{"backup", "--data", data, out}) })
	if err != nil || !strings.Contains(text, "Backed up") {
		t.Fatalf("velo backup: %v %q", err, text)
	}
	cp, err := db.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer cp.Close()
	if got := snapshot(cp); got != want {
		t.Fatalf("backup changed the order:\nwant\n%s\ngot\n%s", want, got)
	}
	// A second backup to the same file fails rather than overwriting.
	if _, err := captureStdout(t, func() error { return Run([]string{"backup", "--data", data, out}) }); err == nil {
		t.Fatal("backup over an existing file should fail")
	}
}
