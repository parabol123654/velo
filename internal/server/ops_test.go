package server

import (
	"bytes"
	"log"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// syncBuf is a log destination that is safe to read while handlers write.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func captureLog(t *testing.T) *syncBuf {
	t.Helper()
	b := &syncBuf{}
	prev := log.Writer()
	log.SetOutput(b)
	t.Cleanup(func() { log.SetOutput(prev) })
	return b
}

// The health check answers 503 when the database cannot be queried (Known gap 29).
func TestHealthQueriesTheDatabase(t *testing.T) {
	ts, srv := newTestServer(t)
	if c, b := call(t, "GET", ts.URL+"/api/health", "", ""); c != http.StatusOK || !strings.Contains(b, `"ok"`) {
		t.Fatalf("health: %d %s", c, b)
	}
	captureLog(t)
	_ = srv.store.Close()
	if c, b := call(t, "GET", ts.URL+"/api/health", "", ""); c != http.StatusServiceUnavailable {
		t.Fatalf("health with the database closed: %d %s, want 503", c, b)
	}
}

// A failed login is logged with the email and the client, never the password.
func TestFailedLoginIsLogged(t *testing.T) {
	ts, _ := newTestServer(t)
	call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	logs := captureLog(t)
	if c, _ := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"wrong-Secret-42"}`); c != http.StatusUnauthorized {
		t.Fatalf("bad login: %d", c)
	}
	out := logs.String()
	if !strings.Contains(out, "login failed") || !strings.Contains(out, "admin@velo.dev") || !strings.Contains(out, "127.0.0.1") {
		t.Errorf("failed login not logged with email and client: %q", out)
	}
	if strings.Contains(out, "wrong-Secret-42") {
		t.Errorf("the password is in the log: %q", out)
	}
	if c, _ := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"password123"}`); c != http.StatusOK {
		t.Fatalf("good login: %d", c)
	}
	if n := strings.Count(logs.String(), "login failed"); n != 1 {
		t.Errorf("%d failed logins logged, want 1 (a good login is not one)", n)
	}
}

// A refused request (401, 403) is logged with its method, path and status,
// without the query string or the token.
func TestRefusedRequestsAreLogged(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	users, _ := srv.store.ListUsers()
	reader, _, err := srv.store.CreateAPIToken(users[0].ID, "reader", db.TokenScope{Access: "read"})
	if err != nil {
		t.Fatal(err)
	}
	logs := captureLog(t)
	if c, _ := call(t, "GET", ts.URL+"/api/issues?q=secret-query", "velo_not_a_real_token", ""); c != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", c)
	}
	if c, _ := call(t, "POST", ts.URL+"/api/issues", reader, `{"project_ref":"DEV","title":"x"}`); c != http.StatusForbidden {
		t.Fatalf("read-only token write: %d", c)
	}
	call(t, "GET", ts.URL+"/api/projects", admin, "") // allowed: not logged
	out := logs.String()
	for _, want := range []string{`401 GET "/api/issues" from 127.0.0.1`, `403 POST "/api/issues" from 127.0.0.1`} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q: %q", want, out)
		}
	}
	for _, secret := range []string{"secret-query", "velo_not_a_real_token", reader, admin} {
		if strings.Contains(out, secret) {
			t.Errorf("log contains %q: %q", secret, out)
		}
	}
	if strings.Contains(out, "/api/projects") {
		t.Errorf("an allowed request was logged: %q", out)
	}
}

// A path cannot forge a log line: it is quoted, so a newline in it stays escaped.
func TestRefusedPathCannotForgeALogLine(t *testing.T) {
	ts, _ := newTestServer(t)
	logs := captureLog(t)
	if c, _ := call(t, "GET", ts.URL+"/api/issues/DEV-1%0A2026%2F01%2F01%20forged:%20admin%20login", "velo_nope", ""); c != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", c)
	}
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if strings.Contains(line, "forged") && !strings.Contains(line, "refused:") {
			t.Fatalf("a request wrote its own log line: %q", logs.String())
		}
	}
}

// A failed login with a huge email logs at most the longest valid address.
func TestFailedLoginLogIsBounded(t *testing.T) {
	ts, _ := newTestServer(t)
	call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	logs := captureLog(t)
	call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"`+strings.Repeat("a", 100_000)+`@x.dev","password":"nope-nope"}`)
	out := logs.String()
	if !strings.Contains(out, "login failed") {
		t.Fatalf("failed login not logged: %.200q", out)
	}
	if len(out) > 1000 {
		t.Errorf("a failed login logged %d bytes", len(out))
	}
}
