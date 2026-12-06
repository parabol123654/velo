package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// #7: a user-targeted event reaches only that user's streams, and only those
// allowed to see its project.
func TestBroadcastToUser(t *testing.T) {
	hub := NewSSEHub()
	bob, done1 := hub.Subscribe("bob", nil)
	defer done1()
	bobOps, done2 := hub.Subscribe("bob", []string{"ops"})
	defer done2()
	cara, done3 := hub.Subscribe("cara", nil)
	defer done3()
	anon, done4 := hub.Subscribe("", nil)
	defer done4()

	hub.BroadcastToUser("notification.created", "bob", "dev", "n1")
	if len(bob) != 1 {
		t.Fatalf("bob's stream got %d events", len(bob))
	}
	for name, ch := range map[string]chan Event{"bob limited to ops": bobOps, "cara": cara, "no user": anon} {
		if len(ch) != 0 {
			t.Fatalf("%s got bob's event", name)
		}
	}
	hub.BroadcastToUser("notification.created", "", "dev", "n2")
	if len(anon) != 0 || len(cara) != 0 {
		t.Fatal("an event for no user reached someone")
	}
}

func TestNotificationsAPI(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/users", admin, `{"email":"bob@velo.dev","name":"Bob","password":"password123"}`)
	_, body = call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"bob@velo.dev","password":"password123"}`)
	bob := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"OPS","name":"Ops"}`)

	var bobID string
	users, _ := srv.store.ListUsers()
	for _, u := range users {
		if u.Email == "bob@velo.dev" {
			bobID = u.ID
		}
	}
	bobStream, unsub := srv.hub.Subscribe(bobID, nil)
	defer unsub()
	adminStream, unsub2 := srv.hub.Subscribe("not-bob", nil)
	defer unsub2()

	// Bob creates DEV-1 and OPS-1, so he watches both; the admin comments.
	call(t, "POST", ts.URL+"/api/issues", bob, `{"project_ref":"DEV","title":"dev thing"}`)
	call(t, "POST", ts.URL+"/api/issues", bob, `{"project_ref":"OPS","title":"ops thing"}`)
	for len(adminStream) > 0 {
		<-adminStream
	}
	call(t, "POST", ts.URL+"/api/issues/DEV-1/comments", admin, `{"body":"hi"}`)
	call(t, "POST", ts.URL+"/api/issues/OPS-1/comments", admin, `{"body":"hi"}`)

	// Bob's stream hears of it; another user's does not.
	timeout := time.After(2 * time.Second)
	for got := 0; got < 2; {
		select {
		case ev := <-bobStream:
			if ev.Type != "notification.created" {
				continue
			}
			n, ok := ev.Payload.(db.Notification)
			if !ok || n.Kind != "comment" || n.ActorName != "Admin" {
				t.Fatalf("payload: %#v", ev.Payload)
			}
			got++
		case <-timeout:
			t.Fatalf("bob got %d notification events, want 2", got)
		}
	}
	for len(adminStream) > 0 {
		if ev := <-adminStream; ev.Type == "notification.created" {
			t.Fatal("another user's stream got bob's notification")
		}
	}

	type list struct {
		Notifications []db.Notification `json:"notifications"`
		UnreadCount   int               `json:"unread_count"`
	}
	get := func(tok, query string) (int, list) {
		t.Helper()
		code, b := call(t, "GET", ts.URL+"/api/notifications"+query, tok, "")
		var l list
		_ = json.Unmarshal([]byte(b), &l)
		return code, l
	}
	if code, l := get(bob, ""); code != http.StatusOK || len(l.Notifications) != 2 || l.UnreadCount != 2 || l.Notifications[0].Identifier != "OPS-1" {
		t.Fatalf("bob's list: %d %+v", code, l)
	}
	if _, l := get(admin, ""); len(l.Notifications) != 0 || l.UnreadCount != 0 {
		t.Fatalf("admin sees bob's notifications: %+v", l)
	}
	if code, _ := get(bob, "?limit=x"); code != http.StatusBadRequest {
		t.Fatalf("bad limit: %d", code)
	}
	for q, want := range map[string]int{"?unread=1": 2, "?unread=true": 2, "?unread=0": 2, "?unread=false": 2, "?unread=": 2} {
		if code, l := get(bob, q); code != http.StatusOK || len(l.Notifications) != want {
			t.Fatalf("%s: %d %d items", q, code, len(l.Notifications))
		}
	}
	if code, _ := get(bob, "?unread=yes"); code != http.StatusBadRequest {
		t.Fatalf("unread=yes: %d, want 400", code)
	}

	// Tokens act as their user; a project-restricted one sees its projects only.
	token := func(scope string) string {
		t.Helper()
		_, b := call(t, "POST", ts.URL+"/api/tokens", bob, scope)
		var v struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal([]byte(b), &v)
		return v.Token
	}
	devOnly := token(`{"name":"dev","projects":["DEV"]}`)
	readOnly := token(`{"name":"ro","access":"read"}`)
	if _, l := get(devOnly, ""); len(l.Notifications) != 1 || l.UnreadCount != 1 || l.Notifications[0].Identifier != "DEV-1" {
		t.Fatalf("restricted token: %+v", l)
	}
	if _, l := get(readOnly, "?unread=1"); len(l.Notifications) != 2 {
		t.Fatalf("read-only token: %+v", l)
	}
	if code, _ := call(t, "POST", ts.URL+"/api/notifications/read", readOnly, `{"all":true}`); code != http.StatusForbidden {
		t.Fatalf("read-only token marked read: %d", code)
	}
	if code, b := call(t, "POST", ts.URL+"/api/notifications/read", devOnly, `{"all":true}`); code != http.StatusOK || !strings.Contains(b, `"unread_count":0`) {
		t.Fatalf("restricted mark all: %d %s", code, b)
	}
	if _, l := get(bob, "?unread=1"); len(l.Notifications) != 1 || l.Notifications[0].Identifier != "OPS-1" {
		t.Fatalf("restricted token marked outside its projects: %+v", l)
	}
	if code, _ := call(t, "POST", ts.URL+"/api/notifications/read", bob, `{}`); code != http.StatusBadRequest {
		t.Fatalf("empty mark read: %d", code)
	}
	opsID := ""
	if _, l := get(bob, "?unread=1"); len(l.Notifications) == 1 {
		opsID = l.Notifications[0].ID
	}
	if code, b := call(t, "POST", ts.URL+"/api/notifications/read", admin, `{"ids":["`+opsID+`"]}`); code != http.StatusOK || !strings.Contains(b, `"unread_count":0`) {
		t.Fatalf("admin on bob's id: %d %s", code, b)
	}
	if code, b := call(t, "POST", ts.URL+"/api/notifications/read", bob, `{"ids":["`+opsID+`"]}`); code != http.StatusOK || !strings.Contains(b, `"unread_count":0`) {
		t.Fatalf("mark one: %d %s", code, b)
	}
	if _, l := get(bob, ""); l.UnreadCount != 0 || l.Notifications[0].ReadAt == nil {
		t.Fatalf("after reading: %+v", l)
	}

	// Watch and unwatch; the detail view says whether you watch.
	watching := func(tok, ref string) bool {
		t.Helper()
		_, b := call(t, "GET", ts.URL+"/api/issues/"+ref+"?detail=1", tok, "")
		var v struct {
			Watching *bool `json:"watching"`
		}
		_ = json.Unmarshal([]byte(b), &v)
		if v.Watching == nil {
			t.Fatalf("detail has no watching: %s", b)
		}
		return *v.Watching
	}
	if !watching(bob, "DEV-1") {
		t.Fatal("bob created DEV-1 and must watch it")
	}
	if code, b := call(t, "DELETE", ts.URL+"/api/issues/DEV-1/watch", bob, ""); code != http.StatusOK || !strings.Contains(b, `"watching":false`) {
		t.Fatalf("unwatch: %d %s", code, b)
	}
	if watching(bob, "DEV-1") {
		t.Fatal("still watching after unwatch")
	}
	if code, b := call(t, "PUT", ts.URL+"/api/issues/DEV-1/watch", bob, ""); code != http.StatusOK || !strings.Contains(b, `"watching":true`) {
		t.Fatalf("watch: %d %s", code, b)
	}
	if code, _ := call(t, "PUT", ts.URL+"/api/issues/DEV-99/watch", bob, ""); code != http.StatusNotFound {
		t.Fatalf("watch a missing issue: %d", code)
	}
	if code, _ := call(t, "PUT", ts.URL+"/api/issues/OPS-1/watch", devOnly, ""); code != http.StatusForbidden {
		t.Fatalf("restricted token watched outside its projects: %d", code)
	}
	if code, _ := call(t, "PUT", ts.URL+"/api/issues/DEV-1/watch", readOnly, ""); code != http.StatusForbidden {
		t.Fatalf("read-only token watched: %d", code)
	}
	if code, _ := call(t, "GET", ts.URL+"/api/notifications", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("anonymous list: %d", code)
	}
}
