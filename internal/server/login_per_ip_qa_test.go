package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// qaServe sends one JSON POST straight to the handler with the given TCP
// peer (RemoteAddr) and X-Forwarded-For lines, so tests can play many peers
// without a proxy.
func qaServe(srv *Server, path, peer, body string, xff ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = peer
	for _, v := range xff {
		req.Header.Add("X-Forwarded-For", v)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func qaPeerSetupAdmin(t *testing.T) *Server {
	t.Helper()
	_, srv := newTestServer(t)
	if c := qaServe(srv, "/api/auth/setup", "192.0.2.1:1", qaAdminSetup).Code; c != http.StatusCreated {
		t.Fatalf("setup: %d", c)
	}
	return srv
}

// Without --trust-proxy: attackers on many TCP peers (IPv4 and IPv6, any
// port, forging X-Forwarded-For with the owner's address, any email
// spelling) never lock the owner out, while each attacker peer is locked.
func TestQAPeerSprayNeverLocksOwner(t *testing.T) {
	cases := []struct{ name, owner string }{
		{"ipv4", "203.0.113.5:40000"},
		{"ipv6", "[2001:db8::5]:40000"},
	}
	emails := []string{"admin@velo.dev", "ADMIN@velo.dev", " admin@velo.dev ", "Admin@Velo.Dev", "nobody@velo.dev"}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := qaPeerSetupAdmin(t)
			ownerIP := tc.owner[:strings.LastIndex(tc.owner, ":")]
			ownerIP = strings.Trim(ownerIP, "[]")
			// IPv6 attackers in /64s of their own: one /64 is one client.
			attackers := []string{"198.51.100.7", "2001:db8:0:6::6", "2001:db8:0:7::5:0", "::ffff:198.51.100.8"}
			for _, a := range attackers {
				for i := 0; i < 5; i++ {
					// a new source port each time: still the same peer
					peer := fmt.Sprintf("[%s]:%d", a, 50000+i)
					if !strings.Contains(a, ":") {
						peer = fmt.Sprintf("%s:%d", a, 50000+i)
					}
					body := `{"email":"` + emails[i] + `","password":"wrong"}`
					if c := qaServe(srv, "/api/auth/login", peer, body, ownerIP).Code; c != http.StatusUnauthorized {
						t.Fatalf("attacker %s attempt %d: %d, want 401", a, i+1, c)
					}
				}
				peer := fmt.Sprintf("[%s]:1", a)
				if !strings.Contains(a, ":") {
					peer = a + ":1"
				}
				rec := qaServe(srv, "/api/auth/login", peer, qaAdminCreds)
				if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
					t.Fatalf("attacker %s with the right password after 5 failures: %d Retry-After %q, want 429",
						a, rec.Code, rec.Header().Get("Retry-After"))
				}
			}
			for i := 0; i < 3; i++ {
				if c := qaServe(srv, "/api/auth/login", tc.owner, qaAdminCreds).Code; c != http.StatusOK {
					t.Fatalf("owner %s login %d after the spray: %d, want 200", tc.owner, i+1, c)
				}
			}
		})
	}
}

