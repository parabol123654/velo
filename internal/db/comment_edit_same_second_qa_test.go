package db

import (
	"encoding/json"
	"testing"
	"time"
)

// QA, found while testing imported comments; older than that change (the
// same happens on origin/main and for any comment). Times are stored to the
// second (nowUTC), so a comment edited in the second it was written keeps
// updated_at == created_at and the web UI does not show "(edited)". An
// undated imported comment gets the import time, so an agent that imports
// and then fixes a comment at once hits this.

// qaStartOfSecond waits until just after a second begins, so the next steps
// run within one second.
func qaStartOfSecond() {
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second + 5*time.Millisecond)))
}

func qaShowsEdited(t *testing.T, c *Comment) bool {
	t.Helper()
	a, _ := json.Marshal(c.CreatedAt)
	b, _ := json.Marshal(c.UpdatedAt)
	return string(a) != string(b)
}

func TestQAUndatedImportedCommentEditedAtOnce(t *testing.T) {
	st, admin, _ := importFixture(t)
	qaStartOfSecond()
	b := &ImportBatch{Source: "qa", Issues: []ImportIssue{{ExternalID: "1", Title: "t", Comments: []ImportComment{{ExternalID: "c", Body: "undated"}}}}}
	if _, err := st.ImportIssues(admin.ID, "DEV", b, false); err != nil {
		t.Fatal(err)
	}
	iss, _ := st.GetIssue("DEV-1")
	cs, _ := st.ListComments(iss.ID)
	ed, err := st.UpdateComment(admin, cs[0].ID, "fixed")
	if err != nil {
		t.Fatal(err)
	}
	if !qaShowsEdited(t, ed) {
		t.Fatalf("an edit made in the import's second does not show: created %v, updated %v", ed.CreatedAt, ed.UpdatedAt)
	}
}

func TestQACommentEditedAtOnce(t *testing.T) {
	st, admin, _ := importFixture(t)
	iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	qaStartOfSecond()
	cm, err := st.AddComment(admin.ID, iss.Identifier, "first")
	if err != nil {
		t.Fatal(err)
	}
	ed, err := st.UpdateComment(admin, cm.ID, "fixed")
	if err != nil {
		t.Fatal(err)
	}
	if !qaShowsEdited(t, ed) {
		t.Fatalf("an edit made in the comment's second does not show: created %v, updated %v", ed.CreatedAt, ed.UpdatedAt)
	}
}
