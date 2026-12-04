package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/web"
)

// QA tests for deleting expired sessions and re-checking a stream's
// credential at every keepalive. Expiry and disabling are written straight
// to the database, so nothing depends on the clock moving; keepalives are
// shortened and deadlines are generous.

// qaStream is an open /api/events stream read by one goroutine.
type qaStream struct {
	lines chan string // closed when the server ends the stream
}

func qaOpenStream(t *testing.T, ts *httptest.Server, header http.Header) *qaStream {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
	req.Header = header
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		t.Fatalf("events: %d", resp.StatusCode)
	}
	t.Cleanup(func() { resp.Body.Close() })
	s := &qaStream{lines: make(chan string, 1024)}
	go func() {
		defer close(s.lines)
		rd := bufio.NewReader(resp.Body)
		for {
			l, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			s.lines <- strings.TrimRight(l, "\n")
		}
	}()
	if l := s.next(t); !strings.Contains(l, "connected") {
		t.Fatalf("first line %q", l)
	}
	return s
}

// next returns the next line, failing if none comes within 10 s.
func (s *qaStream) next(t *testing.T) string {
	t.Helper()
	select {
	case l, ok := <-s.lines:
		if !ok {
			t.Fatal("stream ended")
		}
		return l
	case <-time.After(10 * time.Second):
		t.Fatal("no line within 10s")
	}
	return ""
}

// ends reports whether the stream ends within 10 s.
func (s *qaStream) ends() bool {
	deadline := time.After(10 * time.Second)
	for {
		select {
		case _, ok := <-s.lines:
			if !ok {
				return true
			}
		case <-deadline:
			return false
		}
	}
}

// keepalives waits for n keepalive comments, returning the event data lines
// seen in between. It fails if the stream ends first.
func (s *qaStream) keepalives(t *testing.T, n int) []string {
	t.Helper()
	var data []string
	for n > 0 {
		l := s.next(t)
		switch {
		case l == ": keepalive":
			n--
		case strings.HasPrefix(l, "data: "):
			data = append(data, l)
		}
	}
	return data
}

func qaToken(t *testing.T, ts *httptest.Server, sess, body string) string {
	t.Helper()
	code, b := call(t, "POST", ts.URL+"/api/tokens", sess, body)
	if code != http.StatusCreated {
		t.Fatalf("create token %s: %d %s", body, code, b)
	}
	var v struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal([]byte(b), &v)
	return v.Token
}

func qaExpireSessionsOf(t *testing.T, srv *Server, userID string) {
	t.Helper()
	if _, err := srv.store.DB().Exec(`UPDATE sessions SET expires_at = ? WHERE user_id = ?`,
		time.Now().UTC().Add(-time.Hour), userID); err != nil {
		t.Fatal(err)
	}
}

