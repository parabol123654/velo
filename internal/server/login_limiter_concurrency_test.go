package server

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
	"golang.org/x/crypto/bcrypt"
)

// Wrong passwords sent all at once must not all get past the limiter: the
// limit is checked and the attempt counted in one step, before bcrypt.
func TestConcurrentWrongLoginsAreLimited(t *testing.T) {
	// A real bcrypt cost keeps requests in flight long enough to overlap.
	t.Cleanup(db.SetPasswordCostForTests(bcrypt.DefaultCost))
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
	// Four failures, then a success: the success is not counted for the IP,
	// so one more failure is still checked (401) and the next is locked
	// out for the rest of the window.
	for i := 0; i < 4; i++ {
		call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"nope-nope"}`)
	}
	if code, _ := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"password123"}`); code != http.StatusOK {
		t.Fatalf("correct login after 4 failures: %d", code)
	}
	if code, _ := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"other@velo.dev","password":"nope-nope"}`); code != http.StatusUnauthorized {
		t.Fatalf("5th failure from the IP: %d, want 401", code)
	}
	req, _ := http.NewRequest("POST", ts.URL+"/api/auth/login", strings.NewReader(`{"email":"other@velo.dev","password":"nope-nope"}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if ra, _ := strconv.Atoi(resp.Header.Get("Retry-After")); resp.StatusCode != http.StatusTooManyRequests || ra < 890 || ra > 901 {
		t.Fatalf("6th failure: %d Retry-After %q, want 429 and about 900 s", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
}

// An attempt still being checked holds its place only while it is checked:
// at the limit, the next attempt waits a second, not the whole window.
func TestPendingAttemptsHoldBriefly(t *testing.T) {
	l := newLoginLimiter()
	for i := 0; i < 4; i++ {
		res, _ := l.reserve("ip")
		l.settle(res, true)
	}
	held, wait := l.reserve("ip")
	if wait != 0 {
		t.Fatalf("5th attempt refused: %v", wait)
	}
	if _, wait := l.reserve("ip"); wait != time.Second {
		t.Fatalf("while the 5th is checked: wait %v, want 1s", wait)
	}
	l.settle(held, false) // it was a success
	if _, wait := l.reserve("ip"); wait != 0 {
		t.Fatalf("after the success: wait %v, want none", wait)
	}
}

// Settling never touches a newer window than the one reserved in.
func TestSettleSkipsANewerWindow(t *testing.T) {
	l := newLoginLimiter()
	now := time.Now()
	l.now = func() time.Time { return now }
	old, _ := l.reserve("ip")
	now = now.Add(16 * time.Minute) // the window expired
	fresh, _ := l.reserve("ip")
	l.settle(fresh, true)
	l.settle(old, false)
	if w := l.fails["ip"]; w == nil || w.count != 1 || w.pending != 0 {
		t.Fatalf("window after settling: %+v, want count 1", w)
	}
}
