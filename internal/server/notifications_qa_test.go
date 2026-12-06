package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

type qaInboxEnv struct {
	url                 string
	srv                 *Server
	admin, bob, cara    string // sessions
	adminID, bobID, cID string
}

func newQAInboxEnv(t *testing.T) qaInboxEnv {
	t.Helper()
	ts, srv := newTestServer(t)
	e := qaInboxEnv{url: ts.URL, srv: srv}
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	e.admin = sessionOf(t, body)
	for _, n := range []string{"bob", "cara"} {
		call(t, "POST", ts.URL+"/api/users", e.admin, `{"email":"`+n+`@velo.dev","name":"`+n+`","password":"password123"}`)
		_, body = call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"`+n+`@velo.dev","password":"password123"}`)
		if n == "bob" {
			e.bob = sessionOf(t, body)
		} else {
			e.cara = sessionOf(t, body)
		}
	}
	users, _ := srv.store.ListUsers()
	for _, u := range users {
		switch u.Email {
		case "admin@velo.dev":
			e.adminID = u.ID
		case "bob@velo.dev":
			e.bobID = u.ID
		case "cara@velo.dev":
			e.cID = u.ID
		}
	}
	for _, p := range []string{`{"key":"DEV","name":"Dev"}`, `{"key":"OPS","name":"Ops"}`} {
		if code, b := call(t, "POST", ts.URL+"/api/projects", e.admin, p); code != http.StatusCreated && code != http.StatusOK {
			t.Fatalf("project: %d %s", code, b)
		}
	}
	return e
}

func (e qaInboxEnv) token(t *testing.T, userID string, scope db.TokenScope) string {
	t.Helper()
	tok, _, err := e.srv.store.CreateAPIToken(userID, "qa", scope)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// qaInboxStream opens GET /api/events and returns a function that collects the
// data lines up to the next qa.sentinel event.
func qaInboxStream(t *testing.T, ctx context.Context, url, bearer string) func() []string {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, "GET", url+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events: %d", resp.StatusCode)
	}
	t.Cleanup(func() { resp.Body.Close() })
	rd := bufio.NewReader(resp.Body)
	if line, _ := rd.ReadString('\n'); !strings.Contains(line, "connected") {
		t.Fatalf("first line: %q", line)
	}
	return func() []string {
		t.Helper()
		var out []string
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				t.Fatalf("stream ended early; got %v", out)
			}
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			if strings.Contains(line, `"qa.sentinel"`) {
				return out
			}
			out = append(out, strings.TrimSpace(strings.TrimPrefix(line, "data: ")))
		}
	}
}

func qaNotes(lines []string) []db.Notification {
	var out []db.Notification
	for _, l := range lines {
		var ev struct {
			Type    string          `json:"type"`
			Payload db.Notification `json:"payload"`
		}
		if json.Unmarshal([]byte(l), &ev) == nil && ev.Type == "notification.created" {
			out = append(out, ev.Payload)
		}
	}
	return out
}

func qaInboxList(t *testing.T, url, bearer, query string) (int, db.NotificationList) {
	t.Helper()
	code, b := call(t, "GET", url+"/api/notifications"+query, bearer, "")
	var l db.NotificationList
	_ = json.Unmarshal([]byte(b), &l)
	return code, l
}

// notification.created over real SSE streams: only the recipient's streams,
// and of those only the ones allowed to see the issue's project; read-only
// tokens still hear; other users and streams of other projects do not.
func TestQANotificationSSEScope(t *testing.T) {
	e := newQAInboxEnv(t)
	call(t, "POST", e.url+"/api/issues", e.bob, `{"project_ref":"DEV","title":"dev secret title"}`)
	call(t, "POST", e.url+"/api/issues", e.bob, `{"project_ref":"OPS","title":"ops secret title"}`)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	streams := map[string]func() []string{
		"bob session":       qaInboxStream(t, ctx, e.url, e.bob),
		"bob DEV token":     qaInboxStream(t, ctx, e.url, e.token(t, e.bobID, db.TokenScope{Projects: []string{"DEV"}})),
		"bob OPS ro":        qaInboxStream(t, ctx, e.url, e.token(t, e.bobID, db.TokenScope{Projects: []string{"OPS"}, Access: "read"})),
		"cara session":      qaInboxStream(t, ctx, e.url, e.cara),
		"cara all token":    qaInboxStream(t, ctx, e.url, e.token(t, e.cID, db.TokenScope{})),
		"admin (the actor)": qaInboxStream(t, ctx, e.url, e.admin),
	}
	call(t, "POST", e.url+"/api/issues/OPS-1/comments", e.admin, `{"body":"x"}`)
	call(t, "POST", e.url+"/api/issues/DEV-1/comments", e.admin, `{"body":"y"}`)
	e.srv.hub.Broadcast("qa.sentinel", "", "end")

	want := map[string][]string{
		"bob session":       {"OPS-1", "DEV-1"},
		"bob DEV token":     {"DEV-1"},
		"bob OPS ro":        {"OPS-1"},
		"cara session":      nil,
		"cara all token":    nil,
		"admin (the actor)": nil,
	}
	for name, read := range streams {
		lines := read()
		var got []string
		for _, n := range qaNotes(lines) {
			if n.UserID != e.bobID {
				t.Errorf("%s: notification for %s", name, n.UserID)
			}
			got = append(got, n.Identifier)
		}
		if fmt.Sprint(got) != fmt.Sprint(want[name]) {
			t.Errorf("%s: got notifications %v, want %v", name, got, want[name])
		}
		if name == "bob DEV token" {
			for _, l := range lines {
				if strings.Contains(l, "ops secret title") {
					t.Errorf("DEV token saw an OPS title: %s", l)
				}
			}
		}
	}
}

// A failed write sends no notification event and stores none.
func TestQANotificationFailedWritesSendNothing(t *testing.T) {
	e := newQAInboxEnv(t)
	call(t, "POST", e.url+"/api/issues", e.bob, `{"project_ref":"DEV","title":"x"}`)
	call(t, "POST", e.url+"/api/issues", e.cara, `{"project_ref":"DEV","title":"blocker"}`)
	if code, b := call(t, "POST", e.url+"/api/issues/DEV-2/links", e.admin, `{"target":"DEV-1","kind":"blocks"}`); code >= 400 {
		t.Fatalf("link: %d %s", code, b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	read := qaInboxStream(t, ctx, e.url, e.bob)

	for _, c := range []struct{ method, path, body string }{
		{"PATCH", "/api/issues/DEV-1", `{"state_id":"no such state"}`},
		{"PATCH", "/api/issues/DEV-1", `{"assignee_id":"ghost"}`},
		{"PATCH", "/api/issues/DEV-1", `{"priority":9,"state_id":"Done"}`},
		{"PATCH", "/api/issues/DEV-1", `{"state_id":"Done","assignee_id":"ghost"}`},
		{"POST", "/api/issues/DEV-1/comments", `{"body":"   "}`},
		{"POST", "/api/issues/DEV-1/comments", `{"body":123}`},
		{"POST", "/api/issues/DEV-99/comments", `{"body":"hi"}`},
		{"POST", "/api/issues/DEV-1/claim", ``}, // blocked by DEV-2
	} {
		if code, b := call(t, c.method, e.url+c.path, e.admin, c.body); code < 400 {
			t.Fatalf("%s %s %s: %d %s", c.method, c.path, c.body, code, b)
		}
	}
	e.srv.hub.Broadcast("qa.sentinel", "", "end")
	if got := qaNotes(read()); len(got) != 0 {
		t.Fatalf("failed writes sent %d notification events: %+v", len(got), got)
	}
	if _, l := qaInboxList(t, e.url, e.bob, ""); len(l.Notifications) != 0 {
		t.Fatalf("failed writes stored notifications: %+v", l.Notifications)
	}
}

// Concurrent comments and patches over HTTP: the SSE events each user gets
// match their inbox exactly, with no duplicates.
func TestQANotificationConcurrentSSEMatchesDB(t *testing.T) {
	e := newQAInboxEnv(t)
	call(t, "POST", e.url+"/api/issues", e.admin, `{"project_ref":"DEV","title":"busy"}`)
	for _, s := range []string{e.bob, e.cara} {
		if code, _ := call(t, "PUT", e.url+"/api/issues/DEV-1/watch", s, ""); code != http.StatusOK {
			t.Fatalf("watch: %d", code)
		}
	}
	chans := map[string]chan Event{}
	for _, uid := range []string{e.adminID, e.bobID, e.cID} {
		ch, unsub := e.srv.hub.Subscribe(uid, nil)
		defer unsub()
		chans[uid] = ch
	}

	var work sync.WaitGroup
	sessions := []string{e.admin, e.bob, e.cara}
	for i := 0; i < 30; i++ {
		work.Add(1)
		go func(i int) {
			defer work.Done()
			s := sessions[i%3]
			switch i % 3 {
			case 0:
				call(t, "POST", e.url+"/api/issues/DEV-1/comments", s, fmt.Sprintf(`{"body":"c%d"}`, i))
			case 1:
				st := []string{"Todo", "In Progress", "Done"}[i%3]
				call(t, "PATCH", e.url+"/api/issues/DEV-1", s, fmt.Sprintf(`{"state_id":%q}`, st))
			case 2:
				who := []string{e.adminID, e.bobID, e.cID, ""}[i%4]
				call(t, "PATCH", e.url+"/api/issues/DEV-1", s, fmt.Sprintf(`{"assignee_id":%q}`, who))
			}
		}(i)
	}
	work.Wait()
	// Every write has returned, and announce sends synchronously before the
	// handler answers, so every event is already buffered.
	for uid, ch := range chans {
		seen := map[string]int{}
		for len(ch) > 0 {
			ev, open := <-ch
			if !open {
				t.Fatalf("stream of %s was closed (overflow?)", uid)
			}
			if ev.Type == "notification.created" {
				n := ev.Payload.(db.Notification)
				if n.UserID != uid {
					t.Errorf("stream of %s got a notification for %s", uid, n.UserID)
				}
				seen[n.ID]++
			}
		}
		ns, _, err := e.srv.store.ListNotifications(uid, false, 200, nil)
		if err != nil {
			t.Fatal(err)
		}
		if uid == e.bobID && len(ns) == 0 {
			t.Fatal("bob got no notifications: the test did nothing")
		}
		if len(seen) != len(ns) {
			t.Errorf("user %s: stream %d, inbox %d", uid, len(seen), len(ns))
		}
		for _, n := range ns {
			if seen[n.ID] != 1 {
				t.Errorf("user %s: notification %s sent %d times", uid, n.ID, seen[n.ID])
			}
		}
	}
}

// HTTP input checks and permissions of the notification and watch routes.
func TestQANotificationHTTPInputsAndAuth(t *testing.T) {
	e := newQAInboxEnv(t)
	call(t, "POST", e.url+"/api/issues", e.bob, `{"project_ref":"DEV","title":"d"}`)
	call(t, "POST", e.url+"/api/issues", e.bob, `{"project_ref":"OPS","title":"o"}`)
	for i := 0; i < 3; i++ {
		call(t, "POST", e.url+"/api/issues/DEV-1/comments", e.admin, `{"body":"x"}`)
	}

	for q, want := range map[string]int{
		"?limit=0": 400, "?limit=-1": 400, "?limit=1e3": 400, "?limit=2.5": 400, "?limit=99999999999999999999": 400,
		"?limit=1": 200, "?limit=500": 200, "?unread=TRUE": 200, "?unread=2": 400, "?unread=on": 400,
	} {
		if code, _ := qaInboxList(t, e.url, e.bob, q); code != want {
			t.Errorf("GET %s: %d, want %d", q, code, want)
		}
	}
	if _, l := qaInboxList(t, e.url, e.bob, "?limit=1"); len(l.Notifications) != 1 || l.UnreadCount != 3 {
		t.Errorf("limit=1: %d items, unread %d (unread counts all)", len(l.Notifications), l.UnreadCount)
	}
	if code, b := call(t, "GET", e.url+"/api/notifications", e.cara, ""); code != 200 || !strings.Contains(b, `"notifications":[]`) {
		t.Errorf("empty inbox must be [] not null: %d %s", code, b)
	}

	read := func(bearer, body string) (int, string) {
		return call(t, "POST", e.url+"/api/notifications/read", bearer, body)
	}
	many := make([]string, 1001)
	for i := range many {
		many[i] = fmt.Sprintf("x%d", i)
	}
	manyJSON, _ := json.Marshal(map[string]any{"ids": many})
	for body, want := range map[string]int{
		``: 400, `{}`: 400, `{"ids":[]}`: 400, `{"all":false}`: 400, `{"ids":"abc"}`: 400, `{"all":"yes"}`: 400,
		`{"ids":[1,2]}`: 400, `{"all":true} {"all":true}`: 400, `null`: 400, string(manyJSON): 400,
		`{"ids":["nope"]}`: 200,
	} {
		if code, b := read(e.bob, body); code != want {
			t.Errorf("POST read %.40q: %d %s, want %d", body, code, b, want)
		}
	}
	if _, l := qaInboxList(t, e.url, e.bob, ""); l.UnreadCount != 3 {
		t.Errorf("bad requests marked something read: unread %d", l.UnreadCount)
	}

	// No login.
	for _, c := range [][2]string{{"GET", "/api/notifications"}, {"POST", "/api/notifications/read"}, {"PUT", "/api/issues/DEV-1/watch"}, {"DELETE", "/api/issues/DEV-1/watch"}} {
		if code, _ := call(t, c[0], e.url+c[1], "", `{"all":true}`); code != http.StatusUnauthorized {
			t.Errorf("%s %s without login: %d", c[0], c[1], code)
		}
		if code, _ := call(t, c[0], e.url+c[1], "vt_bogus", `{"all":true}`); code != http.StatusUnauthorized {
			t.Errorf("%s %s with a bogus token: %d", c[0], c[1], code)
		}
	}
	// Read-only token: GET only.
	ro := e.token(t, e.bobID, db.TokenScope{Access: "read"})
	if code, _ := qaInboxList(t, e.url, ro, ""); code != 200 {
		t.Errorf("read-only GET: %d", code)
	}
	for _, m := range []string{"PUT", "DELETE"} {
		if code, _ := call(t, m, e.url+"/api/issues/DEV-1/watch", ro, ""); code != http.StatusForbidden {
			t.Errorf("read-only %s watch: %d", m, code)
		}
	}
	// Token restricted to OPS: DEV issue watch refused; unwatch too.
	opsTok := e.token(t, e.bobID, db.TokenScope{Projects: []string{"OPS"}})
	for _, m := range []string{"PUT", "DELETE"} {
		if code, _ := call(t, m, e.url+"/api/issues/DEV-1/watch", opsTok, ""); code != http.StatusForbidden {
			t.Errorf("OPS token %s watch on DEV-1: %d", m, code)
		}
	}
	// It may not mark DEV notifications read by id.
	_, l := qaInboxList(t, e.url, e.bob, "")
	if code, b := read(opsTok, `{"ids":["`+l.Notifications[0].ID+`"]}`); code != 200 || !strings.Contains(b, `"unread_count":0`) {
		t.Errorf("OPS token marking a DEV id: %d %s", code, b)
	}
	if _, l := qaInboxList(t, e.url, e.bob, ""); l.UnreadCount != 3 {
		t.Errorf("OPS token marked a DEV notification read: unread %d", l.UnreadCount)
	}
	// The detail's watching flag is per caller.
	code, b := call(t, "GET", e.url+"/api/issues/DEV-1?detail=1", e.cara, "")
	if code != 200 || !strings.Contains(b, `"watching":false`) {
		t.Errorf("cara's detail: %d %.200s", code, b)
	}
	// Watch by internal ID works too; unwatch twice is fine.
	iss, _ := e.srv.store.GetIssue("DEV-1")
	if code, _ := call(t, "PUT", e.url+"/api/issues/"+iss.ID+"/watch", e.cara, ""); code != 200 {
		t.Errorf("watch by id: %d", code)
	}
	for i := 0; i < 2; i++ {
		if code, _ := call(t, "DELETE", e.url+"/api/issues/DEV-1/watch", e.cara, ""); code != 200 {
			t.Errorf("unwatch #%d: %d", i, code)
		}
	}
	if code, _ := call(t, "DELETE", e.url+"/api/issues/DEV-404/watch", e.cara, ""); code != http.StatusNotFound {
		t.Errorf("unwatch a missing issue: %d", code)
	}

	// A disabled user's session and tokens stop working for the inbox.
	tok := e.token(t, e.cID, db.TokenScope{})
	call(t, "PATCH", e.url+"/api/users/"+e.cID, e.admin, `{"disabled":true}`)
	for _, cred := range []string{e.cara, tok} {
		if code, _ := qaInboxList(t, e.url, cred, ""); code != http.StatusUnauthorized {
			t.Errorf("disabled user listed the inbox: %d", code)
		}
	}
}

// Comments made through an API token (the Via store copy) still announce.
func TestQANotificationViaTokenAnnounces(t *testing.T) {
	e := newQAInboxEnv(t)
	call(t, "POST", e.url+"/api/issues", e.bob, `{"project_ref":"DEV","title":"d"}`)
	ch, unsub := e.srv.hub.Subscribe(e.bobID, nil)
	defer unsub()
	tok := e.token(t, e.adminID, db.TokenScope{Projects: []string{"DEV"}})
	if code, b := call(t, "POST", e.url+"/api/issues/DEV-1/comments", tok, `{"body":"via token"}`); code != http.StatusCreated && code != 200 {
		t.Fatalf("comment: %d %s", code, b)
	}
	if code, b := call(t, "PATCH", e.url+"/api/issues/DEV-1", tok, `{"state_id":"Done"}`); code != 200 {
		t.Fatalf("patch: %d %s", code, b)
	}
	if code, _ := call(t, "POST", e.url+"/api/issues/DEV-1/claim", tok, ``); code != http.StatusConflict {
		t.Fatalf("claim of a done issue: %d", code)
	}
	var kinds []string
	for len(ch) > 0 {
		if ev := <-ch; ev.Type == "notification.created" {
			kinds = append(kinds, ev.Payload.(db.Notification).Kind)
		}
	}
	if fmt.Sprint(kinds) != "[comment state]" {
		t.Fatalf("bob's events through a token: %v", kinds)
	}
}

// Deleting an issue removes its notifications from the inbox and the count.
func TestQANotificationIssueDeletedHTTP(t *testing.T) {
	e := newQAInboxEnv(t)
	call(t, "POST", e.url+"/api/issues", e.bob, `{"project_ref":"DEV","title":"a"}`)
	call(t, "POST", e.url+"/api/issues", e.bob, `{"project_ref":"DEV","title":"b"}`)
	call(t, "POST", e.url+"/api/issues/DEV-1/comments", e.admin, `{"body":"x"}`)
	call(t, "POST", e.url+"/api/issues/DEV-2/comments", e.admin, `{"body":"x"}`)
	if code, b := call(t, "DELETE", e.url+"/api/issues/DEV-1", e.admin, ""); code >= 300 {
		t.Fatalf("delete: %d %s", code, b)
	}
	_, l := qaInboxList(t, e.url, e.bob, "")
	if l.UnreadCount != 1 || len(l.Notifications) != 1 || l.Notifications[0].Identifier != "DEV-2" {
		t.Fatalf("after delete: %+v", l)
	}
}
