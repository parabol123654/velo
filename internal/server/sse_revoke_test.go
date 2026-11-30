package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// openStream opens GET /api/events with the given request headers and reads
// past the "connected" frame.
func openStream(t *testing.T, ts *httptest.Server, header http.Header) *bufio.Reader {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
	req.Header = header
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("events: %d", resp.StatusCode)
	}
	t.Cleanup(func() { resp.Body.Close() })
	rd := bufio.NewReader(resp.Body)
	if l, _ := rd.ReadString('\n'); !strings.Contains(l, "connected") {
		t.Fatalf("first line %q", l)
	}
	rd.ReadString('\n') // data
	rd.ReadString('\n') // blank
	return rd
}

func bearer(tok string) http.Header { return http.Header{"Authorization": {"Bearer " + tok}} }

// streamEnded holds, per stream, the channel its one reader goroutine
// closes when the server ends the stream. One reader per stream: two
// goroutines reading the same bufio.Reader would race.
var streamEnded sync.Map // *bufio.Reader -> chan struct{}

// streamEnds reports whether the server ends the stream within a second.
// Events and keepalives before the end are skipped.
func streamEnds(rd *bufio.Reader) bool {
	done := make(chan struct{})
	if ch, loaded := streamEnded.LoadOrStore(rd, done); loaded {
		done = ch.(chan struct{})
	} else {
		go func() {
			defer close(done)
			for {
				if _, err := rd.ReadString('\n'); err != nil {
					return
				}
			}
		}()
	}
	select {
	case <-done:
		return true
	case <-time.After(time.Second):
		return false
	}
}

// A stream lives no longer than the credential that opened it: deleting an
// API token, changing your password (other sessions) or logging out ends
// the streams of what was revoked, and only those.
func TestRevokedCredentialEndsItsStreams(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	s1 := sessionOf(t, body)
	_, body = call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"password123"}`)
	s2 := sessionOf(t, body)
	mkToken := func(name string) (raw, id string) {
		_, b := call(t, "POST", ts.URL+"/api/tokens", s1, `{"name":"`+name+`"}`)
		var v struct {
			Token string `json:"token"`
			Meta  struct {
				ID string `json:"id"`
			} `json:"token_meta"`
		}
		if err := json.Unmarshal([]byte(b), &v); err != nil || v.Token == "" {
			t.Fatalf("create token: %s", b)
		}
		return v.Token, v.Meta.ID
	}
	leaked, leakedID := mkToken("leaked")
	kept, _ := mkToken("kept")

	leakedStream, keptStream := openStream(t, ts, bearer(leaked)), openStream(t, ts, bearer(kept))
	if code, b := call(t, "DELETE", ts.URL+"/api/tokens/"+leakedID, s1, ""); code != 200 {
		t.Fatalf("delete token: %d %s", code, b)
	}
	if !streamEnds(leakedStream) {
		t.Fatal("the deleted token's stream is still open")
	}
	if streamEnds(keptStream) {
		t.Fatal("another token's stream was closed")
	}

	// Password change: the other sessions' streams end; this session's and
	// the API token's (still valid) stay.
	s1Stream, s2Stream := openStream(t, ts, bearer(s1)), openStream(t, ts, bearer(s2))
	keptStream = openStream(t, ts, bearer(kept))
	if code, b := call(t, "POST", ts.URL+"/api/auth/password", s1, `{"current_password":"password123","new_password":"password456"}`); code != 200 {
		t.Fatalf("change password: %d %s", code, b)
	}
	if !streamEnds(s2Stream) {
		t.Fatal("a signed-out session's stream is still open")
	}
	if streamEnds(s1Stream) || streamEnds(keptStream) {
		t.Fatal("the current session's or a token's stream was closed")
	}

	// Logout (cookie session) ends that session's streams only.
	_, body = call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"password456"}`)
	s4 := sessionOf(t, body)
	cookie := http.Header{"Cookie": {sessionCookieName + "=" + s4}}
	s4Stream := openStream(t, ts, cookie)
	s1Stream = openStream(t, ts, bearer(s1))
	req, _ := http.NewRequest("POST", ts.URL+"/api/auth/logout", nil)
	req.Header = cookie.Clone()
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
		t.Fatalf("logout: %v", err)
	}
	if !streamEnds(s4Stream) {
		t.Fatal("the logged-out session's stream is still open")
	}
	if streamEnds(s1Stream) {
		t.Fatal("another session's stream was closed by a logout")
	}
}
