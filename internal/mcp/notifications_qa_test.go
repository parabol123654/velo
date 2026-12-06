package mcp

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/web"
)

// list_notifications through ServeStdio: limits, wrong types, read-only and
// project-restricted tokens, and the tool's hints.
func TestQAListNotificationsTool(t *testing.T) {
	tmp := t.TempDir()
	st, err := db.Open(filepath.Join(tmp, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	admin, _ := st.CreateFirstAdmin("agent@velo.dev", "Agent", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.dev", "Bob", "secret123", "member")
	st.CreateProject("DEV", "Dev", "")
	st.CreateProject("OPS", "Ops", "")
	st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "DEV", Title: "Dev one"})
	st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "OPS", Title: "Ops one"})
	for i := 0; i < 3; i++ {
		st.AddComment(bob.ID, "DEV-1", "x")
	}
	st.AddComment(bob.ID, "OPS-1", "y")
	full, _, _ := st.CreateAPIToken(admin.ID, "all", db.TokenScope{})
	ro, _, _ := st.CreateAPIToken(admin.ID, "ro", db.TokenScope{Access: "read"})
	ops, _, _ := st.CreateAPIToken(admin.ID, "ops", db.TokenScope{Projects: []string{"OPS"}})

	distFS, _ := web.DistFS()
	srv, _ := server.New(st, tmp, distFS)
	ts := httptest.NewServer(srv)
	defer ts.Close()

	type result struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	run := func(tok string, args string) result {
		t.Helper()
		var out bytes.Buffer
		in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_notifications","arguments":` + args + `}}` + "\n"
		if err := ServeStdio(strings.NewReader(in), &out, client.New(ts.URL, tok), false); err != nil {
			t.Fatal(err)
		}
		var r result
		if err := json.Unmarshal(out.Bytes(), &r); err != nil {
			t.Fatalf("%s: %v %s", args, err, out.String())
		}
		return r
	}
	list := func(r result) db.NotificationList {
		t.Helper()
		var l db.NotificationList
		if r.Result.IsError || len(r.Result.Content) == 0 {
			t.Fatalf("error result: %+v", r)
		}
		if err := json.Unmarshal([]byte(r.Result.Content[0].Text), &l); err != nil {
			t.Fatalf("not JSON: %s", r.Result.Content[0].Text)
		}
		return l
	}

	if l := list(run(full, `{"limit":2}`)); len(l.Notifications) != 2 || l.UnreadCount != 4 {
		t.Errorf("limit 2: %d items, unread %d", len(l.Notifications), l.UnreadCount)
	}
	if l := list(run(full, `{"limit":1000}`)); len(l.Notifications) != 4 {
		t.Errorf("limit 1000: %d items", len(l.Notifications))
	}
	if l := list(run(full, `null`)); len(l.Notifications) != 4 {
		t.Errorf("null arguments: %d items", len(l.Notifications))
	}
	for _, bad := range []string{`{"limit":"abc"}`, `{"limit":2.5}`, `{"limit":"3"}`} {
		if r := run(full, bad); !r.Result.IsError && r.Error == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if l := list(run(ro, `{"unread_only":true}`)); len(l.Notifications) != 4 {
		t.Errorf("read-only token: %d items", len(l.Notifications))
	}
	if l := list(run(ops, `{}`)); len(l.Notifications) != 1 || l.UnreadCount != 1 || l.Notifications[0].ProjectKey != "OPS" {
		t.Errorf("OPS token: %+v", l)
	}
	if r := run("vt_bogus", `{}`); !r.Result.IsError {
		t.Errorf("bogus token: %+v", r)
	}
	// The tool never marks anything read.
	if _, unread, _ := st.ListNotifications(admin.ID, false, 0, nil); unread != 4 {
		t.Errorf("unread after listing: %d", unread)
	}
}

// unread_only of the wrong type must not silently list read ones too: over
// HTTP ?unread=yes is a 400, and update_issue refuses wrong types.
func TestQAListNotificationsUnreadOnlyWrongType(t *testing.T) {
	tmp := t.TempDir()
	st, err := db.Open(filepath.Join(tmp, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	admin, _ := st.CreateFirstAdmin("agent@velo.dev", "Agent", "secret123")
	tok, _, _ := st.CreateAPIToken(admin.ID, "all", db.TokenScope{})
	distFS, _ := web.DistFS()
	srv, _ := server.New(st, tmp, distFS)
	ts := httptest.NewServer(srv)
	defer ts.Close()
	var out bytes.Buffer
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_notifications","arguments":{"unread_only":"true"}}}` + "\n"
	if err := ServeStdio(strings.NewReader(in), &out, client.New(ts.URL, tok), false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"isError":true`) {
		t.Fatalf("unread_only \"true\" (a string) was accepted and ignored: %s", out.String())
	}
}
