package db

import (
	"errors"
	"fmt"
	"sync"
	"testing"
)

func qaCommentSetup(t *testing.T) (*Store, *User, *Issue) {
	t.Helper()
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	return st, admin, iss
}

func qaCount(t *testing.T, st *Store, q string, args ...any) int {
	t.Helper()
	var n int
	if err := st.db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func qaLinked(t *testing.T, st *Store, attID string) bool {
	t.Helper()
	var issueID *string
	if err := st.db.QueryRow(`SELECT issue_id FROM attachments WHERE id = ?`, attID).Scan(&issueID); err != nil {
		t.Fatal(err)
	}
	return issueID != nil
}

// A failure at each statement of AddComment leaves nothing behind: no comment,
// no linked upload, the issue's updated_at unchanged. A retry once the cause is
// gone saves exactly one comment.
func TestQAAddCommentFailureAtEachStepLeavesNothing(t *testing.T) {
	for _, tc := range []struct {
		name, trigger string
	}{
		{"insert", `CREATE TRIGGER qa_fail BEFORE INSERT ON comments BEGIN SELECT RAISE(ABORT, 'insert failed'); END`},
		// Fails on the second upload only, after the first one was linked.
		{"second link", `CREATE TRIGGER qa_fail BEFORE UPDATE ON attachments WHEN OLD.filename = 'b.png' BEGIN SELECT RAISE(ABORT, 'link failed'); END`},
		{"updated_at", `CREATE TRIGGER qa_fail BEFORE UPDATE OF updated_at ON issues BEGIN SELECT RAISE(ABORT, 'touch failed'); END`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, admin, iss := qaCommentSetup(t)
			a, err := st.CreateAttachment(admin.ID, "", "a.png", "image/png", "a.png", 5)
			if err != nil {
				t.Fatal(err)
			}
			b, err := st.CreateAttachment(admin.ID, "", "b.png", "image/png", "b.png", 5)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.db.Exec(tc.trigger); err != nil {
				t.Fatal(err)
			}
			body := fmt.Sprintf("![a](/api/attachments/%s/a.png) ![b](/api/attachments/%s/b.png)", a.ID, b.ID)
			if _, err := st.AddComment(admin.ID, "DEV-1", body); err == nil {
				t.Fatal("AddComment succeeded although a statement failed")
			}
			if n := qaCount(t, st, `SELECT COUNT(*) FROM comments`); n != 0 {
				t.Fatalf("%d comment(s) left by a failed AddComment", n)
			}
			if qaLinked(t, st, a.ID) || qaLinked(t, st, b.ID) {
				t.Fatal("an upload stayed linked after a failed AddComment")
			}
			if got, _ := st.GetIssue("DEV-1"); !got.UpdatedAt.Equal(iss.UpdatedAt) {
				t.Fatalf("updated_at moved: %v -> %v", iss.UpdatedAt, got.UpdatedAt)
			}

			if _, err := st.db.Exec(`DROP TRIGGER qa_fail`); err != nil {
				t.Fatal(err)
			}
			cm, err := st.AddComment(admin.ID, "DEV-1", body)
			if err != nil {
				t.Fatalf("retry: %v", err)
			}
			if n := qaCount(t, st, `SELECT COUNT(*) FROM comments`); n != 1 {
				t.Fatalf("retry left %d comments, want 1", n)
			}
			if !qaLinked(t, st, a.ID) || !qaLinked(t, st, b.ID) {
				t.Fatal("retry did not link the uploads")
			}
			if got, _ := st.GetIssue("DEV-1"); !got.UpdatedAt.Equal(cm.CreatedAt) {
				t.Fatalf("updated_at %v, want the comment's time %v", got.UpdatedAt, cm.CreatedAt)
			}
		})
	}
}

// An edit that fails on its second upload keeps the old body, the old
// updated_at, and links neither upload.
func TestQAUpdateCommentFailureOnSecondLinkLeavesNothing(t *testing.T) {
	st, admin, _ := qaCommentSetup(t)
	cm, err := st.AddComment(admin.ID, "DEV-1", "first")
	if err != nil {
		t.Fatal(err)
	}
	a, _ := st.CreateAttachment(admin.ID, "", "a.png", "image/png", "a.png", 5)
	b, _ := st.CreateAttachment(admin.ID, "", "b.png", "image/png", "b.png", 5)
	if _, err := st.db.Exec(`CREATE TRIGGER qa_fail BEFORE UPDATE ON attachments WHEN OLD.filename = 'b.png' BEGIN SELECT RAISE(ABORT, 'link failed'); END`); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("/api/attachments/%s/a.png /api/attachments/%s/b.png", a.ID, b.ID)
	if _, err := st.UpdateComment(admin, cm.ID, body); err == nil {
		t.Fatal("UpdateComment succeeded although linking failed")
	}
	got, _ := st.getComment(cm.ID)
	if got.Body != "first" || !got.UpdatedAt.Equal(cm.UpdatedAt) {
		t.Fatalf("failed edit changed the comment: %q %v", got.Body, got.UpdatedAt)
	}
	if qaLinked(t, st, a.ID) || qaLinked(t, st, b.ID) {
		t.Fatal("an upload stayed linked after a failed edit")
	}
}

