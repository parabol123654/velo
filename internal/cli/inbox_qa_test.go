package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// velo inbox: empty inbox, read-only and project-restricted tokens, bad
// flags, and no saved config.
func TestQAInbox(t *testing.T) {
	st, url, tok := importServer(t)
	users, _ := st.ListUsers()
	admin := users[0]

	run := func(args ...string) (string, error) {
		t.Helper()
		return captureStdout(t, func() error { return Run(args) })
	}

	// Empty inbox: JSON has an empty list, not null; text says 0 unread.
	out, err := run("inbox", "--json", "--url", url, "--token", tok)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"notifications": []`) || !strings.Contains(out, `"unread_count": 0`) {
		t.Fatalf("empty --json:\n%s", out)
	}
	if out, err := run("inbox", "--url", url, "--token", tok); err != nil || !strings.Contains(out, "0 unread") {
		t.Fatalf("empty text: %v\n%s", err, out)
	}

	bob, _ := st.CreateUserDirect("bob@velo.dev", "Bob", "secret123", "member")
	st.CreateProject("OPS", "Ops", "")
	st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "DEV", Title: "Dev\tissue with a tab"})
	st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "OPS", Title: "Ops issue"})
	st.AddComment(bob.ID, "DEV-1", "c")
	st.AddComment(bob.ID, "OPS-1", "c")

	ro, _, _ := st.CreateAPIToken(admin.ID, "ro", db.TokenScope{Access: "read"})
	out, err = run("inbox", "--json", "--url", url, "--token", ro)
	var l db.NotificationList
	if err != nil || json.Unmarshal([]byte(out), &l) != nil || len(l.Notifications) != 2 || l.UnreadCount != 2 {
		t.Fatalf("read-only token: %v\n%s", err, out)
	}
	ops, _, _ := st.CreateAPIToken(admin.ID, "ops", db.TokenScope{Projects: []string{"OPS"}})
	out, err = run("inbox", "--url", url, "--token", ops)
	if err != nil || strings.Contains(out, "DEV-1") || !strings.Contains(out, "OPS-1") || !strings.Contains(out, "1 unread") {
		t.Fatalf("OPS token:\n%s %v", out, err)
	}

	// Errors are errors (non-zero exit), not empty output.
	if _, err := run("inbox", "--url", url, "--token", "vt_wrong"); err == nil {
		t.Fatal("bad token: no error")
	}
	if _, err := run("inbox", "--nope", "--url", url, "--token", tok); err == nil {
		t.Fatal("unknown flag: no error")
	}
	// Without --url/--token it uses the (isolated) config: an unreachable
	// server, so an error, never the developer's real server.
	if _, err := run("inbox"); err == nil {
		t.Fatal("no config: no error")
	}
	if _, unread, _ := st.ListNotifications(admin.ID, false, 0, nil); unread != 2 {
		t.Fatalf("velo inbox marked something read: %d", unread)
	}
}
