package server

import (
	"fmt"
	"net/http"
	"testing"
)

// An IPv6 host owns a whole /64, so failed logins are counted per /64: new
// addresses in it do not reset the count, while a client in another /64 (the
// account's owner) still signs in. IPv4 clients stay counted by address.
func TestLoginLimitCountsIPv6By64(t *testing.T) {
	ts, srv := newTestServer(t)
	call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	srv.TrustProxy = true
	login := func(password, ip string) int {
		return post(t, http.DefaultClient, ts.URL+"/api/auth/login",
			`{"email":"admin@velo.dev","password":"`+password+`"}`,
			map[string]string{"X-Forwarded-For": ip}).StatusCode
	}

	for i := 1; i <= 5; i++ {
		if c := login("wrong", fmt.Sprintf("2001:db8:1:2::%x", i)); c != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d, want 401", i, c)
		}
	}
	if c := login("wrong", "2001:db8:1:2:ffff:ffff:ffff:ffff"); c != http.StatusTooManyRequests {
		t.Fatalf("a new address in the same /64: %d, want 429", c)
	}
	if c := login("password123", "2001:db8:1:3::1"); c != http.StatusOK {
		t.Fatalf("owner in another /64: %d, want 200", c)
	}
	// An IPv4-mapped address is the same client as the plain IPv4 one.
	for i := 0; i < 5; i++ {
		login("wrong", "::ffff:192.0.2.9")
	}
	if c := login("password123", "192.0.2.9"); c != http.StatusTooManyRequests {
		t.Fatalf("IPv4 after its mapped form failed: %d, want 429", c)
	}
	// IPv4 neighbors are separate clients (NAT, offices), as before.
	for i := 0; i < 5; i++ {
		login("wrong", "198.51.100.1")
	}
	if c := login("password123", "198.51.100.2"); c != http.StatusOK {
		t.Fatalf("IPv4 neighbor: %d, want 200", c)
	}
}

// A link-local peer arrives with a zone ("[fe80::1%eth0]:port"); the zone
// must not make each address a client of its own.
func TestLoginLimitZonedPeerCountedBy64(t *testing.T) {
	srv := qaPeerSetupAdmin(t)
	for i := 1; i <= 5; i++ {
		qaServe(srv, "/api/auth/login", fmt.Sprintf("[fe80::%x%%eth0]:4000", i), `{"email":"admin@velo.dev","password":"wrong"}`)
	}
	if c := qaServe(srv, "/api/auth/login", "[fe80::ff%eth0]:4000", qaAdminCreds).Code; c != http.StatusTooManyRequests {
		t.Fatalf("new link-local address after 5 failures in its /64: %d, want 429", c)
	}
}

// Behind a NAT64 translator (64:ff9b::/96) each IPv4 client keeps its own
// counter: the /64 would put every IPv4 user in one.
func TestLoginLimitNAT64ByIPv4(t *testing.T) {
	srv := qaPeerSetupAdmin(t)
	for i := 0; i < 5; i++ {
		qaServe(srv, "/api/auth/login", "[64:ff9b::192.0.2.1]:4000", `{"email":"admin@velo.dev","password":"wrong"}`)
	}
	if c := qaServe(srv, "/api/auth/login", "[64:ff9b::198.51.100.7]:4000", qaAdminCreds).Code; c != http.StatusOK {
		t.Fatalf("another IPv4 client through NAT64: %d, want 200", c)
	}
	if c := qaServe(srv, "/api/auth/login", "192.0.2.1:4000", qaAdminCreds).Code; c != http.StatusTooManyRequests {
		t.Fatalf("the same IPv4 client without NAT64: %d, want 429", c)
	}
}
