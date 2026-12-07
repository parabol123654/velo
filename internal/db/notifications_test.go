package db

import (
	"errors"
	"slices"
	"testing"
	"time"
)

// #7: who watches an issue, and who hears about which change.
func TestWatchersAndNotifications(t *testing.T) {
	st := newTestStore(t)
	var fired []Notification
	st.SetNotifyHook(func(ns []Notification) { fired = append(fired, ns...) })
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	cara, _ := st.CreateUserDirect("cara@velo.local", "Cara", "secret123", "member")
	dan, _ := st.CreateUserDirect("dan@velo.local", "Dan", "secret123", "member")
	st.CreateProject("DEV", "Dev", "")

	watching := func(userID, issueID string) bool {
		t.Helper()
		ok, err := st.IsWatching(userID, issueID)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	kinds := func(userID string) []string {
		t.Helper()
		ns, _, err := st.ListNotifications(userID, false, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, n := range ns {
			out = append(out, n.Kind)
		}
		return out
	}

	// The creator watches; an assignee given at creation watches and hears of it.
	iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "Watch me", AssigneeID: bob.ID})
	if err != nil {
		t.Fatal(err)
	}
	if !watching(admin.ID, iss.ID) || !watching(bob.ID, iss.ID) || watching(cara.ID, iss.ID) {
		t.Fatal("creator and assignee must watch, nobody else")
	}
	if got := kinds(bob.ID); !slices.Equal(got, []string{"assigned"}) {
		t.Fatalf("bob after create: %v", got)
	}
	if got := kinds(admin.ID); len(got) != 0 {
		t.Fatalf("the actor is never notified: %v", got)
	}

	// A comment notifies the watchers but not its author, who now watches.
	if _, err := st.AddComment(cara.ID, iss.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	if !watching(cara.ID, iss.ID) {
		t.Fatal("commenter must watch")
	}
	if got := kinds(admin.ID); !slices.Equal(got, []string{"comment"}) {
		t.Fatalf("admin after comment: %v", got)
	}
	if got := kinds(cara.ID); len(got) != 0 {
		t.Fatalf("cara notified of her own comment: %v", got)
	}

	// Other edits do not notify.
	desc, title := "new text", "Renamed"
	if _, err := st.UpdateIssue(bob.ID, iss.ID, UpdateIssueInput{Description: &desc, Title: &title}); err != nil {
		t.Fatal(err)
	}
	if got := kinds(admin.ID); len(got) != 1 {
		t.Fatalf("description edit notified: %v", got)
	}

	// A state change notifies watchers and the assignee, never the actor.
	done := "Done"
	if _, err := st.UpdateIssue(admin.ID, iss.ID, UpdateIssueInput{StateID: &done}); err != nil {
		t.Fatal(err)
	}
	if got := kinds(bob.ID); !slices.Equal(got, []string{"state", "comment", "assigned"}) {
		t.Fatalf("bob after state change (newest first): %v", got)
	}
	if got := kinds(cara.ID); !slices.Equal(got, []string{"state"}) {
		t.Fatalf("cara after state change: %v", got)
	}

	// Unwatching stops them; assigning makes the new assignee watch.
	if err := st.UnwatchIssue(cara.ID, iss.ID); err != nil || watching(cara.ID, iss.ID) {
		t.Fatalf("unwatch: %v", err)
	}
	if _, err := st.UpdateIssue(admin.ID, iss.Identifier, UpdateIssueInput{AssigneeID: &dan.ID}); err != nil {
		t.Fatal(err)
	}
	if !watching(dan.ID, iss.ID) {
		t.Fatal("new assignee must watch")
	}
	if got := kinds(dan.ID); !slices.Equal(got, []string{"assigned"}) {
		t.Fatalf("dan: %v", got)
	}
	if got := kinds(cara.ID); len(got) != 1 {
		t.Fatalf("cara notified after unwatching: %v", got)
	}
	if err := st.WatchIssue(cara.ID, iss.Identifier); err != nil || !watching(cara.ID, iss.ID) {
		t.Fatalf("watch by identifier: %v", err)
	}
	if err := st.WatchIssue(cara.ID, iss.ID); err != nil {
		t.Fatalf("watching twice is fine: %v", err)
	}
	if err := st.WatchIssue(cara.ID, "DEV-99"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("watch a missing issue: %v", err)
	}

	// The hook saw each notification after commit, with the issue's details.
	if len(fired) == 0 {
		t.Fatal("hook not called")
	}
	for _, n := range fired {
		if n.UserID == "" || n.Identifier != iss.Identifier || n.ActorName == "" || n.ProjectID != iss.ProjectID {
			t.Fatalf("hook got an incomplete notification: %+v", n)
		}
	}
	total := 0
	for _, u := range []string{admin.ID, bob.ID, cara.ID, dan.ID} {
		total += len(kinds(u))
	}
	if len(fired) != total {
		t.Fatalf("hook got %d notifications, stored %d", len(fired), total)
	}
}

func TestNotificationListReadAndRetention(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	dev, _ := st.CreateProject("DEV", "Dev", "")
	ops, _ := st.CreateProject("OPS", "Ops", "")
	a, _ := st.CreateIssue(bob.ID, CreateIssueInput{ProjectRef: "DEV", Title: "A"})
	b, _ := st.CreateIssue(bob.ID, CreateIssueInput{ProjectRef: "OPS", Title: "B"})
	for _, id := range []string{a.ID, b.ID, a.ID} {
		if _, err := st.AddComment(admin.ID, id, "ping"); err != nil {
			t.Fatal(err)
		}
	}

	ns, unread, err := st.ListNotifications(bob.ID, false, 0, nil)
	if err != nil || len(ns) != 3 || unread != 3 {
		t.Fatalf("list: %d items, %d unread, %v", len(ns), unread, err)
	}
	if n := ns[0]; n.Identifier != "DEV-1" || n.Title != "A" || n.ActorName != "Admin" || n.Kind != "comment" || n.ReadAt != nil {
		t.Fatalf("newest first, with details: %+v", n)
	}
	if ns, _, _ := st.ListNotifications(bob.ID, false, 2, nil); len(ns) != 2 {
		t.Fatalf("limit: %d", len(ns))
	}
	// A project-restricted view counts and lists only its projects.
	if ns, unread, _ := st.ListNotifications(bob.ID, false, 0, []string{ops.ID}); len(ns) != 1 || unread != 1 || ns[0].Identifier != "OPS-1" {
		t.Fatalf("restricted list: %d items, %d unread", len(ns), unread)
	}
	if ns, unread, _ := st.ListNotifications(bob.ID, false, 0, []string{}); len(ns) != 0 || unread != 0 {
		t.Fatalf("no projects: %d items, %d unread", len(ns), unread)
	}

	// Marking read: own ids only, within the allowed projects.
	if unread, err := st.MarkNotificationsRead(admin.ID, []string{ns[0].ID}, false, nil); err != nil || unread != 0 {
		t.Fatalf("another user's id: %d %v", unread, err)
	}
	if unread, err := st.MarkNotificationsRead(bob.ID, []string{ns[0].ID}, false, []string{ops.ID}); err != nil || unread != 1 {
		t.Fatalf("id outside the allowed projects: %d %v", unread, err)
	}
	if _, unread, _ := st.ListNotifications(bob.ID, false, 0, nil); unread != 3 {
		t.Fatalf("marked through another user or project: %d unread", unread)
	}
	if unread, err := st.MarkNotificationsRead(bob.ID, []string{ns[0].ID}, false, nil); err != nil || unread != 2 {
		t.Fatalf("mark one: %d %v", unread, err)
	}
	if ns, _, _ := st.ListNotifications(bob.ID, true, 0, nil); len(ns) != 2 {
		t.Fatalf("unread only: %d", len(ns))
	}
	if unread, err := st.MarkNotificationsRead(bob.ID, nil, true, []string{dev.ID}); err != nil || unread != 0 {
		t.Fatalf("mark all in DEV (counts DEV only): %d %v", unread, err)
	}
	if _, unread, _ := st.ListNotifications(bob.ID, false, 0, nil); unread != 1 {
		t.Fatalf("mark all in DEV left %d unread overall, want 1 (OPS)", unread)
	}
	if unread, err := st.MarkNotificationsRead(bob.ID, nil, true, nil); err != nil || unread != 0 {
		t.Fatalf("mark all: %d %v", unread, err)
	}
	if _, err := st.MarkNotificationsRead(bob.ID, nil, false, nil); !errors.Is(err, ErrValidation) {
		t.Fatalf("neither ids nor all: %v", err)
	}

	// Retention: read and older than 90 days goes; unread stays however old.
	old := time.Now().UTC().Add(-91 * 24 * time.Hour)
	if _, err := st.db.Exec(`UPDATE notifications SET created_at = ?, read_at = ? WHERE issue_id = ?`, old, old, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(admin.ID, b.ID, "again"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE notifications SET created_at = ? WHERE read_at IS NULL`, old); err != nil {
		t.Fatal(err)
	}
	n, err := st.DeleteOldNotifications()
	if err != nil || n != 1 {
		t.Fatalf("deleted %d, %v", n, err)
	}
	if ns, unread, _ := st.ListNotifications(bob.ID, false, 0, nil); len(ns) != 3 || unread != 1 {
		t.Fatalf("after retention: %d items, %d unread", len(ns), unread)
	}

	// Deleting the issue takes its watchers and notifications with it.
	if _, err := st.DeleteIssue(a.ID); err != nil {
		t.Fatal(err)
	}
	if ns, _, _ := st.ListNotifications(bob.ID, false, 0, nil); len(ns) != 1 {
		t.Fatalf("after delete: %d", len(ns))
	}
	var watchers int
	st.db.QueryRow(`SELECT COUNT(*) FROM issue_watchers WHERE issue_id = ?`, a.ID).Scan(&watchers)
	if watchers != 0 {
		t.Fatalf("watchers left after delete: %d", watchers)
	}
}

// Claiming notifies watchers; the claimer is the actor and hears nothing.
func TestClaimNotifiesWatchers(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	st.CreateProject("DEV", "Dev", "")
	iss, _ := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "Claim me"})
	if _, err := st.ClaimIssue(bob.ID, iss.ID); err != nil {
		t.Fatal(err)
	}
	ns, _, _ := st.ListNotifications(admin.ID, false, 0, nil)
	var got []string
	for _, n := range ns {
		got = append(got, n.Kind)
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"assigned", "state"}) {
		t.Fatalf("admin after claim: %v", got)
	}
	if ns, _, _ := st.ListNotifications(bob.ID, false, 0, nil); len(ns) != 0 {
		t.Fatalf("claimer notified: %d", len(ns))
	}
	if ok, _ := st.IsWatching(bob.ID, iss.ID); !ok {
		t.Fatal("claimer (now assignee) must watch")
	}
}

// Importing a project notifies nobody: it copies history, it is not news.
func TestImportDoesNotNotify(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	st.CreateProject("DEV", "Dev", "")
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "Has comments", AssigneeID: bob.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(admin.ID, "DEV-1", "one"); err != nil {
		t.Fatal(err)
	}
	bundle, err := st.ExportProjectJSON("DEV")
	if err != nil {
		t.Fatal(err)
	}
	before, _, _ := st.ListNotifications(bob.ID, false, 0, nil)
	bundle.Project.Key = "NEW"
	if _, err := st.ImportProjectJSON(admin.ID, bundle); err != nil {
		t.Fatal(err)
	}
	after, _, _ := st.ListNotifications(bob.ID, false, 0, nil)
	if len(after) != len(before) {
		t.Fatalf("import notified bob: %d -> %d", len(before), len(after))
	}
}

// The GitHub bot cannot log in, so it never gets notifications: they would
// stay unread, and unread ones are never deleted.
func TestGitHubBotGetsNoNotifications(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	st.CreateProject("DEV", "Dev", "")
	iss, _ := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "Fix it"})
	bot, err := st.GitHubUserID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(bot, iss.ID, "Referenced in abc123"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(admin.ID, iss.ID, "thanks"); err != nil {
		t.Fatal(err)
	}
	if ns, _, _ := st.ListNotifications(bot, false, 0, nil); len(ns) != 0 {
		t.Fatalf("bot got %d notifications", len(ns))
	}
	if ns, _, _ := st.ListNotifications(admin.ID, false, 0, nil); len(ns) != 1 {
		t.Fatalf("admin should hear of the bot's comment: %d", len(ns))
	}
}
