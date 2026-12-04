package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// qaFixedClock pins the login limiter's clock so no test depends on the wall
// clock moving.
func qaFixedClock(srv *Server) *time.Time {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	srv.logins.now = func() time.Time { return now }
	return &now
}

// qaSIPost sends a JSON body with optional X-Forwarded-For and returns status,
// Retry-After and body.
func qaSIPost(t *testing.T, url, xff, body string) (int, string, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var sb strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		sb.Write(buf[:n])
		if err != nil {
			break
		}
	}
	return resp.StatusCode, resp.Header.Get("Retry-After"), sb.String()
}

// qaAdminAndInvites sets up the admin and returns its token and n invite codes.
func qaAdminAndInvites(t *testing.T, url string, n int) (string, []string) {
	t.Helper()
	code, body := call(t, "POST", url+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	if code != http.StatusCreated {
		t.Fatalf("setup: %d %s", code, body)
	}
	var s struct {
		SessionToken string `json:"session_token"`
	}
	if err := json.Unmarshal([]byte(body), &s); err != nil {
		t.Fatal(err)
	}
	var codes []string
	for i := 0; i < n; i++ {
		_, b := call(t, "POST", url+"/api/invites", s.SessionToken, `{"role":"member"}`)
		var inv struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal([]byte(b), &inv); err != nil || inv.Code == "" {
			t.Fatalf("invite: %v %s", err, b)
		}
		codes = append(codes, inv.Code)
	}
	return s.SessionToken, codes
}

func qaUserCount(t *testing.T, srv *Server) int {
	t.Helper()
	users, err := srv.store.ListUsers()
	if err != nil {
		t.Fatal(err)
	}
	return len(users)
}

func qaIPWindow(srv *Server, key string) (count, pending int, ok bool) {
	srv.logins.mu.Lock()
	defer srv.logins.mu.Unlock()
	w, ok := srv.logins.fails[key]
	if !ok {
		return 0, 0, false
	}
	return w.count, w.pending, true
}

// Parallel setups on an empty server: exactly one admin; the rest are 409
// or 429, never 500, and nothing stays pending.
func TestQAParallelSetupsYieldOneAdmin(t *testing.T) {
	ts, srv := newTestServer(t)
	qaFixedClock(srv)
	var wg sync.WaitGroup
	var mu sync.Mutex
	counts := map[int]int{}
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			code, _, _ := qaSIPost(t, ts.URL+"/api/auth/setup", "", fmt.Sprintf(`{"email":"admin%d@velo.dev","name":"A","password":"password123"}`, i))
			mu.Lock()
			counts[code]++
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if counts[http.StatusCreated] != 1 || counts[http.StatusCreated]+counts[http.StatusConflict]+counts[http.StatusTooManyRequests] != 20 {
		t.Fatalf("status counts %v: want one 201 and the rest 409/429", counts)
	}
	if n := qaUserCount(t, srv); n != 1 {
		t.Fatalf("%d users after parallel setup, want 1", n)
	}
	if c, p, _ := qaIPWindow(srv, "ip:127.0.0.1"); p != 0 || c != counts[http.StatusConflict] || c > 5 {
		t.Fatalf("IP window count %d pending %d; want count = 409s (%d) <= 5, pending 0", c, p, counts[http.StatusConflict])
	}
}

// Parallel accepts of one code with different emails: exactly one user.
func TestQAParallelAcceptsOfOneCodeYieldOneUser(t *testing.T) {
	ts, srv := newTestServer(t)
	_, codes := qaAdminAndInvites(t, ts.URL, 1)
	qaFixedClock(srv)
	var wg sync.WaitGroup
	var mu sync.Mutex
	counts := map[int]int{}
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			code, _, _ := qaSIPost(t, ts.URL+"/api/auth/accept-invite", "", fmt.Sprintf(`{"code":%q,"email":"m%d@velo.dev","name":"M","password":"password123"}`, codes[0], i))
			mu.Lock()
			counts[code]++
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if counts[http.StatusCreated] != 1 || counts[http.StatusCreated]+counts[http.StatusBadRequest]+counts[http.StatusTooManyRequests] != 20 {
		t.Fatalf("status counts %v: want one 201 and the rest 400/429", counts)
	}
	if n := qaUserCount(t, srv); n != 2 {
		t.Fatalf("%d users, want 2 (admin + one invitee)", n)
	}
	// A used code is not a failure: nothing counted, nothing pending.
	if c, p, ok := qaIPWindow(srv, "ip:127.0.0.1"); ok && (c != 0 || p != 0) {
		t.Fatalf("IP window count %d pending %d after accepts of a real code, want none", c, p)
	}
}

// Parallel unknown codes from one IP: at most 5 reach the store (404), the
// rest are 429, and the IP ends locked with exactly 5 failures.
func TestQAParallelUnknownCodesStayWithinLimit(t *testing.T) {
	ts, srv := newTestServer(t)
	qaAdminAndInvites(t, ts.URL, 0)
	qaFixedClock(srv)
	var wg sync.WaitGroup
	var mu sync.Mutex
	counts := map[int]int{}
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			code, _, _ := qaSIPost(t, ts.URL+"/api/auth/accept-invite", "", fmt.Sprintf(`{"code":"bad%d","email":"x@velo.dev","name":"X","password":"password123"}`, i))
			mu.Lock()
			counts[code]++
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if counts[http.StatusNotFound] > 5 || counts[http.StatusNotFound]+counts[http.StatusTooManyRequests] != 50 {
		t.Fatalf("status counts %v: want at most five 404 and the rest 429", counts)
	}
	if c, p, _ := qaIPWindow(srv, "ip:127.0.0.1"); c != counts[http.StatusNotFound] || p != 0 {
		t.Fatalf("IP window count %d pending %d, want %d and 0", c, p, counts[http.StatusNotFound])
	}
}

// Successes and refusals that are not failures (used/expired code, taken
// email, bad input, malformed JSON) are not counted.
func TestQANonFailuresAreNotCounted(t *testing.T) {
	ts, srv := newTestServer(t)
	_, codes := qaAdminAndInvites(t, ts.URL, 7)
	qaFixedClock(srv)
	// Expire the last invite directly in the database.
	if _, err := srv.store.DB().Exec(`UPDATE invites SET expires_at = ? WHERE code = ?`, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), codes[6]); err != nil {
		t.Fatal(err)
	}
	url := ts.URL + "/api/auth/accept-invite"
	for i := 0; i < 5; i++ {
		if code, _, b := qaSIPost(t, url, "", fmt.Sprintf(`{"code":%q,"email":"u%d@velo.dev","name":"U","password":"password123"}`, codes[i], i)); code != http.StatusCreated {
			t.Fatalf("valid accept %d: %d %s", i, code, b)
		}
	}
	cases := []struct {
		name, ep, body string
		want           int
	}{
		{"used code", url, fmt.Sprintf(`{"code":%q,"email":"z@velo.dev","name":"Z","password":"password123"}`, codes[0]), http.StatusBadRequest},
		{"expired code", url, fmt.Sprintf(`{"code":%q,"email":"z@velo.dev","name":"Z","password":"password123"}`, codes[6]), http.StatusBadRequest},
		{"taken email, case and spaces", url, fmt.Sprintf(`{"code":%q,"email":"  U0@VELO.dev ","name":"Z","password":"password123"}`, codes[5]), http.StatusConflict},
		{"invite bad email", url, `{"code":"nosuch","email":"nope","name":"Z","password":"password123"}`, http.StatusBadRequest},
		{"invite malformed JSON", url, `{"code":`, http.StatusBadRequest},
		{"invite wrong types", url, `{"code":5,"email":true}`, http.StatusBadRequest},
		{"setup malformed JSON", ts.URL + "/api/auth/setup", `{bad`, http.StatusBadRequest},
		{"setup bad email", ts.URL + "/api/auth/setup", `{"email":"","name":"A","password":"password123"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		for i := 0; i < 6; i++ {
			if code, _, b := qaSIPost(t, tc.ep, "", tc.body); code != tc.want {
				t.Fatalf("%s #%d: %d %s, want %d", tc.name, i+1, code, b, tc.want)
			}
		}
	}
	if c, p, ok := qaIPWindow(srv, "ip:127.0.0.1"); ok && (c != 0 || p != 0) {
		t.Fatalf("IP window count %d pending %d, want nothing counted", c, p)
	}
	// The still-open invite (taken email above) is usable with a fresh email
	// and padded code.
	if code, _, b := qaSIPost(t, url, "", fmt.Sprintf(`{"code":" %s\n","email":"fresh@velo.dev","name":"F","password":"password123"}`, codes[5])); code != http.StatusCreated {
		t.Fatalf("padded valid code: %d %s", code, b)
	}
}

// The counter is shared with login in both directions; a correct login does
// not clear the IP, and Retry-After reflects the rest of the window.
func TestQASharedCounterWithLogin(t *testing.T) {
	ts, srv := newTestServer(t)
	qaAdminAndInvites(t, ts.URL, 0)
	now := qaFixedClock(srv)
	login := ts.URL + "/api/auth/login"
	for i := 0; i < 2; i++ {
		if code, _, _ := qaSIPost(t, login, "", `{"email":"admin@velo.dev","password":"wrong-wrong"}`); code != http.StatusUnauthorized {
			t.Fatalf("wrong login: %d", code)
		}
	}
	*now = now.Add(5 * time.Minute)
	if code, _, _ := qaSIPost(t, login, "", `{"email":"admin@velo.dev","password":"password123"}`); code != http.StatusOK {
		t.Fatalf("correct login: %d", code)
	}
	if code, _, _ := qaSIPost(t, ts.URL+"/api/auth/setup", "", `{"email":"b@velo.dev","name":"B","password":"password123"}`); code != http.StatusConflict {
		t.Fatalf("setup on installed server: %d", code)
	}
	for i := 0; i < 2; i++ {
		if code, _, _ := qaSIPost(t, ts.URL+"/api/auth/accept-invite", "", `{"code":"nosuch","email":"x@velo.dev","name":"X","password":"password123"}`); code != http.StatusNotFound {
			t.Fatalf("unknown code: %d", code)
		}
	}
	// 2 + 1 + 2 = 5 failures: the correct password is now refused.
	code, ra, _ := qaSIPost(t, login, "", `{"email":"admin@velo.dev","password":"password123"}`)
	if n, _ := strconv.Atoi(ra); code != http.StatusTooManyRequests || n != 601 {
		t.Fatalf("login after 5 shared failures: %d Retry-After %q, want 429 and 601 (10 min left + 1)", code, ra)
	}
	*now = now.Add(10 * time.Minute)
	if code, _, _ := qaSIPost(t, login, "", `{"email":"admin@velo.dev","password":"password123"}`); code != http.StatusOK {
		t.Fatalf("login after the window: %d", code)
	}
}

// With --trust-proxy the key is the last X-Forwarded-For address; without
// it, the header is ignored.
func TestQAThrottleKeysWithTrustProxy(t *testing.T) {
	bad := `{"code":"nosuch","email":"x@velo.dev","name":"X","password":"password123"}`
	t.Run("trusted", func(t *testing.T) {
		ts, srv := newTestServer(t)
		qaAdminAndInvites(t, ts.URL, 0)
		qaFixedClock(srv)
		srv.TrustProxy = true
		url := ts.URL + "/api/auth/accept-invite"
		for i := 0; i < 5; i++ {
			// The client forges a different first address each time.
			if code, _, _ := qaSIPost(t, url, fmt.Sprintf("10.0.0.%d, 203.0.113.7", i), bad); code != http.StatusNotFound {
				t.Fatalf("bad code %d: %d", i, code)
			}
		}
		if code, _, _ := qaSIPost(t, url, "198.51.100.1, 203.0.113.7", bad); code != http.StatusTooManyRequests {
			t.Fatalf("same last address: %d, want 429", code)
		}
		if code, _, _ := qaSIPost(t, ts.URL+"/api/auth/setup", "203.0.113.7:4444", `{"email":"b@velo.dev","name":"B","password":"password123"}`); code != http.StatusTooManyRequests {
			t.Fatalf("setup from same IP with port: %d, want 429", code)
		}
		if code, _, _ := qaSIPost(t, url, "203.0.113.8", bad); code != http.StatusNotFound {
			t.Fatalf("other client: %d, want 404", code)
		}
		if code, _, _ := qaSIPost(t, url, "", bad); code != http.StatusNotFound {
			t.Fatalf("proxy peer itself (no header): %d, want 404", code)
		}
	})
	t.Run("untrusted", func(t *testing.T) {
		ts, srv := newTestServer(t)
		qaAdminAndInvites(t, ts.URL, 0)
		qaFixedClock(srv)
		url := ts.URL + "/api/auth/accept-invite"
		for i := 0; i < 5; i++ {
			if code, _, _ := qaSIPost(t, url, fmt.Sprintf("203.0.113.%d", i), bad); code != http.StatusNotFound {
				t.Fatalf("bad code %d: %d", i, code)
			}
		}
		if code, _, _ := qaSIPost(t, url, "203.0.113.99", bad); code != http.StatusTooManyRequests {
			t.Fatalf("rotating X-Forwarded-For escaped the limit: %d, want 429", code)
		}
	})
}

// A panic inside the throttled call gives its place back.
func TestQAThrottledByIPPanicReleases(t *testing.T) {
	_, srv := newTestServer(t)
	qaFixedClock(srv)
	r, _ := http.NewRequest("POST", "/", nil)
	r.RemoteAddr = "192.0.2.1:1234"
	for i := 0; i < 10; i++ {
		func() {
			defer func() { _ = recover() }()
			rec := &qaDiscard{h: http.Header{}}
			_, _ = srv.throttledByIP(rec, r, errSentinelQA, func() error { panic("boom") })
		}()
	}
	if c, p, ok := qaIPWindow(srv, "ip:192.0.2.1"); ok && (c != 0 || p != 0) {
		t.Fatalf("after panics: count %d pending %d, want none", c, p)
	}
	rec := &qaDiscard{h: http.Header{}}
	if ok, err := srv.throttledByIP(rec, r, errSentinelQA, func() error { return nil }); !ok || err != nil {
		t.Fatalf("after panics: ok %v err %v", ok, err)
	}
}

var errSentinelQA = fmt.Errorf("qa sentinel")

type qaDiscard struct {
	h    http.Header
	code int
}

func (d *qaDiscard) Header() http.Header         { return d.h }
func (d *qaDiscard) Write(b []byte) (int, error) { return len(b), nil }
func (d *qaDiscard) WriteHeader(c int)           { d.code = c }
