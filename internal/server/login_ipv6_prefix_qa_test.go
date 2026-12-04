package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// QA for counting IPv6 login failures by /64 (SPEC Login throttling).

const qaWrongCreds = `{"email":"admin@velo.dev","password":"wrong"}`

// qaFail5 makes five failed logins from the given peers in turn and fails the
// test if any of them is not a plain 401.
func qaFail5(t *testing.T, srv *Server, peers ...string) {
	t.Helper()
	for i := 0; i < 5; i++ {
		p := peers[i%len(peers)]
		if c := qaServe(srv, "/api/auth/login", p, qaWrongCreds).Code; c != http.StatusUnauthorized {
			t.Fatalf("failure %d from %s: %d, want 401", i+1, p, c)
		}
	}
}

// The last address of one /64 and the first of the next are different
// clients, in both directions, and every address inside the locked /64 is
// locked, whichever end it is at.
func TestQALoginIPv6PrefixBoundaries(t *testing.T) {
	cases := []struct{ locked, inside, next string }{
		{"[2001:db8:1:2::]:1", "[2001:db8:1:2:ffff:ffff:ffff:ffff]:1", "[2001:db8:1:3::]:1"},
		{"[2001:db8:1:2:ffff:ffff:ffff:ffff]:1", "[2001:db8:1:2::]:1", "[2001:db8:1:1:ffff:ffff:ffff:ffff]:1"},
		// carry across the 48th bit
		{"[2001:db8:1:ffff:8000::1]:1", "[2001:db8:1:ffff::]:1", "[2001:db8:2::]:1"},
		// a /64 whose bits 63/64 are the only difference
		{"[2001:db8::1]:1", "[2001:db8::7fff:ffff:ffff:ffff]:1", "[2001:db8:0:1::]:1"},
	}
	for _, tc := range cases {
		t.Run(tc.locked, func(t *testing.T) {
			srv := qaPeerSetupAdmin(t)
			qaFail5(t, srv, tc.locked)
			if c := qaServe(srv, "/api/auth/login", tc.inside, qaAdminCreds).Code; c != http.StatusTooManyRequests {
				t.Errorf("%s inside the locked /64: %d, want 429", tc.inside, c)
			}
			if c := qaServe(srv, "/api/auth/login", tc.next, qaAdminCreds).Code; c != http.StatusOK {
				t.Errorf("%s in the neighbouring /64: %d, want 200", tc.next, c)
			}
		})
	}
}

// Spellings of addresses in one /64 share the counter: upper case, leading
// zeros, a zone on a global address, and a peer given without a port.
func TestQALoginIPv6PrefixSpellings(t *testing.T) {
	srv := qaPeerSetupAdmin(t)
	qaFail5(t, srv,
		"[2001:db8:a:b::1]:1",
		"[2001:DB8:A:B::2]:2",
		"[2001:0db8:000a:000b:0:0:0:3]:3",
		"[2001:db8:a:b::4%eth0]:4",
		"[2001:db8:a:b:1:2:3:4]:5")
	for _, p := range []string{"[2001:db8:a:b::ff]:9", "[2001:db8:a:b:dead:beef::%25x]:9", "2001:db8:a:b::77", "[2001:db8:a:b::88]"} {
		if c := qaServe(srv, "/api/auth/login", p, qaAdminCreds).Code; c != http.StatusTooManyRequests {
			t.Errorf("%s: %d, want 429 (same /64)", p, c)
		}
	}
	if c := qaServe(srv, "/api/auth/login", "[2001:db8:a:c::1]:1", qaAdminCreds).Code; c != http.StatusOK {
		t.Errorf("another /64: %d, want 200", c)
	}
}

// With --trust-proxy the last X-Forwarded-For entry is counted by /64 too,
// whatever port, brackets or zone it carries, and earlier client-supplied
// entries do not matter.
func TestQAForwardedForIPv6By64(t *testing.T) {
	srv := qaPeerSetupAdmin(t)
	srv.TrustProxy = true
	const peer = "192.0.2.200:1" // the proxy
	for i, xff := range []string{
		"2001:db8:5:6::1",
		"[2001:db8:5:6::2]:443",
		"[2001:db8:5:6::3]",
		"2001:db8:5:6::4%eth0",
		"[2001:db8:5:6::5%25eth0]:1",
	} {
		if c := qaServe(srv, "/api/auth/login", peer, qaWrongCreds, "203.0.113.1, "+xff).Code; c != http.StatusUnauthorized {
			t.Fatalf("failure %d (%q): %d, want 401", i+1, xff, c)
		}
	}
	for _, xff := range []string{"2001:db8:5:6:ffff::1", "[2001:db8:5:6::abc]:8443", "9.9.9.9, 2001:DB8:5:6::1"} {
		if c := qaServe(srv, "/api/auth/login", peer, qaAdminCreds, xff).Code; c != http.StatusTooManyRequests {
			t.Errorf("XFF %q in the locked /64: %d, want 429", xff, c)
		}
	}
	// Forging an earlier entry does not help; the proxy-appended one counts.
	if c := qaServe(srv, "/api/auth/login", peer, qaAdminCreds, "2001:db8:9::1, 2001:db8:5:6::9").Code; c != http.StatusTooManyRequests {
		t.Errorf("forged earlier entry escaped: %d, want 429", c)
	}
	// The proxy itself and a client in the next /64 are unaffected.
	if c := qaServe(srv, "/api/auth/login", peer, qaAdminCreds, "2001:db8:5:7::1").Code; c != http.StatusOK {
		t.Errorf("next /64 via proxy: %d, want 200", c)
	}
	if c := qaServe(srv, "/api/auth/login", peer, qaAdminCreds).Code; c != http.StatusOK {
		t.Errorf("proxy without XFF: %d, want 200", c)
	}
}

