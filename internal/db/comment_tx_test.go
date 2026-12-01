package db

import (
	"errors"
	"fmt"
	"sync"
	"testing"
)

// A comment is all or nothing: if linking its uploads fails, the comment is
// not saved either, so a retry does not leave a duplicate.
func TestAddCommentIsAtomic(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	att, err := st.CreateAttachment(admin.ID, "", "a.png", "image/png", "a.png", 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`CREATE TRIGGER fail_link BEFORE UPDATE ON attachments BEGIN SELECT RAISE(ABORT, 'link failed'); END`); err != nil {
		t.Fatal(err)
	}
	before := iss.UpdatedAt
	if _, err := st.AddComment(admin.ID, "DEV-1", "see ![a](/api/attachments/"+att.ID+"/a.png)"); err == nil {
		t.Fatal("AddComment succeeded although linking the upload failed")
	}
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM comments`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d comment(s) saved by a failed AddComment", n)
	}
	if got, _ := st.GetIssue("DEV-1"); !got.UpdatedAt.Equal(before) {
		t.Fatalf("updated_at moved by a failed comment: %v -> %v", before, got.UpdatedAt)
	}
}

// An edit is all or nothing too: if linking its uploads fails, the old body stays.
func TestUpdateCommentIsAtomic(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "x"}); err != nil {
		t.Fatal(err)
	}
	cm, err := st.AddComment(admin.ID, "DEV-1", "first")
	if err != nil {
		t.Fatal(err)
	}
	att, err := st.CreateAttachment(admin.ID, "", "a.png", "image/png", "a.png", 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`CREATE TRIGGER fail_link BEFORE UPDATE ON attachments BEGIN SELECT RAISE(ABORT, 'link failed'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateComment(admin, cm.ID, "see /api/attachments/"+att.ID+"/a.png"); err == nil {
		t.Fatal("UpdateComment succeeded although linking the upload failed")
	}
	if got, _ := st.getComment(cm.ID); got.Body != "first" {
		t.Fatalf("a failed edit changed the body to %q", got.Body)
	}
}

// An edit racing its issue's delete is saved or a 404, never a foreign-key
// error (the edit links an upload to the issue being deleted).
func TestUpdateCommentRacingIssueDelete(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 200; round++ {
		iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "y"})
		if err != nil {
			t.Fatal(err)
		}
		cm, err := st.AddComment(admin.ID, iss.Identifier, "first")
		if err != nil {
			t.Fatal(err)
		}
		att, err := st.CreateAttachment(admin.ID, "", "a.png", "image/png", fmt.Sprintf("race%d.png", round), 5)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var uerr, derr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, uerr = st.UpdateComment(admin, cm.ID, "see /api/attachments/"+att.ID+"/a.png")
		}()
		go func() { defer wg.Done(); _, derr = st.DeleteIssue(iss.Identifier) }()
		wg.Wait()
		if derr != nil {
			t.Fatalf("delete: %v", derr)
		}
		if uerr != nil && !errors.Is(uerr, ErrNotFound) {
			t.Fatalf("round %d: edit racing a delete gave %v, want nil or ErrNotFound", round, uerr)
		}
	}
}