// Cookie and Bearer streams of an expired session both end at a keepalive;
// another user's live session stream, a token stream of the same user,
// and reconnecting with the expired session is refused.
func TestQAExpiredSessionEndsCookieAndBearerStreams(t *testing.T) {
	ts, srv := newTestServer(t)
	srv.hub.keepalive = 10 * time.Millisecond
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	adminTok := qaToken(t, ts, admin, `{"name":"agent"}`)
	dev, err := srv.store.CreateUserDirect("dev@velo.dev", "Dev", "devpass1", "member")
	if err != nil {
		t.Fatal(err)
	}
	_, body = call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"dev@velo.dev","password":"devpass1"}`)
	devSess := sessionOf(t, body)
	var adminID string
	srv.store.DB().QueryRow(`SELECT id FROM users WHERE email = 'admin@velo.dev'`).Scan(&adminID)

	viaCookie := qaOpenStream(t, ts, http.Header{"Cookie": {sessionCookieName + "=" + admin}})
	viaBearer := qaOpenStream(t, ts, bearer(admin))
	viaToken := qaOpenStream(t, ts, bearer(adminTok))
	devStream := qaOpenStream(t, ts, bearer(devSess))
	// All four live across several keepalives first.
	for _, s := range []*qaStream{viaCookie, viaBearer, viaToken, devStream} {
		s.keepalives(t, 3)
	}

	qaExpireSessionsOf(t, srv, adminID)
	if !viaCookie.ends() {
		t.Fatal("cookie stream outlived its expired session")
	}
	if !viaBearer.ends() {
		t.Fatal("bearer vs_ stream outlived its expired session")
	}
	viaToken.keepalives(t, 5)
	devStream.keepalives(t, 5)
	_ = dev

	if code, _ := call(t, "GET", ts.URL+"/api/events", admin, ""); code != http.StatusUnauthorized {
		t.Fatalf("reconnect with expired session: %d, want 401", code)
	}
	var left int
	srv.store.DB().QueryRow(`SELECT COUNT(*) FROM sessions WHERE user_id = ?`, adminID).Scan(&left)
	if left != 0 {
		t.Fatalf("%d expired sessions left after their streams noticed", left)
	}
}

// Read-only and project-restricted token streams stay open across many
// keepalives, still get the events they may see in between, and never get
// another project's events.
func TestQAScopedTokenStreamsSurviveKeepalivesAndGetEvents(t *testing.T) {
	ts, srv := newTestServer(t)
	srv.hub.keepalive = 10 * time.Millisecond
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"OPS","name":"Ops"}`)
	reader := qaToken(t, ts, admin, `{"name":"reader","access":"read"}`)
	devOnly := qaToken(t, ts, admin, `{"name":"dev agent","projects":["DEV"]}`)

	rs := qaOpenStream(t, ts, bearer(reader))
	ds := qaOpenStream(t, ts, bearer(devOnly))
	ss := qaOpenStream(t, ts, bearer(admin))
	for _, s := range []*qaStream{rs, ds, ss} {
		s.keepalives(t, 10)
	}

	if code, b := call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"OPS","title":"ops secret"}`); code != http.StatusCreated {
		t.Fatalf("create OPS issue: %d %s", code, b)
	}
	if code, b := call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"dev thing"}`); code != http.StatusCreated {
		t.Fatalf("create DEV issue: %d %s", code, b)
	}
	seen := func(s *qaStream, want string) []string {
		t.Helper()
		var data []string
		deadline := time.After(10 * time.Second)
		for {
			select {
			case l, ok := <-s.lines:
				if !ok {
					t.Fatalf("stream ended while waiting for %q (got %v)", want, data)
				}
				if strings.HasPrefix(l, "data: ") {
					data = append(data, l)
					if strings.Contains(l, want) {
						return data
					}
				}
			case <-deadline:
				t.Fatalf("no event with %q; got %v", want, data)
			}
		}
	}
	if d := seen(ds, "dev thing"); strings.Contains(strings.Join(d, "\n"), "ops secret") {
		t.Fatalf("DEV-only token got an OPS event: %v", d)
	}
	seen(rs, "ops secret")
	seen(rs, "dev thing")
	seen(ss, "ops secret")
	seen(ss, "dev thing")
	// And they go on after the events.
	for _, s := range []*qaStream{rs, ds, ss} {
		if d := s.keepalives(t, 10); strings.Contains(strings.Join(d, "\n"), "ops secret") && s == ds {
			t.Fatalf("DEV-only token got an OPS event later: %v", d)
		}
	}
}

