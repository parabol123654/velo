package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// #7: velo inbox lists the token user's unread notifications; --all adds
// read ones; --json prints the API's answer.
func TestInbox(t *testing.T) {
	st, url, tok := importServer(t) // the token is the admin's
	users, _ := st.ListUsers()
	admin := users[0]
	bob, _ := st.CreateUserDirect("bob@velo.dev", "Bob", "secret123", "member")
	if _, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "DEV", Title: "Fix the login page"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "DEV", Title: "Old news"}); err != nil {
		t.Fatal(err)
	}
	st.AddComment(bob.ID, "DEV-1", "looks done")
	st.AddComment(bob.ID, "DEV-2", "seen")
	ns, _, _ := st.ListNotifications(admin.ID, false, 0, nil)
	for _, n := range ns {
		if n.Identifier == "DEV-2" {
			st.MarkNotificationsRead(admin.ID, []string{n.ID}, false, nil)
		}
	}

	run := func(args ...string) string {
		t.Helper()
		out, err := captureStdout(t, func() error {
			return Run(append(args, "--url", url, "--token", tok))
		})
		if err != nil {
			t.Fatalf("velo %v: %v", args, err)
		}
		return out
	}
	out := run("inbox")
	if !strings.Contains(out, "DEV-1") || !strings.Contains(out, "Bob") || !strings.Contains(out, "commented") || !strings.Contains(out, "Fix the login page") {
		t.Fatalf("inbox:\n%s", out)
	}
	if strings.Contains(out, "DEV-2") {
		t.Fatalf("inbox shows a read notification without --all:\n%s", out)
	}
	if out := run("inbox", "--all"); !strings.Contains(out, "DEV-2") {
		t.Fatalf("inbox --all:\n%s", out)
	}
	var v db.NotificationList
	if err := json.Unmarshal([]byte(run("inbox", "--json")), &v); err != nil || len(v.Notifications) != 1 || v.UnreadCount != 1 {
		t.Fatalf("inbox --json: %+v %v", v, err)
	}
	// Reading the inbox does not mark anything read.
	if _, unread, _ := st.ListNotifications(admin.ID, false, 0, nil); unread != 1 {
		t.Fatalf("unread after velo inbox: %d", unread)
	}
}