// With --trust-proxy every request comes from the proxy's peer address.
// Attackers forge the owner's address as the first X-Forwarded-For entry or
// as an earlier header line; only the last address (the one the proxy
// appended) counts, so the owner is never locked.
func TestQAProxySprayForgedEntriesNeverLockOwner(t *testing.T) {
	for _, owner := range []string{"203.0.113.5", "2001:db8::5"} {
		t.Run(owner, func(t *testing.T) {
			srv := qaPeerSetupAdmin(t)
			srv.TrustProxy = true
			const proxy = "10.0.0.1:443"
			bad := `{"email":"admin@velo.dev","password":"wrong"}`
			for n := 1; n <= 6; n++ {
				attacker := fmt.Sprintf("198.51.100.%d", n)
				forms := [][]string{
					{owner + ", " + attacker},
					{owner, attacker},
					{"[" + owner + "]:443, " + attacker + ":1234"},
					{"garbage, " + owner + ", " + attacker},
					{owner + "," + owner + "," + attacker},
				}
				for i, xff := range forms {
					if c := qaServe(srv, "/api/auth/login", proxy, bad, xff...).Code; c != http.StatusUnauthorized {
						t.Fatalf("attacker %s form %d %q: %d, want 401", attacker, i, xff, c)
					}
				}
				if c := qaServe(srv, "/api/auth/login", proxy, qaAdminCreds, attacker).Code; c != http.StatusTooManyRequests {
					t.Fatalf("attacker %s after 5 forged failures: %d, want 429", attacker, c)
				}
			}
			for _, xff := range [][]string{{owner}, {"[" + owner + "]:5555"}, {"1.1.1.1, " + owner}} {
				if c := qaServe(srv, "/api/auth/login", proxy, qaAdminCreds, xff...).Code; c != http.StatusOK {
					t.Fatalf("owner via %q after the spray: %d, want 200", xff, c)
				}
			}
		})
	}
}

// Wrong passwords for the owner's email fired concurrently from many IPs
// never refuse the owner's correct password from their own IP.
func TestQAConcurrentSprayOwnerStillLogsIn(t *testing.T) {
	srv := qaPeerSetupAdmin(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var bad []string
	for a := 0; a < 16; a++ {
		wg.Add(1)
		go func(a int) {
			defer wg.Done()
			for i := 0; i < 7; i++ {
				peer := fmt.Sprintf("198.51.100.%d:%d", a+1, 1000+i)
				qaServe(srv, "/api/auth/login", peer, `{"email":"admin@velo.dev","password":"wrong"}`)
			}
		}(a)
	}
	for o := 0; o < 4; o++ {
		wg.Add(1)
		go func(o int) {
			defer wg.Done()
			for i := 0; i < 3; i++ {
				rec := qaServe(srv, "/api/auth/login", fmt.Sprintf("203.0.113.5:%d", 2000+o*10+i), qaAdminCreds)
				if rec.Code != http.StatusOK {
					mu.Lock()
					bad = append(bad, fmt.Sprintf("owner %d/%d: %d", o, i, rec.Code))
					mu.Unlock()
				}
			}
		}(o)
	}
	wg.Wait()
	if len(bad) > 0 {
		t.Fatalf("owner refused during the spray: %v", bad)
	}
}

// A concurrent burst from one IP mixing wrong logins, refused setups and
// unknown invite codes gets at most 5 checks in total; afterwards the IP is
// locked on all three endpoints and other IPs are not.
func TestQAMixedEndpointsBurstOneIP(t *testing.T) {
	srv := qaPeerSetupAdmin(t)
	const peer = "198.51.100.77"
	reqs := []struct{ path, body string }{
		{"/api/auth/login", `{"email":"admin@velo.dev","password":"wrong"}`},
		{"/api/auth/setup", `{"email":"x@velo.dev","name":"X","password":"password123"}`},
		{"/api/auth/accept-invite", `{"code":"nope","email":"y@velo.dev","name":"Y","password":"password123"}`},
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	checked := 0
	codes := map[int]int{}
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			r := reqs[i%3]
			rec := qaServe(srv, r.path, fmt.Sprintf("%s:%d", peer, 3000+i), r.body)
			mu.Lock()
			defer mu.Unlock()
			codes[rec.Code]++
			if rec.Code != http.StatusTooManyRequests {
				checked++
			} else if ra := rec.Header().Get("Retry-After"); ra == "" {
				t.Errorf("429 without Retry-After on %s", r.path)
			}
		}(i)
	}
	wg.Wait()
	if checked > 5 {
		t.Fatalf("burst from one IP got %d checks, want at most 5 (codes %v)", checked, codes)
	}
	// Top up to exactly 5 failures in case some of the burst got the short
	// "still being checked" 429.
	for i := checked; i < 5; i++ {
		r := reqs[i%3]
		if c := qaServe(srv, r.path, peer+":9", r.body).Code; c == http.StatusTooManyRequests {
			t.Fatalf("top-up %d refused before 5 failures", i)
		}
	}
	for _, r := range append(reqs, struct{ path, body string }{"/api/auth/login", qaAdminCreds}) {
		rec := qaServe(srv, r.path, peer+":10", r.body)
		if rec.Code != http.StatusTooManyRequests {
			t.Errorf("%s from the locked IP: %d, want 429", r.path, rec.Code)
		}
		if ra := rec.Header().Get("Retry-After"); ra != "901" && ra != "900" {
			// ~15 minutes left; allow a second of slack
			t.Logf("%s Retry-After %q", r.path, ra)
		}
	}
	if c := qaServe(srv, "/api/auth/login", "203.0.113.5:1", qaAdminCreds).Code; c != http.StatusOK {
		t.Fatalf("owner from another IP: %d, want 200", c)
	}
}