// Disabling a user straight in the database (no DisconnectUser) ends their
// token and session streams at the next keepalive; deleting a token row
// ends its stream too. Another user's token stream goes on.
func TestQADisabledUserAndDeletedTokenStreamsEndAtKeepalive(t *testing.T) {
	ts, srv := newTestServer(t)
	srv.hub.keepalive = 10 * time.Millisecond
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	adminTok := qaToken(t, ts, admin, `{"name":"keep"}`)
	doomed := qaToken(t, ts, admin, `{"name":"doomed"}`)
	dev, err := srv.store.CreateUserDirect("dev@velo.dev", "Dev", "devpass1", "member")
	if err != nil {
		t.Fatal(err)
	}
	_, body = call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"dev@velo.dev","password":"devpass1"}`)
	devSess := sessionOf(t, body)
	devTok := qaToken(t, ts, devSess, `{"name":"dev agent"}`)

	devTokStream := qaOpenStream(t, ts, bearer(devTok))
	devSessStream := qaOpenStream(t, ts, bearer(devSess))
	doomedStream := qaOpenStream(t, ts, bearer(doomed))
	keepStream := qaOpenStream(t, ts, bearer(adminTok))
	devTokStream.keepalives(t, 2)
	devSessStream.keepalives(t, 2)

	if _, err := srv.store.DB().Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, time.Now().UTC(), dev.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.DB().Exec(`DELETE FROM api_tokens WHERE name = 'doomed'`); err != nil {
		t.Fatal(err)
	}
	if !devTokStream.ends() {
		t.Fatal("disabled user's token stream went on")
	}
	if !devSessStream.ends() {
		t.Fatal("disabled user's session stream went on")
	}
	if !doomedStream.ends() {
		t.Fatal("deleted token's stream went on")
	}
	keepStream.keepalives(t, 5)
}

// An open token stream is a use of the token: last_used_at moves on at
// keepalives (SPEC). Checked against a sentinel, not the clock.
func TestQATokenLastUsedMovesWithOpenStream(t *testing.T) {
	ts, srv := newTestServer(t)
	srv.hub.keepalive = 10 * time.Millisecond
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	tok := qaToken(t, ts, admin, `{"name":"agent","access":"read"}`)
	s := qaOpenStream(t, ts, bearer(tok))
	sentinel := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := srv.store.DB().Exec(`UPDATE api_tokens SET last_used_at = ?`, sentinel); err != nil {
		t.Fatal(err)
	}
	s.keepalives(t, 3)
	var last time.Time
	if err := srv.store.DB().QueryRow(`SELECT last_used_at FROM api_tokens`).Scan(&last); err != nil {
		t.Fatal(err)
	}
	if last.Equal(sentinel) {
		t.Fatal("last_used_at did not move with an open stream")
	}
}

// Starting with thousands of sessions of mixed expiry, including a
// disabled user's, deletes only the expired ones.
func TestQANewDeletesOnlyExpiredAmongMany(t *testing.T) {
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a, _ := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	d, _ := st.CreateUserDirect("dev@velo.dev", "Dev", "secret123", "member")
	var live []string
	for i := 0; i < 2000; i++ {
		uid, ttl := a.ID, time.Hour
		if i%2 == 0 {
			ttl = -time.Hour
		}
		if i%5 == 0 {
			uid = d.ID
		}
		raw, _, err := st.CreateSession(uid, ttl)
		if err != nil {
			t.Fatal(err)
		}
		if ttl > 0 && uid == a.ID {
			live = append(live, raw)
		}
	}
	st.DB().Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, time.Now().UTC(), d.ID)
	distFS, _ := web.DistFS()
	if _, err := New(st, dir, distFS); err != nil {
		t.Fatal(err)
	}
	var n int
	st.DB().QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n)
	if n != 1000 {
		t.Fatalf("%d sessions left after start, want 1000", n)
	}
	for _, raw := range live {
		if _, err := st.GetUserBySession(raw); err != nil {
			t.Fatalf("live session lost: %v", err)
		}
	}
}

// A session row whose expiry cannot be read makes the cleanup fail; the
// server must still start (the failure is logged).
func TestQANewStartsWhenCleanupFails(t *testing.T) {
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	u, _ := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	if _, err := st.DB().Exec(`INSERT INTO sessions (token_hash, user_id, expires_at, created_at) VALUES ('bad', ?, 'not a time', ?)`, u.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	distFS, _ := web.DistFS()
	if _, err := New(st, dir, distFS); err != nil {
		t.Fatalf("New refused to start: %v", err)
	}
	if !strings.Contains(buf.String(), "delete expired sessions") {
		t.Fatalf("cleanup failure not logged: %q", buf.String())
	}
}
