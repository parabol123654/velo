package server

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

func qaHTTPActiveAdmins(t *testing.T, srv *Server) int {
	t.Helper()
	users, err := srv.store.ListUsers()
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, u := range users {
		if u.Role == "admin" && u.DisabledAt == nil {
			n++
		}
	}
	return n
}

// Admins attacking each other through PATCH and DELETE /api/users/{id} at the
// same time: the workspace always keeps an active admin, and every refused
// request is a 4xx (400 guard, 401 session revoked, 403 demoted, 404 gone),
// never a 500.
func TestQAHTTPConcurrentAdminRemoval(t *testing.T) {
	ts, srv := newTestServer(t)
	if _, err := srv.store.CreateFirstAdmin("root@velo.dev", "Root", "password123"); err != nil {
		t.Fatal(err)
	}
	reqs := []struct{ method, body string }{
		{"PATCH", `{"role":"member"}`},
		{"PATCH", `{"disabled":true}`},
		{"DELETE", ""},
		{"PATCH", `{"role":"member","disabled":true}`},
	}
	seen := map[int]int{}
	for round := 0; round < 32; round++ {
		// Only this round's three users are admins.
		users, _ := srv.store.ListUsers()
		ids := make([]string, 3)
		sess := make([]string, 3)
		for i := range ids {
			u, err := srv.store.CreateUserDirect(fmt.Sprintf("r%d-%d@velo.dev", round, i), "U", "password123", "admin")
			if err != nil {
				t.Fatal(err)
			}
			ids[i] = u.ID
			if sess[i], _, err = srv.store.CreateSession(u.ID, time.Hour); err != nil {
				t.Fatal(err)
			}
		}
		member := "member"
		for _, u := range users {
			if u.Role == "admin" {
				if _, err := srv.store.UpdateUser(ids[0], u.ID, db.UpdateUserInput{Role: &member}); err != nil {
					t.Fatal(err)
				}
			}
		}
		codes := make([]int, 3)
		bodies := make([]string, 3)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < 3; i++ {
			r := reqs[(round+i*(round/4+1))%4]
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				codes[i], bodies[i] = call(t, r.method, ts.URL+"/api/users/"+ids[(i+1)%3], sess[i], r.body)
			}(i)
		}
		close(start)
		wg.Wait()
		ok := 0
		for i, c := range codes {
			seen[c]++
			switch c {
			case http.StatusOK:
				ok++
			case http.StatusBadRequest:
				if !strings.Contains(bodies[i], "last active admin") {
					t.Fatalf("round %d: 400 with %s", round, bodies[i])
				}
			case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			default:
				t.Fatalf("round %d: request %d got %d %s", round, i, c, bodies[i])
			}
		}
		if n := qaHTTPActiveAdmins(t, srv); n == 0 {
			t.Fatalf("round %d: no active admin left (codes %v)", round, codes)
		}
		if ok > 2 {
			t.Fatalf("round %d: all three removals succeeded", round)
		}
	}
	t.Logf("status codes seen: %v", seen)
}

