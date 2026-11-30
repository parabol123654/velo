package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/web"
)

// qaCommentServer is newTestServer plus a second connection to the same
// database file, used to add failure triggers behind the store's back.
func qaCommentServer(t *testing.T) (*httptest.Server, *Server, *sql.DB) {
	t.Helper()
	tmp := t.TempDir()
	path := filepath.Join(tmp, "velo.db")
	st, err := db.Open(path)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(st, tmp, distFS)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	return ts, srv, raw
}

func qaDrain(ch chan Event) []Event {
	var out []Event
	for {
		select {
		case ev := <-ch:
			out = append(out, ev)
		default:
			return out
		}
	}
}

// A comment that fails part way answers 500, sends no SSE event and saves
// nothing; the retry gives exactly one comment and one comment.created event.
func TestQAFailedHTTPCommentNoEventRetryOnce(t *testing.T) {
	ts, srv, raw := qaCommentServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	if c, b := call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"x"}`); c != http.StatusCreated {
		t.Fatalf("create issue: %d %s", c, b)
	}

	ch, done := srv.hub.Subscribe("", nil)
	defer done()

	if _, err := raw.Exec(`CREATE TRIGGER qa_fail BEFORE UPDATE OF updated_at ON issues BEGIN SELECT RAISE(ABORT, 'touch failed'); END`); err != nil {
		t.Fatal(err)
	}
	if c, b := call(t, "POST", ts.URL+"/api/issues/DEV-1/comments", admin, `{"body":"hello"}`); c != http.StatusInternalServerError {
		t.Fatalf("failing comment: %d %s, want 500", c, b)
	}
	if evs := qaDrain(ch); len(evs) != 0 {
		t.Fatalf("failed comment sent events: %+v", evs)
	}
	_, b := call(t, "GET", ts.URL+"/api/issues/DEV-1/comments", admin, "")
	var list []db.Comment
	if err := json.Unmarshal([]byte(b), &list); err != nil {
		t.Fatalf("list: %v %s", err, b)
	}
	if len(list) != 0 {
		t.Fatalf("failed comment saved: %s", b)
	}

	if _, err := raw.Exec(`DROP TRIGGER qa_fail`); err != nil {
		t.Fatal(err)
	}
	if c, b := call(t, "POST", ts.URL+"/api/issues/DEV-1/comments", admin, `{"body":"hello"}`); c != http.StatusCreated {
		t.Fatalf("retry: %d %s", c, b)
	}
	_, b = call(t, "GET", ts.URL+"/api/issues/DEV-1/comments", admin, "")
	list = nil
	_ = json.Unmarshal([]byte(b), &list)
	if len(list) != 1 {
		t.Fatalf("after retry %d comments, want 1: %s", len(list), b)
	}
	n := 0
	for _, ev := range qaDrain(ch) {
		if ev.Type == "comment.created" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d comment.created events, want 1", n)
	}

	// A failed edit: 500, no event, old body kept.
	if _, err := raw.Exec(`CREATE TRIGGER qa_fail BEFORE UPDATE ON comments BEGIN SELECT RAISE(ABORT, 'edit failed'); END`); err != nil {
		t.Fatal(err)
	}
	if c, b := call(t, "PATCH", ts.URL+"/api/comments/"+list[0].ID, admin, `{"body":"changed"}`); c != http.StatusInternalServerError {
		t.Fatalf("failing edit: %d %s, want 500", c, b)
	}
	if evs := qaDrain(ch); len(evs) != 0 {
		t.Fatalf("failed edit sent events: %+v", evs)
	}
}

// Parallel HTTP comments on one issue all succeed and are all saved.
func TestQAConcurrentHTTPComments(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"x"}`)

	const n = 25
	var wg sync.WaitGroup
	codes := make(chan string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c, b := call(t, "POST", ts.URL+"/api/issues/DEV-1/comments", admin, fmt.Sprintf(`{"body":"c%d"}`, i))
			if c != http.StatusCreated {
				codes <- fmt.Sprintf("%d %s", c, b)
			}
		}(i)
	}
	wg.Wait()
	close(codes)
	for c := range codes {
		t.Errorf("parallel comment failed: %s", c)
	}
	_, b := call(t, "GET", ts.URL+"/api/issues/DEV-1/comments", admin, "")
	var list []db.Comment
	_ = json.Unmarshal([]byte(b), &list)
	if len(list) != n {
		t.Fatalf("%d comments saved, want %d", len(list), n)
	}
}