// Refused setups and unknown invite codes from different addresses in one
// /64 count in the same counter as wrong passwords, and lock all three
// endpoints for the whole /64 but not the next one.
func TestQASetupAndInviteCountedBy64(t *testing.T) {
	srv := qaPeerSetupAdmin(t)
	reqs := []struct{ path, body string }{
		{"/api/auth/setup", `{"email":"x@velo.dev","name":"X","password":"password123"}`},
		{"/api/auth/accept-invite", `{"code":"nope","email":"y@velo.dev","name":"Y","password":"password123"}`},
	}
	for i := 0; i < 5; i++ {
		r := reqs[i%2]
		peer := fmt.Sprintf("[2001:db8:77:1::%x]:%d", i+1, 1000+i)
		if c := qaServe(srv, r.path, peer, r.body).Code; c == http.StatusTooManyRequests || c < 400 {
			t.Fatalf("attempt %d %s from %s: %d, want a refusal other than 429", i+1, r.path, peer, c)
		}
	}
	for _, r := range append(reqs, struct{ path, body string }{"/api/auth/login", qaAdminCreds}) {
		if c := qaServe(srv, r.path, "[2001:db8:77:1:abcd::1]:1", r.body).Code; c != http.StatusTooManyRequests {
			t.Errorf("%s from the locked /64: %d, want 429", r.path, c)
		}
	}
	if c := qaServe(srv, "/api/auth/login", "[2001:db8:77:2::1]:1", qaAdminCreds).Code; c != http.StatusOK {
		t.Errorf("login from the next /64: %d, want 200", c)
	}
	// Same through the proxy.
	srv.TrustProxy = true
	for i := 0; i < 5; i++ {
		r := reqs[i%2]
		if c := qaServe(srv, r.path, "192.0.2.200:1", r.body, fmt.Sprintf("[2001:db8:88:1::%x]:443", i+1)).Code; c == http.StatusTooManyRequests {
			t.Fatalf("proxied attempt %d: 429 too early", i+1)
		}
	}
	if c := qaServe(srv, "/api/auth/accept-invite", "192.0.2.200:1", reqs[1].body, "2001:db8:88:1:ffff::").Code; c != http.StatusTooManyRequests {
		t.Errorf("proxied accept-invite from the locked /64: %d, want 429", c)
	}
}

// A successful login from one address of a /64 neither resets the failures
// counted for that /64 nor is counted as one: four failures, a success from
// another address in it, then one more failure locks it.
func TestQASuccessDoesNotResetOwn64(t *testing.T) {
	srv := qaPeerSetupAdmin(t)
	for i := 1; i <= 4; i++ {
		if c := qaServe(srv, "/api/auth/login", fmt.Sprintf("[2001:db8:42::%x]:1", i), qaWrongCreds).Code; c != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i, c)
		}
	}
	for i := 0; i < 3; i++ {
		if c := qaServe(srv, "/api/auth/login", "[2001:db8:42::aaaa]:1", qaAdminCreds).Code; c != http.StatusOK {
			t.Fatalf("success %d with 4 failures counted: %d, want 200", i+1, c)
		}
	}
	if c := qaServe(srv, "/api/auth/login", "[2001:db8:42::5]:1", qaWrongCreds).Code; c != http.StatusUnauthorized {
		t.Fatalf("5th failure: %d, want 401", c)
	}
	if c := qaServe(srv, "/api/auth/login", "[2001:db8:42::aaaa]:1", qaAdminCreds).Code; c != http.StatusTooManyRequests {
		t.Fatalf("after 5 failures (successes in between): %d, want 429", c)
	}
	// Successes in a neighbouring /64 did not touch it, and it is not locked.
	if c := qaServe(srv, "/api/auth/login", "[2001:db8:42:0:1::1]:1", qaAdminCreds).Code; c != http.StatusTooManyRequests {
		t.Fatalf("2001:db8:42:0:1::1 is in the same /64 (2001:db8:42::/64): %d, want 429", c)
	}
	if c := qaServe(srv, "/api/auth/login", "[2001:db8:42:1::1]:1", qaAdminCreds).Code; c != http.StatusOK {
		t.Fatalf("next /64: %d, want 200", c)
	}
}

