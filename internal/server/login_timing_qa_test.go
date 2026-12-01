package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA: over HTTP, an unknown email, a disabled account (even with its right
// password) and a wrong password get the same status and body, so the response
// does not reveal which emails exist.
func TestQALoginRefusalsLookAlike(t *testing.T) {
	ts, srv := newTestServer(t)
	admin, err := srv.store.CreateFirstAdmin("admin@velo.dev", "Admin", "password123")
	if err != nil {
		t.Fatal(err)
	}
	off, err := srv.store.CreateUserDirect("off@velo.dev", "Off", "password123", "member")
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := srv.store.UpdateUser(admin.ID, off.ID, db.UpdateUserInput{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("p", 200)
	bodies := map[string]string{
		"wrong password":        `{"email":"admin@velo.dev","password":"wrong-one"}`,
		"unknown email":         `{"email":"nobody@velo.dev","password":"password123"}`,
		"disabled, right pw":    `{"email":"off@velo.dev","password":"password123"}`,
		"disabled, upper case":  `{"email":" OFF@VELO.DEV ","password":"password123"}`,
		"known, 200-byte pw":    `{"email":"admin@velo.dev","password":"` + long + `"}`,
		"unknown, 200-byte pw":  `{"email":"nobody2@velo.dev","password":"` + long + `"}`,
		"unknown, empty fields": `{"email":"","password":""}`,
	}
	var want string
	for name, b := range bodies {
		srv.logins = newLoginLimiter() // keep the per-IP lock out of this test
		code, got := call(t, "POST", ts.URL+"/api/auth/login", "", b)
		if code != http.StatusUnauthorized {
			t.Errorf("%s: %d %s, want 401", name, code, got)
			continue
		}
		if want == "" {
			want = got
		} else if got != want {
			t.Errorf("%s: body %q differs from %q", name, got, want)
		}
	}
	srv.logins = newLoginLimiter()
	if code, b := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"  Admin@Velo.Dev ","password":"password123"}`); code != http.StatusOK {
		t.Fatalf("right password, email in another case: %d %s", code, b)
	}
}

// QA: the per-email lock treats an unknown email like a known one, and case or
// spacing variants of an email share one counter.
func TestQALoginLockSameForUnknownAndKnownEmail(t *testing.T) {
	for _, email := range []string{"admin@velo.dev", "nobody@velo.dev"} {
		t.Run(email, func(t *testing.T) {
			ts, srv := newTestServer(t)
			if _, err := srv.store.CreateFirstAdmin("admin@velo.dev", "Admin", "password123"); err != nil {
				t.Fatal(err)
			}
			now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
			srv.logins.now = func() time.Time { return now }
			variants := []string{email, strings.ToUpper(email), " " + email + " "}
			var lastRetry string
			for i := 0; i < 6; i++ {
				// Clear the IP key each time so only the email key can lock.
				srv.logins.reset("ip:127.0.0.1")
				req, _ := http.NewRequest("POST", ts.URL+"/api/auth/login",
					strings.NewReader(`{"email":"`+variants[i%3]+`","password":"wrong-one"}`))
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				want := http.StatusUnauthorized
				if i == 5 {
					want = http.StatusTooManyRequests
					lastRetry = resp.Header.Get("Retry-After")
				}
				if resp.StatusCode != want {
					t.Fatalf("attempt %d (%q): %d, want %d", i+1, variants[i%3], resp.StatusCode, want)
				}
			}
			if lastRetry != "901" {
				t.Fatalf("Retry-After %q, want 901", lastRetry)
			}
		})
	}
}
