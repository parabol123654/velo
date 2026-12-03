package server

import (
	"fmt"
	"net/http"
	"testing"
)

// Failed logins for an email from other clients never lock out its owner:
// only the client's own IP is counted, so an attacker cannot keep the admin
// from signing in (former Known gap "Five wrong passwords lock an email out").
func TestCorrectPasswordNotLockedByOtherIPsFailures(t *testing.T) {
	ts, srv := newTestServer(t)
	call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	srv.TrustProxy = true
	login := func(password, ip string) int {
		return post(t, http.DefaultClient, ts.URL+"/api/auth/login",
			`{"email":"admin@velo.dev","password":"`+password+`"}`,
			map[string]string{"X-Forwarded-For": ip}).StatusCode
	}

	// Ten attackers, one wrong password each: every attempt is checked.
	for i := 1; i <= 10; i++ {
		if c := login("wrong", fmt.Sprintf("198.51.100.%d", i)); c != http.StatusUnauthorized {
			t.Fatalf("wrong password from attacker %d: %d, want 401", i, c)
		}
	}
	if c := login("password123", "203.0.113.5"); c != http.StatusOK {
		t.Fatalf("owner from their own IP after others' failures: %d, want 200", c)
	}

	// One attacker is still locked after five failures of its own.
	for i := 0; i < 5; i++ {
		login("wrong", "198.51.100.200")
	}
	if c := login("password123", "198.51.100.200"); c != http.StatusTooManyRequests {
		t.Fatalf("locked client with the right password: %d, want 429", c)
	}
}