// IPv4 forms stay counted per address: the mapped form in hex, and IPv4
// neighbours that would share a /64 if IPv4 were mapped and masked.
func TestQAIPv4MappedNotMasked(t *testing.T) {
	srv := qaPeerSetupAdmin(t)
	qaFail5(t, srv, "[::ffff:c000:209]:1", "[::FFFF:192.0.2.9]:2")
	if c := qaServe(srv, "/api/auth/login", "192.0.2.9:1", qaAdminCreds).Code; c != http.StatusTooManyRequests {
		t.Errorf("plain IPv4 after its mapped forms failed: %d, want 429", c)
	}
	for _, p := range []string{"192.0.2.10:1", "[::ffff:192.0.2.10]:1", "10.0.0.1:1", "[::ffff:1.2.3.4]:1"} {
		if c := qaServe(srv, "/api/auth/login", p, qaAdminCreds).Code; c != http.StatusOK {
			t.Errorf("%s: %d, want 200 (separate IPv4 client)", p, c)
		}
	}
}

// Many goroutines on distinct addresses in one /64, each a new address,
// get at most 5 password checks between them; the owner in another /64,
// signing in one attempt at a time (several at once from one /64 can get the
// short "still being checked" 429 by design), is never refused during the
// burst. Run with -race.
func TestQAConcurrentRotationIn64(t *testing.T) {
	srv := qaPeerSetupAdmin(t)
	var wg sync.WaitGroup
	var mu sync.Mutex
	checked := 0
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := qaServe(srv, "/api/auth/login", fmt.Sprintf("[2001:db8:dead:beef:%x::%x]:%d", i, i*7+1, 2000+i), qaWrongCreds)
			mu.Lock()
			defer mu.Unlock()
			if rec.Code != http.StatusTooManyRequests {
				checked++
			}
		}(i)
	}
	ownerDone := make(chan []int)
	go func() {
		var bad []int
		for i := 0; i < 20; i++ {
			if c := qaServe(srv, "/api/auth/login", fmt.Sprintf("[2001:db8:dead:bef0::%x]:1", i+1), qaAdminCreds).Code; c != http.StatusOK {
				bad = append(bad, c)
			}
		}
		ownerDone <- bad
	}()
	wg.Wait()
	if bad := <-ownerDone; len(bad) > 0 {
		t.Errorf("owner in another /64 refused: %v", bad)
	}
	if checked > 5 {
		t.Fatalf("rotating within one /64 got %d checks, want at most 5", checked)
	}
	if c := qaServe(srv, "/api/auth/login", "[2001:db8:dead:beef:ffff::1]:1", qaAdminCreds).Code; c != http.StatusTooManyRequests && checked == 5 {
		t.Fatalf("after 5 failures the /64 is not locked: %d", c)
	}
}

// Odd IPv6 forms: this records which keys they get, so the report can say
// which forms collapse many IPv4 clients into one counter. It asserts only
// what SPEC promises (a /64 key for IPv6, the address for IPv4-mapped).
func TestQALoginKeyOddForms(t *testing.T) {
	srv := &Server{}
	key := func(peer string) string {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = peer
		return srv.loginKey(r)
	}
	// Promised by SPEC: IPv4-mapped by address, IPv6 by /64, zone ignored,
	// a host that is not an address left as it is.
	want := map[string]string{
		"[::ffff:192.0.2.1]:1":       "ip:192.0.2.1",
		"[2001:db8::1]:1":            "ip:2001:db8::/64",
		"[fe80::1%eth0]:1":           "ip:fe80::/64",
		"not-an-address":             "ip:not-an-address",
		"[2001:db8::1%25weird%zz]:1": "ip:2001:db8::/64",
		"[2002:c000:201:1::1]:1":     "ip:2002:c000:201:1::/64",
	}
	for peer, k := range want {
		if got := key(peer); got != k {
			t.Errorf("%s: key %q, want %q", peer, got, k)
		}
	}
	// Forms that embed an IPv4 address or are special: logged only. Several
	// IPv4 clients written in them share one key (see the QA report).
	for _, peer := range []string{
		"[::]:1", "[::1]:1",
		"[::192.0.2.1]:1", "[::198.51.100.7]:1", // IPv4-compatible (deprecated)
		"[::ffff:0:192.0.2.1]:1",                              // IPv4-translated (SIIT)
		"[64:ff9b::192.0.2.1]:1", "[64:ff9b::198.51.100.7]:1", // NAT64 well-known prefix
		"[2001:0:4136:e378:8000:63bf:3fff:fdd2]:1", // Teredo
	} {
		t.Logf("%-45s -> %s", peer, key(peer))
	}
}
