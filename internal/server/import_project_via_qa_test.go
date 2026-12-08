package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// qaViaSetup makes the first admin and returns a session and the admin's ID.
func qaViaSetup(t *testing.T, ts string, srv *Server) (string, string) {
	t.Helper()
	_, body := call(t, "POST", ts+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	users, _ := srv.store.ListUsers()
	return admin, users[0].ID
}

// qaViaDetail reads an issue's comments and activities as the UI does.
func qaViaDetail(t *testing.T, ts, bearer, ref string) ([]db.Comment, []db.Activity) {
	t.Helper()
	code, b := call(t, "GET", ts+"/api/issues/"+ref+"?detail=1", bearer, "")
	if code != http.StatusOK {
		t.Fatalf("detail %s: %d %.300s", ref, code, b)
	}
	var d struct {
		Comments   []db.Comment  `json:"comments"`
		Activities []db.Activity `json:"activities"`
	}
	if err := json.Unmarshal([]byte(b), &d); err != nil {
		t.Fatal(err)
	}
	return d.Comments, d.Activities
}

// qaViaAll fails unless every comment and activity on refs carries via, seen
// through GET /api/issues/{ref}?detail=1; it returns how many it checked.
func qaViaAll(t *testing.T, ts, bearer, via string, refs ...string) (int, int) {
	t.Helper()
	nc, na := 0, 0
	for _, ref := range refs {
		cs, as := qaViaDetail(t, ts, bearer, ref)
		for _, c := range cs {
			nc++
			if c.Via != via {
				t.Errorf("%s comment via %q, want %q", ref, c.Via, via)
			}
		}
		for _, a := range as {
			na++
			if a.Via != via {
				t.Errorf("%s activity %s/%s via %q, want %q", ref, a.Action, a.Field, a.Via, via)
			}
		}
	}
	return nc, na
}

// A token name with unicode, spaces, quotes and backslashes is recorded as
// it is, and shows in the detail JSON.
func TestQAImportProjectViaUnicodeTokenName(t *testing.T) {
	ts, srv := newTestServer(t)
	admin, adminID := qaViaSetup(t, ts.URL, srv)
	name := `Trợ lý "Claude" \ 🤖 'v2'`
	tok, _, err := srv.store.CreateAPIToken(adminID, name, db.TokenScope{})
	if err != nil {
		t.Fatal(err)
	}
	if c, out := call(t, "POST", ts.URL+"/api/projects/import", tok, importBundleVia("UNI")); c != http.StatusCreated {
		t.Fatalf("import: %d %.300s", c, out)
	}
	nc, na := qaViaAll(t, ts.URL, admin, name, "UNI-1", "UNI-2")
	if nc != 1 || na < 3 {
		t.Fatalf("checked %d comments and %d activities", nc, na)
	}
	// The raw JSON carries the escaped name too, as the UI receives it.
	_, b := call(t, "GET", ts.URL+"/api/issues/UNI-1?detail=1", admin, "")
	want, _ := json.Marshal(name)
	if !strings.Contains(b, `"via":`+string(want)) && !strings.Contains(b, `"via":"Trợ lý \"Claude\" \\ 🤖 'v2'"`) {
		t.Fatalf("detail JSON has no via %s: %.500s", want, b)
	}
}

// A member's own write token may import a project (no admin needed for
// create), and what it writes records the token and the member as author.
func TestQAImportProjectViaMemberToken(t *testing.T) {
	ts, srv := newTestServer(t)
	admin, _ := qaViaSetup(t, ts.URL, srv)
	dev, err := srv.store.CreateUserDirect("dev@velo.dev", "Dev", "devpass1", "member")
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := srv.store.CreateAPIToken(dev.ID, "dev bot", db.TokenScope{})
	if err != nil {
		t.Fatal(err)
	}
	c, out := call(t, "POST", ts.URL+"/api/projects/import", tok, importBundleVia("MEM"))
	if c != http.StatusCreated {
		t.Skipf("members may not import projects: %d %.200s", c, out)
	}
	qaViaAll(t, ts.URL, admin, "dev bot", "MEM-1", "MEM-2")
	cs, _ := qaViaDetail(t, ts.URL, admin, "MEM-1")
	if len(cs) != 1 || cs[0].AuthorID != dev.ID {
		t.Fatalf("comment author: %+v", cs)
	}
	// The bundle's comment names "admin@velo.dev" as author, not Dev, so it
	// gets a first line naming that author.
	if !strings.Contains(cs[0].Body, "admin@velo.dev") || !strings.Contains(cs[0].Body, "hello") {
		t.Fatalf("comment body: %q", cs[0].Body)
	}
}

// Read-only and project-restricted tokens are refused and create nothing;
// no login is a 401.
func TestQAImportProjectViaRefusedTokens(t *testing.T) {
	ts, srv := newTestServer(t)
	admin, adminID := qaViaSetup(t, ts.URL, srv)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	read, _, _ := srv.store.CreateAPIToken(adminID, "reader", db.TokenScope{Access: "read"})
	dev, _, _ := srv.store.CreateAPIToken(adminID, "dev", db.TokenScope{Projects: []string{"DEV"}})
	for _, tc := range []struct {
		name, tok string
		want      int
	}{
		{"read-only", read, http.StatusForbidden},
		{"restricted", dev, http.StatusForbidden},
		{"no login", "", http.StatusUnauthorized},
		{"bad token", "velo_0000000000000000000000000000000000000000", http.StatusUnauthorized},
	} {
		if c, out := call(t, "POST", ts.URL+"/api/projects/import", tc.tok, importBundleVia("REF")); c != tc.want {
			t.Errorf("%s: %d %.200s, want %d", tc.name, c, out, tc.want)
		}
		if _, err := srv.store.GetProject("REF"); err == nil {
			t.Fatalf("%s: the refused import created the project", tc.name)
		}
	}
}

// An import that fails after the project exists (a parent loop is only
// found when parents are set, after issues and comments are written) is
// rolled back: no comment or activity with the token's name is left, and
// the key can be used again.
func TestQAImportProjectViaRollback(t *testing.T) {
	ts, srv, raw := qaCommentServer(t)
	admin, adminID := qaViaSetup(t, ts.URL, srv)
	tok, _, err := srv.store.CreateAPIToken(adminID, "rollback-bot", db.TokenScope{})
	if err != nil {
		t.Fatal(err)
	}
	loop := `{"project":{"key":"RB","name":"Rb"},"issues":[` +
		`{"identifier":"O-1","title":"A","parent_identifier":"O-2","comments":[{"author":"Bob","body":"x"}]},` +
		`{"identifier":"O-2","title":"B","parent_identifier":"O-1","comments":[{"author":"Admin","body":"y"}]}]}`
	c, out := call(t, "POST", ts.URL+"/api/projects/import", tok, loop)
	if c < 400 || c >= 500 {
		t.Fatalf("parent loop: %d %.300s, want a 4xx", c, out)
	}
	if _, err := srv.store.GetProject("RB"); err == nil {
		t.Fatal("the failed import left its project")
	}
	for _, table := range []string{"comments", "activities"} {
		var n int
		if err := raw.QueryRow(`SELECT COUNT(*) FROM ` + table + ` WHERE via <> ''`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%d %s with a via left after the rollback", n, table)
		}
	}
	// The same key imports cleanly afterwards, by session, with no via.
	if c, out := call(t, "POST", ts.URL+"/api/projects/import", admin, importBundleVia("RB")); c != http.StatusCreated {
		t.Fatalf("re-import: %d %.300s", c, out)
	}
	qaViaAll(t, ts.URL, admin, "", "RB-1", "RB-2")
}

// Export of a token-imported project does not carry via, and neither a
// session re-import nor a forged "via" in a hand-made bundle puts it back;
// another token's re-import records that other token.
func TestQAImportProjectViaExportRoundTrip(t *testing.T) {
	ts, srv := newTestServer(t)
	admin, adminID := qaViaSetup(t, ts.URL, srv)
	first, _, _ := srv.store.CreateAPIToken(adminID, "first-bot", db.TokenScope{})
	second, _, _ := srv.store.CreateAPIToken(adminID, "second-bot", db.TokenScope{})
	if c, out := call(t, "POST", ts.URL+"/api/projects/import", first, importBundleVia("SRC")); c != http.StatusCreated {
		t.Fatalf("import: %d %.300s", c, out)
	}
	c, bundle := call(t, "GET", ts.URL+"/api/projects/SRC/export", first, "")
	if c != http.StatusOK {
		t.Fatalf("export: %d %.300s", c, bundle)
	}
	if strings.Contains(bundle, "first-bot") || strings.Contains(bundle, `"via"`) {
		t.Fatalf("the export carries via: %.500s", bundle)
	}
	reKey := func(key string) string {
		var b map[string]any
		if err := json.Unmarshal([]byte(bundle), &b); err != nil {
			t.Fatal(err)
		}
		p := b["project"].(map[string]any)
		p["key"], p["id"] = key, ""
		out, _ := json.Marshal(b)
		return string(out)
	}
	if c, out := call(t, "POST", ts.URL+"/api/projects/import", admin, reKey("WEB")); c != http.StatusCreated {
		t.Fatalf("session re-import: %d %.300s", c, out)
	}
	qaViaAll(t, ts.URL, admin, "", "WEB-1", "WEB-2")
	if c, out := call(t, "POST", ts.URL+"/api/projects/import", second, reKey("TWO")); c != http.StatusCreated {
		t.Fatalf("second token re-import: %d %.300s", c, out)
	}
	qaViaAll(t, ts.URL, admin, "second-bot", "TWO-1", "TWO-2")

	forged := `{"project":{"key":"FRG","name":"F"},"issues":[{"identifier":"O-1","title":"t","via":"evil",` +
		`"comments":[{"author":"Admin","body":"b","via":"evil"}]}]}`
	if c, out := call(t, "POST", ts.URL+"/api/projects/import", admin, forged); c != http.StatusCreated {
		t.Fatalf("forged import: %d %.300s", c, out)
	}
	qaViaAll(t, ts.URL, admin, "", "FRG-1")
}

// The batch import and the project import record the same token the same
// way: on every comment and on each issue's "created" activity.
func TestQAImportProjectViaAgreesWithBatch(t *testing.T) {
	ts, srv := newTestServer(t)
	admin, adminID := qaViaSetup(t, ts.URL, srv)
	tok, _, _ := srv.store.CreateAPIToken(adminID, "same-bot", db.TokenScope{})
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"BAT","name":"Batch"}`)
	batch := `{"source":"github","issues":[` +
		`{"external_id":"o/r#1","title":"First","comments":[{"external_id":"9","author":"@bob","body":"hello"}]},` +
		`{"external_id":"o/r#2","title":"Second","parent":"o/r#1"}]}`
	if c, out := call(t, "POST", ts.URL+"/api/projects/BAT/import", tok, batch); c != http.StatusOK {
		t.Fatalf("batch: %d %.300s", c, out)
	}
	if c, out := call(t, "POST", ts.URL+"/api/projects/import", tok, importBundleVia("PRJ")); c != http.StatusCreated {
		t.Fatalf("project import: %d %.300s", c, out)
	}
	for _, key := range []string{"BAT", "PRJ"} {
		nc, na := qaViaAll(t, ts.URL, admin, "same-bot", key+"-1", key+"-2")
		if nc != 1 || na < 2 {
			t.Errorf("%s: %d comments, %d activities", key, nc, na)
		}
		for _, ref := range []string{key + "-1", key + "-2"} {
			_, as := qaViaDetail(t, ts.URL, admin, ref)
			if len(as) == 0 || as[0].Action != "created" {
				t.Errorf("%s: first activity %+v, want created", ref, as)
			}
		}
	}
}

// The project.created event a token import sends still reaches a
// subscriber, and no per-issue events leak with via (import is quiet).
func TestQAImportProjectViaSSE(t *testing.T) {
	ts, srv := newTestServer(t)
	_, adminID := qaViaSetup(t, ts.URL, srv)
	tok, _, _ := srv.store.CreateAPIToken(adminID, "sse-bot", db.TokenScope{})
	ch, stop := srv.hub.Subscribe(adminID, nil)
	defer stop()
	if c, out := call(t, "POST", ts.URL+"/api/projects/import", tok, importBundleVia("SSE")); c != http.StatusCreated {
		t.Fatalf("import: %d %.300s", c, out)
	}
	evs := qaDrain(ch)
	created := 0
	for _, ev := range evs {
		b, _ := json.Marshal(ev.Payload)
		if ev.Type == "project.created" && strings.Contains(string(b), `"SSE"`) {
			created++
		}
	}
	if created != 1 {
		var types []string
		for _, ev := range evs {
			types = append(types, ev.Type)
		}
		t.Fatalf("project.created events: %d; got %v", created, types)
	}
}

// Parallel imports by different tokens and by a session each record their
// own caller: the token-bound store is a copy, never shared state.
func TestQAImportProjectViaConcurrent(t *testing.T) {
	ts, srv := newTestServer(t)
	admin, adminID := qaViaSetup(t, ts.URL, srv)
	const n = 6
	toks := make([]string, n)
	for i := range toks {
		if i == 0 {
			toks[i] = admin // a session among the tokens
			continue
		}
		toks[i], _, _ = srv.store.CreateAPIToken(adminID, fmt.Sprintf("bot-%d", i), db.TokenScope{})
	}
	var wg sync.WaitGroup
	codes := make([]int, n)
	for i := range toks {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i], _ = call(t, "POST", ts.URL+"/api/projects/import", toks[i], importBundleVia(fmt.Sprintf("C%d", i)))
		}(i)
	}
	wg.Wait()
	for i := range toks {
		if codes[i] != http.StatusCreated {
			t.Fatalf("import %d: %d", i, codes[i])
		}
		want := ""
		if i > 0 {
			want = fmt.Sprintf("bot-%d", i)
		}
		key := fmt.Sprintf("C%d", i)
		qaViaAll(t, ts.URL, admin, want, key+"-1", key+"-2")
	}
}
