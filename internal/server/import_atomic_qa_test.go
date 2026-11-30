package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

const qaAtomicLoop = `{"project":{"key":"IMP","name":"Imported"},"issues":[
	{"identifier":"OLD-1","title":"a","parent_identifier":"OLD-2","comments":[{"body":"hello"}]},
	{"identifier":"OLD-2","title":"b","parent_identifier":"OLD-1"}],
	"links":[{"source":"OLD-1","kind":"relates","target":"OLD-2"}]}`

const qaAtomicGood = `{"project":{"key":"IMP","name":"Imported"},"issues":[
	{"identifier":"OLD-1","title":"a","comments":[{"body":"hello"}]},
	{"identifier":"OLD-2","title":"b","parent_identifier":"OLD-1"}],
	"links":[{"source":"OLD-1","kind":"relates","target":"OLD-2"}]}`

// Over HTTP, as a member (who cannot delete projects): an import that fails
// after the project is made (a parent loop) is a 400 naming the issue, sends
// no event, leaves no project; the bad bundles the new checks refuse are
// 400s; tokens that may not import get 401/403; and the fixed bundle then
// imports under the same key, its project.created being the first event.
func TestQAImportAtomicHTTP(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	code := qaInvite(t, ts, admin)
	c, b := call(t, "POST", ts.URL+"/api/auth/accept-invite", "", `{"code":"`+code+`","email":"member@velo.dev","name":"Member","password":"password123"}`)
	if c != http.StatusCreated {
		t.Fatalf("accept invite: %d %s", c, b)
	}
	member := sessionOf(t, b)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	token := func(scope string) string {
		t.Helper()
		c, b := call(t, "POST", ts.URL+"/api/tokens", member, scope)
		if c != http.StatusCreated {
			t.Fatalf("token %s: %d %s", scope, c, b)
		}
		var v struct{ Token string }
		_ = json.Unmarshal([]byte(b), &v)
		return v.Token
	}
	readOnly := token(`{"name":"r","access":"read"}`)
	devOnly := token(`{"name":"d","projects":["DEV"]}`)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	events := bufio.NewReader(resp.Body)
	events.ReadString('\n') // connected

	for _, tc := range []struct {
		name, tok string
		want      int
	}{
		{"no login", "", http.StatusUnauthorized},
		{"read-only token", readOnly, http.StatusForbidden},
		{"project token", devOnly, http.StatusForbidden},
	} {
		if c, b := call(t, "POST", ts.URL+"/api/projects/import", tc.tok, qaAtomicGood); c != tc.want {
			t.Fatalf("%s: %d %s, want %d", tc.name, c, b, tc.want)
		}
	}
	for _, tc := range []struct{ bundle, want string }{
		{qaAtomicLoop, "would make a loop"},
		{strings.Replace(qaAtomicGood, `"title":"b"`, `"title":"b","priority":7`, 1), "issue OLD-2 has priority 7"},
		{strings.Replace(qaAtomicGood, `"title":"b"`, `"title":"  "`, 1), "issue OLD-2 has no title"},
		{strings.Replace(qaAtomicGood, `"parent_identifier":"OLD-1"`, `"parent_identifier":"OLD-9"`, 1), `issue OLD-2 has parent \"OLD-9\"`},
		{strings.Replace(qaAtomicGood, `"hello"`, `" "`, 1), "a comment on OLD-1 has no text"},
	} {
		c, b := call(t, "POST", ts.URL+"/api/projects/import", member, tc.bundle)
		if c != http.StatusBadRequest || !strings.Contains(b, tc.want) {
			t.Fatalf("want 400 containing %s, got %d %s", tc.want, c, b)
		}
		if c, b := call(t, "GET", ts.URL+"/api/projects/IMP", admin, ""); c != http.StatusNotFound {
			t.Fatalf("failed import left IMP: %d %s", c, b)
		}
	}
	if c, b := call(t, "GET", ts.URL+"/api/issues?q=project:IMP", admin, ""); c == http.StatusOK && strings.Contains(b, `"IMP-`) {
		t.Fatalf("failed import left issues: %s", b)
	}
	if c, b := call(t, "POST", ts.URL+"/api/projects/import", member, `{"project":{"key":"IMP","name":"Imported"},"issues":[{"identifier":"OLD-1","title":"x","priority":"high"}]}`); c != http.StatusBadRequest {
		t.Fatalf("priority of the wrong type: %d %s", c, b)
	}

	c, b = call(t, "POST", ts.URL+"/api/projects/import", member, qaAtomicGood)
	if c != http.StatusCreated || !strings.Contains(b, `"key":"IMP"`) {
		t.Fatalf("fixed bundle: %d %s", c, b)
	}
	if c, b := call(t, "GET", ts.URL+"/api/issues/IMP-2", member, ""); c != http.StatusOK || !strings.Contains(b, `"parent_identifier":"IMP-1"`) {
		t.Fatalf("IMP-2: %d %s", c, b)
	}
	for {
		line, err := events.ReadString('\n')
		if err != nil {
			t.Fatalf("no project.created event: %v", err)
		}
		if !strings.HasPrefix(line, "data:") || line == "data: {\"ok\":true}\n" {
			continue
		}
		if !strings.Contains(line, "project.created") || !strings.Contains(line, `"IMP"`) {
			t.Fatalf("first event is not the good import's project.created: %s", line)
		}
		break
	}
}