// Uploads of another user are never linked, through a new comment or an edit
// (including an admin editing someone else's comment).
func TestQACommentNeverLinksOtherUsersUploads(t *testing.T) {
	st, admin, _ := qaCommentSetup(t)
	bob, err := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	if err != nil {
		t.Fatal(err)
	}
	bobs, err := st.CreateAttachment(bob.ID, "", "b.png", "image/png", "b.png", 5)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(admin.ID, "DEV-1", "/api/attachments/"+bobs.ID+"/b.png"); err != nil {
		t.Fatal(err)
	}
	if qaLinked(t, st, bobs.ID) {
		t.Fatal("admin's comment linked Bob's upload")
	}
	bc, err := st.AddComment(bob.ID, "DEV-1", "plain")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateComment(admin, bc.ID, "/api/attachments/"+bobs.ID+"/b.png"); err != nil {
		t.Fatal(err)
	}
	if qaLinked(t, st, bobs.ID) {
		t.Fatal("admin editing Bob's comment linked Bob's upload under the admin's name")
	}
}

// A member cannot edit or delete someone else's comment; nothing changes.
func TestQAEditOthersCommentForbidden(t *testing.T) {
	st, admin, _ := qaCommentSetup(t)
	bob, err := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	if err != nil {
		t.Fatal(err)
	}
	cm, err := st.AddComment(admin.ID, "DEV-1", "admin's")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateComment(bob, cm.ID, "hijacked"); !errors.Is(err, ErrForbidden) {
		t.Fatalf("UpdateComment by another member: err %v, want ErrForbidden", err)
	}
	if _, err := st.DeleteComment(bob, cm.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("DeleteComment by another member: err %v, want ErrForbidden", err)
	}
	if got, _ := st.getComment(cm.ID); got.Body != "admin's" {
		t.Fatalf("body changed to %q", got.Body)
	}
	if _, err := st.UpdateComment(bob, "nope", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown comment: %v", err)
	}
	if _, err := st.UpdateComment(admin, cm.ID, "   "); !errors.Is(err, ErrValidation) {
		t.Fatalf("blank edit: %v", err)
	}
}

// Many goroutines commenting on one issue at once: every comment saved, no
// error (no SQLITE_BUSY, no deadlock on the single connection).
func TestQAConcurrentCommentsOneIssue(t *testing.T) {
	st, admin, _ := qaCommentSetup(t)
	const n = 40
	atts := make([]*Attachment, n)
	for i := range atts {
		a, err := st.CreateAttachment(admin.ID, "", "a.png", "image/png", fmt.Sprintf("a%d.png", i), 5)
		if err != nil {
			t.Fatal(err)
		}
		atts[i] = a
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			_, err := st.AddComment(admin.ID, "DEV-1", fmt.Sprintf("c%d /api/attachments/%s/a.png", i, atts[i].ID))
			errs <- err
		}(i)
		go func() { // readers and other writers on the same issue meanwhile
			defer wg.Done()
			if _, err := st.ListComments(mustIssueID(st, "DEV-1")); err != nil {
				errs <- err
				return
			}
			_, err := st.GetIssue("DEV-1")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if c := qaCount(t, st, `SELECT COUNT(*) FROM comments`); c != n {
		t.Fatalf("%d comments saved, want %d", c, n)
	}
	if c := qaCount(t, st, `SELECT COUNT(*) FROM attachments WHERE issue_id IS NOT NULL`); c != n {
		t.Fatalf("%d uploads linked, want %d", c, n)
	}
}

func mustIssueID(st *Store, ref string) string {
	iss, err := st.GetIssue(ref)
	if err != nil {
		return ""
	}
	return iss.ID
}

// Commenting on an issue that is deleted meanwhile gives ErrNotFound (or
// succeeds before the delete), never a raw constraint error, and leaves no
// orphan comment.
func TestQACommentOnIssueDeletedMeanwhile(t *testing.T) {
	st, admin, _ := qaCommentSetup(t)
	if _, err := st.DeleteIssue("DEV-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(admin.ID, "DEV-1", "late"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("comment on deleted issue: %v, want ErrNotFound", err)
	}

	for round := 0; round < 30; round++ {
		iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "y"})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var cerr, derr error
		wg.Add(2)
		go func() { defer wg.Done(); _, cerr = st.AddComment(admin.ID, iss.Identifier, "racing") }()
		go func() { defer wg.Done(); _, derr = st.DeleteIssue(iss.Identifier) }()
		wg.Wait()
		if derr != nil {
			t.Fatalf("delete: %v", derr)
		}
		if cerr != nil && !errors.Is(cerr, ErrNotFound) {
			t.Fatalf("round %d: comment racing a delete gave %v, want nil or ErrNotFound", round, cerr)
		}
	}
	if c := qaCount(t, st, `SELECT COUNT(*) FROM comments`); c != 0 {
		t.Fatalf("%d orphan comment(s) left", c)
	}
}
