package db

import (
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

// qaKinds returns the kinds of a user's notifications, newest first.
func qaKinds(t *testing.T, st *Store, userID string) []string {
	t.Helper()
	ns, _, err := st.ListNotifications(userID, false, 200, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, n := range ns {
		out = append(out, n.Kind)
	}
	return out
}

// Self-assignment, a comment by the assignee and patches that change
// nothing notify nobody twice and never the actor.
func TestQANotifyNoSelfNoDuplicates(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	st.CreateProject("DEV", "Dev", "")

	// Self-assigned at creation: nobody hears of it.
	iss, err := st.CreateIssue(bob.ID, CreateIssueInput{ProjectRef: "DEV", Title: "Mine", AssigneeID: bob.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got := qaKinds(t, st, bob.ID); len(got) != 0 {
		t.Fatalf("self-assign at create notified bob: %v", got)
	}
	// The assignee (also creator and watcher) comments: no notification for him.
	if _, err := st.AddComment(bob.ID, iss.ID, "on it"); err != nil {
		t.Fatal(err)
	}
	if got := qaKinds(t, st, bob.ID); len(got) != 0 {
		t.Fatalf("assignee notified of his own comment: %v", got)
	}
	// Admin comments: bob is watcher and assignee, but hears once.
	if _, err := st.AddComment(admin.ID, iss.ID, "ping"); err != nil {
		t.Fatal(err)
	}
	if got := qaKinds(t, st, bob.ID); !slices.Equal(got, []string{"comment"}) {
		t.Fatalf("watcher+assignee: %v, want one comment", got)
	}
	// Re-assigning to the same user and setting the same state are no change.
	same := bob.ID
	state := iss.StateID
	for i := 0; i < 5; i++ {
		if _, err := st.UpdateIssue(admin.ID, iss.ID, UpdateIssueInput{AssigneeID: &same, StateID: &state}); err != nil {
			t.Fatal(err)
		}
	}
	if got := qaKinds(t, st, bob.ID); len(got) != 1 {
		t.Fatalf("no-op patches notified: %v", got)
	}
	// Bob self-assigns again after an unassign by admin: admin hears, bob does not.
	empty := ""
	if _, err := st.UpdateIssue(admin.ID, iss.ID, UpdateIssueInput{AssigneeID: &empty}); err != nil {
		t.Fatal(err)
	}
	if got := qaKinds(t, st, bob.ID); !slices.Equal(got, []string{"assigned", "comment"}) {
		t.Fatalf("unassigned bob: %v", got)
	}
	if _, err := st.UpdateIssue(bob.ID, iss.ID, UpdateIssueInput{AssigneeID: &same}); err != nil {
		t.Fatal(err)
	}
	if got := qaKinds(t, st, bob.ID); len(got) != 2 {
		t.Fatalf("self-assign notified bob: %v", got)
	}
	if got := qaKinds(t, st, admin.ID); !slices.Equal(got, []string{"assigned"}) {
		t.Fatalf("admin after bob self-assigns: %v", got)
	}
	// Claiming an issue you already hold in a started state changes nothing.
	if _, err := st.ClaimIssue(bob.ID, iss.ID); err != nil {
		t.Fatal(err)
	}
	before := len(qaKinds(t, st, admin.ID))
	if _, err := st.ClaimIssue(bob.ID, iss.ID); err != nil {
		t.Fatal(err)
	}
	if got := len(qaKinds(t, st, admin.ID)); got != before {
		t.Fatalf("second claim notified: %d -> %d", before, got)
	}
}

// Disabled users get nothing, as watcher or as assignee; the GitHub bot as
// assignee gets nothing either.
func TestQANotifySkipsDisabledUsers(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	cara, _ := st.CreateUserDirect("cara@velo.local", "Cara", "secret123", "member")
	st.CreateProject("DEV", "Dev", "")
	iss, _ := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "X", AssigneeID: bob.ID})
	if err := st.WatchIssue(cara.ID, iss.ID); err != nil {
		t.Fatal(err)
	}
	yes := true
	for _, u := range []string{bob.ID, cara.ID} {
		if _, err := st.UpdateUser(admin.ID, u, UpdateUserInput{Disabled: &yes}); err != nil {
			t.Fatal(err)
		}
	}
	bobBefore := len(qaKinds(t, st, bob.ID))
	if _, err := st.AddComment(admin.ID, iss.ID, "anyone?"); err != nil {
		t.Fatal(err)
	}
	done := "Done"
	if _, err := st.UpdateIssue(admin.ID, iss.ID, UpdateIssueInput{StateID: &done}); err != nil {
		t.Fatal(err)
	}
	if got := len(qaKinds(t, st, bob.ID)); got != bobBefore {
		t.Fatalf("disabled assignee notified: %d -> %d", bobBefore, got)
	}
	if got := qaKinds(t, st, cara.ID); len(got) != 0 {
		t.Fatalf("disabled watcher notified: %v", got)
	}
	// Re-enabled: notified again from then on, nothing back-filled.
	no := false
	if _, err := st.UpdateUser(admin.ID, cara.ID, UpdateUserInput{Disabled: &no}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(admin.ID, iss.ID, "back?"); err != nil {
		t.Fatal(err)
	}
	if got := qaKinds(t, st, cara.ID); !slices.Equal(got, []string{"comment"}) {
		t.Fatalf("re-enabled watcher: %v", got)
	}
}

// A write that fails after notifyTx ran rolls the notifications back and
// never calls the hook.
func TestQANotifyRollbackOnFailedWrite(t *testing.T) {
	st := newTestStore(t)
	var fired int
	var mu sync.Mutex
	st.SetNotifyHook(func(ns []Notification) { mu.Lock(); fired += len(ns); mu.Unlock() })
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	st.CreateProject("DEV", "Dev", "")
	iss, _ := st.CreateIssue(bob.ID, CreateIssueInput{ProjectRef: "DEV", Title: "X"})

	// AddComment updates issues.updated_at after notifyTx: make that fail.
	if _, err := st.db.Exec(`CREATE TRIGGER qa_boom BEFORE UPDATE OF updated_at ON issues
		BEGIN SELECT RAISE(ABORT, 'qa boom'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(admin.ID, iss.ID, "never"); err == nil {
		t.Fatal("comment succeeded despite the trigger")
	}
	done := "Done"
	if _, err := st.UpdateIssue(admin.ID, iss.ID, UpdateIssueInput{StateID: &done}); err == nil {
		t.Fatal("patch succeeded despite the trigger")
	}
	if _, err := st.ClaimIssue(admin.ID, iss.ID); err == nil {
		t.Fatal("claim succeeded despite the trigger")
	}
	if n := qaCount(t, st, `SELECT COUNT(*) FROM notifications`); n != 0 {
		t.Fatalf("%d notifications survived a rolled-back write", n)
	}
	if n := qaCount(t, st, `SELECT COUNT(*) FROM issue_watchers WHERE user_id = ?`, admin.ID); n != 0 {
		t.Fatalf("rolled-back comment left admin watching")
	}
	mu.Lock()
	defer mu.Unlock()
	if fired != 0 {
		t.Fatalf("hook got %d notifications of rolled-back writes", fired)
	}

	// Validation failures write nothing either.
	if _, err := st.db.Exec(`DROP TRIGGER qa_boom`); err != nil {
		t.Fatal(err)
	}
	bad := "No such state"
	if _, err := st.UpdateIssue(admin.ID, iss.ID, UpdateIssueInput{StateID: &bad}); err == nil {
		t.Fatal("unknown state accepted")
	}
	ghost := "no-such-user"
	if _, err := st.UpdateIssue(admin.ID, iss.ID, UpdateIssueInput{AssigneeID: &ghost}); err == nil {
		t.Fatal("unknown assignee accepted")
	}
	if _, err := st.AddComment(admin.ID, iss.ID, "   "); err == nil {
		t.Fatal("blank comment accepted")
	}
	if n := qaCount(t, st, `SELECT COUNT(*) FROM notifications`); n != 0 || fired != 0 {
		t.Fatalf("failed validation wrote %d notifications, hook %d", n, fired)
	}
}

// Many comments and state changes at once: each notification is stored
// once, the hook sees exactly the stored ones, and counts are as expected.
func TestQANotifyConcurrent(t *testing.T) {
	st := newTestStore(t)
	var mu sync.Mutex
	seen := map[string]int{}
	st.SetNotifyHook(func(ns []Notification) {
		mu.Lock()
		defer mu.Unlock()
		for _, n := range ns {
			seen[n.ID]++
		}
	})
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	var users []*User
	users = append(users, admin)
	for i := 0; i < 4; i++ {
		u, err := st.CreateUserDirect(fmt.Sprintf("u%d@velo.local", i), fmt.Sprintf("U%d", i), "secret123", "member")
		if err != nil {
			t.Fatal(err)
		}
		users = append(users, u)
	}
	st.CreateProject("DEV", "Dev", "")
	iss, _ := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "Busy"})
	for _, u := range users {
		if err := st.WatchIssue(u.ID, iss.ID); err != nil {
			t.Fatal(err)
		}
	}
	const perUser = 8
	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for _, u := range users {
		for i := 0; i < perUser; i++ {
			wg.Add(1)
			go func(uid string, i int) {
				defer wg.Done()
				if _, err := st.AddComment(uid, iss.ID, fmt.Sprintf("c%d", i)); err != nil {
					errs <- err
				}
			}(u.ID, i)
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	// Each user hears of every comment but their own.
	want := perUser * (len(users) - 1)
	for _, u := range users {
		if n := qaCount(t, st, `SELECT COUNT(*) FROM notifications WHERE user_id = ?`, u.ID); n != want {
			t.Fatalf("%s: %d notifications, want %d", u.Name, n, want)
		}
		if _, unread, _ := st.ListNotifications(u.ID, true, 200, nil); unread != want {
			t.Fatalf("%s: unread %d, want %d", u.Name, unread, want)
		}
	}

	// Concurrent state toggles by different users.
	states := []string{"In Progress", "Todo"}
	for i, u := range users {
		for j := 0; j < 4; j++ {
			wg.Add(1)
			go func(uid, s string) {
				defer wg.Done()
				_, _ = st.UpdateIssue(uid, iss.ID, UpdateIssueInput{StateID: &s})
			}(u.ID, states[(i+j)%2])
		}
	}
	wg.Wait()

	total := qaCount(t, st, `SELECT COUNT(*) FROM notifications`)
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != total {
		t.Fatalf("hook saw %d distinct notifications, DB has %d", len(seen), total)
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("notification %s announced %d times", id, n)
		}
	}
	// State notifications come in whole sets: one per non-actor watcher.
	if n := qaCount(t, st, `SELECT COUNT(*) FROM notifications WHERE kind = 'state'`); n%(len(users)-1) != 0 {
		t.Fatalf("%d state notifications is not a multiple of %d", n, len(users)-1)
	}
}

// Retention: a read notification created more than 90 days ago goes (even
// if read recently); read ones just inside 90 days and unread ones however
// old stay.
func TestQANotificationRetentionBoundary(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	st.CreateProject("DEV", "Dev", "")
	iss, _ := st.CreateIssue(bob.ID, CreateIssueInput{ProjectRef: "DEV", Title: "X"})
	for i := 0; i < 5; i++ {
		if _, err := st.AddComment(admin.ID, iss.ID, fmt.Sprintf("c%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	ns, _, _ := st.ListNotifications(bob.ID, false, 0, nil)
	if len(ns) != 5 {
		t.Fatalf("setup: %d", len(ns))
	}
	now := time.Now().UTC()
	day := 24 * time.Hour
	set := func(id string, created time.Time, read *time.Time) {
		t.Helper()
		var r any
		if read != nil {
			r = *read
		}
		if _, err := st.db.Exec(`UPDATE notifications SET created_at = ?, read_at = ? WHERE id = ?`, created, r, id); err != nil {
			t.Fatal(err)
		}
	}
	justOut, justIn := now.Add(-90*day-time.Hour), now.Add(-90*day+time.Hour)
	recent := now.Add(-time.Hour)
	set(ns[0].ID, justOut, &recent)           // read yesterday, created 90d+1h ago: goes
	set(ns[1].ID, justIn, &justIn)            // read, 90d-1h old: stays
	set(ns[2].ID, now.Add(-1000*day), nil)    // unread, very old: stays
	set(ns[3].ID, now.Add(-365*day), &justIn) // read long ago: goes
	set(ns[4].ID, now, &now)                  // new and read: stays
	n, err := st.DeleteOldNotifications()
	if err != nil || n != 2 {
		t.Fatalf("deleted %d, %v; want 2", n, err)
	}
	left, unread, _ := st.ListNotifications(bob.ID, false, 0, nil)
	var ids []string
	for _, x := range left {
		ids = append(ids, x.ID)
	}
	for _, keep := range []string{ns[1].ID, ns[2].ID, ns[4].ID} {
		if !slices.Contains(ids, keep) {
			t.Fatalf("kept the wrong ones: %v", ids)
		}
	}
	if unread != 1 {
		t.Fatalf("unread %d, want 1", unread)
	}
	// Running it again deletes nothing more.
	if n, _ := st.DeleteOldNotifications(); n != 0 {
		t.Fatalf("second run deleted %d", n)
	}
}

// Watchers and notifications go with their user: a user with no history
// beyond watching and being notified can be deleted, and their rows go.
func TestQAWatcherUserDeleteCascades(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	dan, _ := st.CreateUserDirect("dan@velo.local", "Dan", "secret123", "member")
	st.CreateProject("DEV", "Dev", "")
	iss, _ := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "X"})
	if err := st.WatchIssue(dan.ID, iss.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(admin.ID, iss.ID, "hi"); err != nil {
		t.Fatal(err)
	}
	if n := qaCount(t, st, `SELECT COUNT(*) FROM notifications WHERE user_id = ?`, dan.ID); n != 1 {
		t.Fatalf("setup: %d", n)
	}
	if err := st.DeleteUser(admin.ID, dan.ID); err != nil {
		t.Fatalf("delete a user who only watched: %v", err)
	}
	if n := qaCount(t, st, `SELECT COUNT(*) FROM notifications WHERE user_id = ?`, dan.ID); n != 0 {
		t.Fatalf("notifications left: %d", n)
	}
	if n := qaCount(t, st, `SELECT COUNT(*) FROM issue_watchers WHERE user_id = ?`, dan.ID); n != 0 {
		t.Fatalf("watchers left: %d", n)
	}
	// The issue still works for others.
	if _, err := st.AddComment(admin.ID, iss.ID, "still fine"); err != nil {
		t.Fatal(err)
	}
	// Watching a deleted user's way: WatchIssue for a missing user is refused.
	if err := st.WatchIssue(dan.ID, iss.ID); err == nil {
		t.Fatal("a deleted user could watch")
	}
}

// Deleting an issue: watchers and notifications go; others' unread counts drop.
func TestQAIssueDeleteCascades(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	st.CreateProject("DEV", "Dev", "")
	a, _ := st.CreateIssue(bob.ID, CreateIssueInput{ProjectRef: "DEV", Title: "A"})
	b, _ := st.CreateIssue(bob.ID, CreateIssueInput{ProjectRef: "DEV", Title: "B", ParentRef: a.ID})
	st.AddComment(admin.ID, a.ID, "on a")
	st.AddComment(admin.ID, b.ID, "on b")
	if _, unread, _ := st.ListNotifications(bob.ID, false, 0, nil); unread != 2 {
		t.Fatalf("setup unread %d", unread)
	}
	if _, err := st.DeleteIssue(a.Identifier); err != nil {
		t.Fatal(err)
	}
	ns, unread, _ := st.ListNotifications(bob.ID, false, 0, nil)
	if unread != 1 || len(ns) != 1 || ns[0].IssueID != b.ID {
		t.Fatalf("after deleting the parent: %d unread %+v", unread, ns)
	}
	if n := qaCount(t, st, `SELECT COUNT(*) FROM issue_watchers WHERE issue_id = ?`, a.ID); n != 0 {
		t.Fatalf("watchers of a deleted issue: %d", n)
	}
	if err := st.WatchIssue(bob.ID, a.ID); err == nil {
		t.Fatal("watching a deleted issue succeeded")
	}
	if err := st.UnwatchIssue(bob.ID, a.ID); err == nil {
		t.Fatal("unwatching a deleted issue succeeded")
	}
}

// MarkNotificationsRead: odd inputs.
func TestQAMarkReadInputs(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	st.CreateProject("DEV", "Dev", "")
	iss, _ := st.CreateIssue(bob.ID, CreateIssueInput{ProjectRef: "DEV", Title: "X"})
	st.AddComment(admin.ID, iss.ID, "one")
	st.AddComment(admin.ID, iss.ID, "two")
	ns, _, _ := st.ListNotifications(bob.ID, false, 0, nil)

	// Unknown, duplicate and empty-string ids are ignored.
	unread, err := st.MarkNotificationsRead(bob.ID, []string{"nope", "", ns[0].ID, ns[0].ID}, false, nil)
	if err != nil || unread != 1 {
		t.Fatalf("mixed ids: %d %v", unread, err)
	}
	// Marking an already read one again keeps its first read_at.
	first, _, _ := st.ListNotifications(bob.ID, false, 0, nil)
	var readAt time.Time
	for _, n := range first {
		if n.ID == ns[0].ID {
			readAt = *n.ReadAt
		}
	}
	if _, err := st.MarkNotificationsRead(bob.ID, []string{ns[0].ID}, false, nil); err != nil {
		t.Fatal(err)
	}
	again, _, _ := st.ListNotifications(bob.ID, false, 0, nil)
	for _, n := range again {
		if n.ID == ns[0].ID && !n.ReadAt.Equal(readAt) {
			t.Fatalf("read_at moved: %v -> %v", readAt, n.ReadAt)
		}
	}
	// Exactly 1000 ids is fine, 1001 is not.
	many := make([]string, 1000)
	for i := range many {
		many[i] = fmt.Sprintf("x%d", i)
	}
	if _, err := st.MarkNotificationsRead(bob.ID, many, false, nil); err != nil {
		t.Fatalf("1000 ids: %v", err)
	}
	if _, err := st.MarkNotificationsRead(bob.ID, append(many, "y"), false, nil); err == nil {
		t.Fatal("1001 ids accepted")
	}
	// A restricted view with no projects marks nothing.
	if unread, err := st.MarkNotificationsRead(bob.ID, nil, true, []string{}); err != nil || unread != 0 {
		t.Fatalf("no projects: %d %v", unread, err)
	}
	if _, unread, _ := st.ListNotifications(bob.ID, false, 0, nil); unread != 1 {
		t.Fatalf("a token with no projects marked read: %d unread", unread)
	}
}

// A database made before #7 (no issue_watchers or notifications) opens with
// this build, and its existing issues work: the assignee hears of changes
// even though nobody was recorded as watching.
func TestQANotificationsMigrationFromOldDB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	st.CreateProject("DEV", "Dev", "")
	iss, _ := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "Old", AssigneeID: bob.ID})
	// Turn it into a pre-#7 database.
	for _, q := range []string{`DROP TABLE notifications`, `DROP TABLE issue_watchers`} {
		if _, err := st.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	st.Close()

	st, err = Open(path)
	if err != nil {
		t.Fatalf("open old db: %v", err)
	}
	defer st.Close()
	if _, err := st.AddComment(admin.ID, iss.ID, "after upgrade"); err != nil {
		t.Fatal(err)
	}
	if got := qaKinds(t, st, bob.ID); !slices.Equal(got, []string{"comment"}) {
		t.Fatalf("assignee of an old issue: %v", got)
	}
	// Foreign keys and cascades hold on the recreated tables.
	var fk int
	st.db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_list('notifications') WHERE on_delete = 'CASCADE'`).Scan(&fk)
	if fk != 3 {
		t.Fatalf("notifications cascades: %d, want 3", fk)
	}
	if _, err := st.DeleteIssue(iss.ID); err != nil {
		t.Fatal(err)
	}
	if n := qaCount(t, st, `SELECT COUNT(*) FROM notifications`); n != 0 {
		t.Fatalf("left after delete: %d", n)
	}
}
