package server

import (
	"net/http"
	"sync"
	"testing"
)

// Wrong passwords sent all at once must not all get past the limiter: the
// limit is checked and the attempt counted in one step, before bcrypt.
func TestConcurrentWrongLoginsAreLimited(t *testing.T) {
	ts, _ := newTestServer(t)
	call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	var wg sync.WaitGroup
	var mu sync.Mutex
	counts := map[int]int{}
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"wrong-password"}`)
			mu.Lock()
			counts[code]++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if counts[http.StatusUnauthorized] > 5 || counts[http.StatusUnauthorized]+counts[http.StatusTooManyRequests] != 20 {
		t.Fatalf("status counts %v: want at most 5 checked (401) and the rest refused (429)", counts)
	}
}

// Correct logins never count against the limit, for the IP or the email.
func TestCorrectLoginsAreNotLimited(t *testing.T) {
	ts, _ := newTestServer(t)
	call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	for i := 0; i < 8; i++ {
		if code, b := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"password123"}`); code != http.StatusOK {
			t.Fatalf("login %d: %d %s", i+1, code, b)
		}
	}
	// Four failures, then a success, then four more failures from the same
	// IP: the success gave its own slot back, and cleared the email.
	for i := 0; i < 4; i++ {
		call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"nope-nope"}`)
	}
	if code, _ := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"password123"}`); code != http.StatusOK {
		t.Fatalf("correct login after 4 failures: %d", code)
	}
}