// 409 for deleting a user with history, also when the target is an admin and
// another admin remains; the user stays and still logs in.
func TestQAHTTPDeleteAdminWithHistoryConflict(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	b, err := srv.store.CreateUserDirect("b@velo.dev", "B", "password123", "admin")
	if err != nil {
		t.Fatal(err)
	}
	p, err := srv.store.CreateProject("QA", "QA", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.CreateIssue(b.ID, db.CreateIssueInput{ProjectRef: p.Key, Title: "x"}); err != nil {
		t.Fatal(err)
	}
	if code, b := call(t, "DELETE", ts.URL+"/api/users/"+b.ID, admin, ""); code != http.StatusConflict {
		t.Fatalf("delete admin with history: %d %s", code, b)
	}
	if code, _ := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"b@velo.dev","password":"password123"}`); code != http.StatusOK {
		t.Fatalf("B login after rejected delete: %d", code)
	}
	// Disabling the admin with history works (another admin remains).
	if code, body := call(t, "PATCH", ts.URL+"/api/users/"+b.ID, admin, `{"disabled":true}`); code != http.StatusOK {
		t.Fatalf("disable admin with history: %d %s", code, body)
	}
	// Self changes are 400.
	var me struct{ ID string }
	users, _ := srv.store.ListUsers()
	for _, u := range users {
		if u.Email == "admin@velo.dev" {
			me.ID = u.ID
		}
	}
	if code, _ := call(t, "PATCH", ts.URL+"/api/users/"+me.ID, admin, `{"role":"member"}`); code != http.StatusBadRequest {
		t.Fatalf("self demote: %d", code)
	}
	if code, _ := call(t, "DELETE", ts.URL+"/api/users/"+me.ID, admin, ""); code != http.StatusBadRequest {
		t.Fatalf("self delete: %d", code)
	}
	// Invalid role, bad JSON, unknown user.
	if code, _ := call(t, "PATCH", ts.URL+"/api/users/"+b.ID, admin, `{"role":"owner"}`); code != http.StatusBadRequest {
		t.Fatalf("bad role: %d", code)
	}
	if code, _ := call(t, "PATCH", ts.URL+"/api/users/"+b.ID, admin, `{"disabled":"yes"}`); code != http.StatusBadRequest {
		t.Fatalf("wrong type: %d", code)
	}
	if code, _ := call(t, "PATCH", ts.URL+"/api/users/nope", admin, `{"disabled":true}`); code != http.StatusNotFound {
		t.Fatalf("unknown user: %d", code)
	}
	if code, _ := call(t, "DELETE", ts.URL+"/api/users/nope", admin, ""); code != http.StatusNotFound {
		t.Fatalf("unknown user delete: %d", code)
	}
	// No login: 401.
	if code, _ := call(t, "DELETE", ts.URL+"/api/users/"+b.ID, "", ""); code != http.StatusUnauthorized {
		t.Fatalf("no login: %d", code)
	}
}

// A disabled admin loses its session and its SSE stream; an admin demoted to
// member keeps both but gets 403 on admin endpoints. The surviving admin sees
// user.updated.
func TestQAHTTPDisabledAdminSessionsAndStreams(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	b, err := srv.store.CreateUserDirect("b@velo.dev", "B", "password123", "admin")
	if err != nil {
		t.Fatal(err)
	}
	bSess, _, err := srv.store.CreateSession(b.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	c, err := srv.store.CreateUserDirect("c@velo.dev", "C", "password123", "admin")
	if err != nil {
		t.Fatal(err)
	}
	cSess, _, err := srv.store.CreateSession(c.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	open := func(tok string) (*bufio.Reader, context.Context, func()) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("SSE connect: %v", err)
		}
		rd := bufio.NewReader(resp.Body)
		if line, _ := rd.ReadString('\n'); !strings.Contains(line, "connected") {
			t.Fatalf("first SSE line = %q", line)
		}
		return rd, ctx, func() { cancel(); resp.Body.Close() }
	}
	bRd, bCtx, bClose := open(bSess)
	defer bClose()
	adminRd, _, adminClose := open(admin)
	defer adminClose()

	if code, body := call(t, "PATCH", ts.URL+"/api/users/"+b.ID, admin, `{"disabled":true}`); code != http.StatusOK {
		t.Fatalf("disable B: %d %s", code, body)
	}
	if _, err := io.ReadAll(bRd); err != nil || bCtx.Err() != nil {
		t.Fatalf("B's stream not closed: %v %v", err, bCtx.Err())
	}
	if code, _ := call(t, "GET", ts.URL+"/api/projects", bSess, ""); code != http.StatusUnauthorized {
		t.Fatalf("disabled admin session still works: %d", code)
	}
	// Admin's stream receives user.updated for B.
	deadline := time.Now().Add(3 * time.Second)
	got := false
	for time.Now().Before(deadline) && !got {
		line, err := adminRd.ReadString('\n')
		if err != nil {
			break
		}
		got = strings.Contains(line, "user.updated") || (strings.Contains(line, b.ID) && strings.Contains(line, "disabled_at"))
	}
	if !got {
		t.Fatal("admin did not receive user.updated for the disabled admin")
	}

	// Demote C: session keeps working, admin endpoint now 403.
	if code, body := call(t, "PATCH", ts.URL+"/api/users/"+c.ID, admin, `{"role":"member"}`); code != http.StatusOK {
		t.Fatalf("demote C: %d %s", code, body)
	}
	if code, _ := call(t, "GET", ts.URL+"/api/projects", cSess, ""); code != http.StatusOK {
		t.Fatalf("demoted session: %d", code)
	}
	if code, _ := call(t, "PATCH", ts.URL+"/api/users/"+b.ID, cSess, `{"disabled":false}`); code != http.StatusForbidden {
		t.Fatalf("demoted admin calling admin endpoint: %d", code)
	}
	if n := qaHTTPActiveAdmins(t, srv); n != 1 {
		t.Fatalf("active admins = %d, want 1", n)
	}
}