// Requests that never reach the password check (bad JSON, unknown fields)
// are not counted, so they cannot lock anyone either.
func TestQAMalformedLoginsNotCounted(t *testing.T) {
	srv := qaPeerSetupAdmin(t)
	for i, body := range []string{"", "{", "[]", `{"email":1}`, `{"email":"a","password":"b","x":1}`, "null", `"s"`} {
		rec := qaServe(srv, "/api/auth/login", "198.51.100.3:1", body)
		if rec.Code == http.StatusOK || rec.Code == http.StatusTooManyRequests {
			t.Fatalf("malformed body %d %q: %d", i, body, rec.Code)
		}
	}
	if c := qaServe(srv, "/api/auth/login", "198.51.100.3:2", qaAdminCreds).Code; c != http.StatusOK {
		t.Fatalf("after malformed bodies: %d, want 200", c)
	}
}

// Fake clock: a lock from 5 failures ends exactly 15 minutes after the first
// failure, Retry-After counts down, a success inside the window neither
// resets nor extends it, and the other IP is never affected.
func TestQALockWindowWithFakeClock(t *testing.T) {
	srv := qaPeerSetupAdmin(t)
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now := start
	var mu sync.Mutex
	srv.logins.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	set := func(d time.Duration) { mu.Lock(); now = start.Add(d); mu.Unlock() }
	const peer = "198.51.100.9:1"
	bad := `{"email":"admin@velo.dev","password":"wrong"}`
	for i := 0; i < 4; i++ {
		set(time.Duration(i) * time.Minute)
		if c := qaServe(srv, "/api/auth/login", peer, bad).Code; c != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i+1, c)
		}
	}
	set(5 * time.Minute)
	if c := qaServe(srv, "/api/auth/login", peer, qaAdminCreds).Code; c != http.StatusOK {
		t.Fatalf("success with 4 failures: %d", c)
	}
	set(6 * time.Minute)
	if c := qaServe(srv, "/api/auth/login", peer, bad).Code; c != http.StatusUnauthorized {
		t.Fatalf("5th failure: %d", c)
	}
	for _, c := range []struct {
		at   time.Duration
		code int
		ra   string
	}{
		{6 * time.Minute, 429, "541"},
		{15*time.Minute - time.Second, 429, "2"},
		{15*time.Minute - time.Nanosecond, 429, "1"},
		{15 * time.Minute, 200, ""},
	} {
		set(c.at)
		rec := qaServe(srv, "/api/auth/login", peer, qaAdminCreds)
		if rec.Code != c.code || rec.Header().Get("Retry-After") != c.ra {
			t.Errorf("at %v: %d Retry-After %q, want %d %q", c.at, rec.Code, rec.Header().Get("Retry-After"), c.code, c.ra)
		}
		if oc := qaServe(srv, "/api/auth/login", "203.0.113.5:1", qaAdminCreds).Code; oc != http.StatusOK {
			t.Errorf("at %v owner on another IP: %d", c.at, oc)
		}
	}
}
