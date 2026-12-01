package server

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA: the web drawer now ticks boxes through POST /api/issues/{ref}/checklist.
// Permissions, SSE and a tick racing description edits on that route.
func TestChecklistRouteQA(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"OPS","name":"Ops"}`)
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"d","description":"- [ ] a\n- [ ] b"}`)
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"OPS","title":"o","description":"- [ ] secret"}`)
	users, _ := srv.store.ListUsers()
	devTok, _, _ := srv.store.CreateAPIToken(users[0].ID, "agent", db.TokenScope{Projects: []string{"DEV"}})
	readTok, _, _ := srv.store.CreateAPIToken(users[0].ID, "reader", db.TokenScope{Access: "read"})

	expect := func(name, path, tok, body string, want int) {
		t.Helper()
		if code, b := call(t, "POST", ts.URL+path, tok, body); code != want {
			t.Fatalf("%s: %d, want %d (%s)", name, code, want, b)
		}
	}
	expect("no login", "/api/issues/DEV-1/checklist", "", `{"item":"a"}`, 401)
	expect("read-only token", "/api/issues/DEV-1/checklist", readTok, `{"item":"a"}`, 403)
	expect("other project token", "/api/issues/OPS-1/checklist", devTok, `{"item":"secret"}`, 403)
	expect("unknown issue", "/api/issues/DEV-99/checklist", admin, `{"item":"a"}`, 404)
	expect("index 0 and no text", "/api/issues/DEV-1/checklist", admin, `{"index":0,"checked":true}`, 400)
	expect("negative index", "/api/issues/DEV-1/checklist", admin, `{"index":-1,"checked":true}`, 400)
	expect("index too large", "/api/issues/DEV-1/checklist", admin, `{"index":3}`, 400)
	expect("wrong type", "/api/issues/DEV-1/checklist", admin, `{"index":"1"}`, 400)
	if iss, _ := srv.store.GetIssue("OPS-1"); iss.Description != "- [ ] secret" {
		t.Fatalf("OPS-1 changed through a DEV token: %q", iss.Description)
	}

	// SSE: a DEV-only stream gets the DEV tick and not an OPS tick.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+devTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	rd := bufio.NewReader(resp.Body)
	rd.ReadString('\n')
	expect("ops tick", "/api/issues/OPS-1/checklist", admin, `{"item":"secret"}`, 200)
	expect("dev tick", "/api/issues/DEV-1/checklist", admin, `{"item":"b"}`, 200)
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatalf("stream ended before the DEV event: %v", err)
		}
		if strings.Contains(line, "OPS-1") || strings.Contains(line, "secret") {
			t.Fatalf("restricted stream got an OPS event: %s", line)
		}
		if strings.Contains(line, "issue.updated") && strings.Contains(line, `[x] b`) {
			break
		}
	}
}

// QA: ticks racing description PATCHes (the bug the change fixes): every tick
// and the appended text must survive, whatever the order.
func TestChecklistTickRacesDescriptionEditQA(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	var items []string
	for i := 0; i < 8; i++ {
		items = append(items, fmt.Sprintf("- [ ] item %d", i))
	}
	desc := strings.Join(items, "\n")
	call(t, "POST", ts.URL+"/api/issues", admin, fmt.Sprintf(`{"project_ref":"DEV","title":"d","description":%q}`, desc))

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if code, b := call(t, "POST", ts.URL+"/api/issues/DEV-1/checklist", admin, fmt.Sprintf(`{"item":"item %d"}`, i)); code != 200 {
				t.Errorf("tick %d: %d %s", i, code, b)
			}
		}(i)
	}
	wg.Wait()
	iss, _ := srv.store.GetIssue("DEV-1")
	if strings.Contains(iss.Description, "[ ]") {
		t.Fatalf("a concurrent tick was lost: %q", iss.Description)
	}
}

// The web UI sends index and expect: a description changed meanwhile is a 400
// saying what is there now, never another item ticked.
func TestChecklistExpectRoute(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"d","description":"- [ ] deploy docs\n- [ ] b"}`)

	if code, b := call(t, "POST", ts.URL+"/api/issues/DEV-1/checklist", admin, `{"index":1,"expect":"deploy","checked":true}`); code != 400 || !strings.Contains(b, `deploy docs`) {
		t.Fatalf("stale expect: %d %s", code, b)
	}
	if code, b := call(t, "POST", ts.URL+"/api/issues/DEV-1/checklist", admin, `{"expect":"b","checked":true}`); code != 400 {
		t.Fatalf("expect without index: %d %s", code, b)
	}
	if iss, _ := srv.store.GetIssue("DEV-1"); iss.Description != "- [ ] deploy docs\n- [ ] b" {
		t.Fatalf("a refused tick changed the description: %q", iss.Description)
	}
	if code, b := call(t, "POST", ts.URL+"/api/issues/DEV-1/checklist", admin, `{"index":2,"expect":"B","checked":true}`); code != 200 || !strings.Contains(b, `[x] b`) {
		t.Fatalf("matching expect: %d %s", code, b)
	}
}