// A member editing or deleting someone else's comment over HTTP gets 403 and
// no event is sent.
func TestQAHTTPEditOthersCommentForbidden(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"x"}`)
	if c, b := call(t, "POST", ts.URL+"/api/users", admin, `{"email":"bob@velo.dev","name":"Bob","password":"password123","role":"member"}`); c != http.StatusCreated {
		t.Fatalf("create user: %d %s", c, b)
	}
	_, b := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"bob@velo.dev","password":"password123"}`)
	bob := sessionOf(t, b)
	_, b = call(t, "POST", ts.URL+"/api/issues/DEV-1/comments", admin, `{"body":"mine"}`)
	id := idOf(b)

	ch, done := srv.hub.Subscribe("", nil)
	defer done()
	if c, b := call(t, "PATCH", ts.URL+"/api/comments/"+id, bob, `{"body":"hijack"}`); c != http.StatusForbidden {
		t.Fatalf("PATCH other's comment: %d %s, want 403", c, b)
	}
	if c, b := call(t, "DELETE", ts.URL+"/api/comments/"+id, bob, ""); c != http.StatusForbidden {
		t.Fatalf("DELETE other's comment: %d %s, want 403", c, b)
	}
	if evs := qaDrain(ch); len(evs) != 0 {
		t.Fatalf("forbidden calls sent events: %+v", evs)
	}
}

// Round 2: POST comment racing DELETE issue over HTTP answers 201 or 404,
// never 500, never hangs, and leaves no orphan comment.
func TestQAHTTPCommentRacingIssueDelete(t *testing.T) {
	ts, _, raw := qaCommentServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)

	saw404 := false
	for round := 0; round < 25; round++ {
		c, b := call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"y"}`)
		if c != http.StatusCreated {
			t.Fatalf("create issue: %d %s", c, b)
		}
		var iss db.Issue
		_ = json.Unmarshal([]byte(b), &iss)
		var wg sync.WaitGroup
		var cc, dc int
		var cb, db_ string
		wg.Add(4)
		go func() {
			defer wg.Done()
			cc, cb = call(t, "POST", ts.URL+"/api/issues/"+iss.Identifier+"/comments", admin, `{"body":"racing"}`)
		}()
		go func() {
			defer wg.Done()
			dc, db_ = call(t, "DELETE", ts.URL+"/api/issues/"+iss.Identifier, admin, "")
		}()
		for i := 0; i < 2; i++ { // more comments on the same issue meanwhile
			go func() {
				defer wg.Done()
				c, b := call(t, "POST", ts.URL+"/api/issues/"+iss.Identifier+"/comments", admin, `{"body":"other"}`)
				if c != http.StatusCreated && c != http.StatusNotFound {
					t.Errorf("round %d: extra comment %d %s", round, c, b)
				}
			}()
		}
		wg.Wait()
		if dc != http.StatusOK {
			t.Fatalf("round %d: delete %d %s", round, dc, db_)
		}
		if cc != http.StatusCreated && cc != http.StatusNotFound {
			t.Fatalf("round %d: comment racing delete %d %s, want 201 or 404", round, cc, cb)
		}
		if cc == http.StatusNotFound {
			saw404 = true
		}
	}
	var n int
	if err := raw.QueryRow(`SELECT COUNT(*) FROM comments`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d orphan comment(s) after every issue was deleted", n)
	}
	t.Logf("a racing comment got 404 at least once: %v", saw404)
}
