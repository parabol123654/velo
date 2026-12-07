package mcp

import (
	"bytes"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/web"
)

// #7: list_notifications shows the token user's inbox; unread_only narrows it.
func TestListNotificationsTool(t *testing.T) {
	tmp := t.TempDir()
	st, err := db.Open(filepath.Join(tmp, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	admin, _ := st.CreateFirstAdmin("agent@velo.dev", "Agent", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.dev", "Bob", "secret123", "member")
	tok, _, _ := st.CreateAPIToken(admin.ID, "mcp", db.TokenScope{})
	st.CreateProject("DEV", "Dev", "")
	st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "DEV", Title: "Mine"})
	st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "DEV", Title: "Also mine"})
	st.AddComment(bob.ID, "DEV-1", "please look")
	st.AddComment(bob.ID, "DEV-2", "done")
	ns, _, _ := st.ListNotifications(admin.ID, false, 0, nil)
	for _, n := range ns {
		if n.Identifier == "DEV-2" {
			st.MarkNotificationsRead(admin.ID, []string{n.ID}, false, nil)
		}
	}

	distFS, _ := web.DistFS()
	srv, _ := server.New(st, tmp, distFS)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	var out bytes.Buffer
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_notifications","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_notifications","arguments":{"unread_only":true}}}`,
	}, "\n") + "\n"
	if err := ServeStdio(strings.NewReader(in), &out, client.New(ts.URL, tok), false); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("responses: %s", out.String())
	}
	if !strings.Contains(lines[0], "DEV-1") || !strings.Contains(lines[0], "DEV-2") || !strings.Contains(lines[0], "Bob") {
		t.Fatalf("all: %s", lines[0])
	}
	if !strings.Contains(lines[1], "DEV-1") || strings.Contains(lines[1], "DEV-2") || strings.Contains(lines[1], `"isError":true`) {
		t.Fatalf("unread only: %s", lines[1])
	}
}
