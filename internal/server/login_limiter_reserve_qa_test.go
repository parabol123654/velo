package server

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
	"golang.org/x/crypto/bcrypt"
)

type qaLoginResult struct {
	code  int
	retry int // Retry-After in seconds, -1 when absent
}

func qaLimLogin(t *testing.T, ts *httptest.Server, body string, xff string) qaLoginResult {
	t.Helper()
	req, _ := http.NewRequest("POST", ts.URL+"/api/auth/login", strings.NewReader(body))
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return qaLoginResult{}
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	ra := -1
	if h := resp.Header.Get("Retry-After"); h != "" {
		ra, _ = strconv.Atoi(h)
	}
	return qaLoginResult{resp.StatusCode, ra}
}

// qaBurst sends n logins at once; body and xff are chosen per request.
func qaBurst(t *testing.T, ts *httptest.Server, n int, body func(i int) string, xff func(i int) string) []qaLoginResult {
	t.Helper()
	out := make([]qaLoginResult, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			x := ""
			if xff != nil {
				x = xff(i)
			}
			out[i] = qaLimLogin(t, ts, body(i), x)
		}(i)
	}
	close(start)
	wg.Wait()
	return out
}

func qaSetupAdmin(t *testing.T) (*httptest.Server, *Server) {
	t.Helper()
	ts, srv := newTestServer(t)
	fixed := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC) // tests never depend on the wall clock
	srv.logins.now = func() time.Time { return fixed }
	if _, err := srv.store.CreateFirstAdmin("admin@velo.dev", "Admin", "password123"); err != nil {
		t.Fatal(err)
	}
	return ts, srv
}

// checkRefusal: a 429 carries either a short hold (1-2 s) or the rest of the
// window (about 900 s).
func checkRefusal(t *testing.T, r qaLoginResult) {
	t.Helper()
	if r.code != http.StatusTooManyRequests {
		return
	}
	if r.retry < 1 || r.retry > 901 {
		t.Errorf("429 with Retry-After %d", r.retry)
	}
}

const qaWrong = `{"email":"admin@velo.dev","password":"wrong-password"}`
const qaRight = `{"email":"admin@velo.dev","password":"password123"}`

// QA: several bursts of wrong passwords for one email from one IP: at most
// 5 are checked (401) in the window, every other one is 429.
func TestQAConcurrentWrongBurstsOneEmailOneIP(t *testing.T) {
	// A real bcrypt cost keeps requests in flight long enough to overlap.
	t.Cleanup(db.SetPasswordCostForTests(bcrypt.DefaultCost))
	ts, srv := qaSetupAdmin(t)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	srv.logins.now = func() time.Time { return now }
	checked := 0
	for round := 0; round < 4; round++ {
		for _, r := range qaBurst(t, ts, 15, func(int) string { return qaWrong }, nil) {
			switch r.code {
			case http.StatusUnauthorized:
				checked++
			case http.StatusTooManyRequests:
				checkRefusal(t, r)
			default:
				t.Errorf("unexpected status %d", r.code)
			}
		}
	}
	if checked > 5 {
		t.Fatalf("%d wrong passwords checked in one window, want at most 5", checked)
	}
	// Once all settle the key is locked for the window, not just held.
	for checked < 5 {
		if r := qaLimLogin(t, ts, qaWrong, ""); r.code == http.StatusUnauthorized {
			checked++
		}
	}
	r := qaLimLogin(t, ts, qaRight, "")
	if r.code != http.StatusTooManyRequests || r.retry < 899 || r.retry > 901 {
		t.Fatalf("correct password after 5 failures: %+v, want 429 about 900 s", r)
	}
}

// QA: one IP, many different emails at once: the IP key caps checks at 5.
func TestQAConcurrentWrongManyEmailsOneIP(t *testing.T) {
	// A real bcrypt cost keeps requests in flight long enough to overlap.
	t.Cleanup(db.SetPasswordCostForTests(bcrypt.DefaultCost))
	ts, _ := qaSetupAdmin(t)
	checked := 0
	for round := 0; round < 3; round++ {
		res := qaBurst(t, ts, 20, func(i int) string {
			return fmt.Sprintf(`{"email":"u%d-%d@velo.dev","password":"x"}`, round, i)
		}, nil)
		for _, r := range res {
			if r.code == http.StatusUnauthorized {
				checked++
			}
			checkRefusal(t, r)
		}
	}
	if checked > 5 {
		t.Fatalf("%d checked from one IP, want at most 5", checked)
	}
}

// QA: with TrustProxy, one email from many forwarded IPs at once: the email
// key caps checks at 5.
func TestQAConcurrentWrongOneEmailManyIPs(t *testing.T) {
	// A real bcrypt cost keeps requests in flight long enough to overlap.
	t.Cleanup(db.SetPasswordCostForTests(bcrypt.DefaultCost))
	ts, srv := qaSetupAdmin(t)
	srv.TrustProxy = true
	checked := 0
	for round := 0; round < 3; round++ {
		res := qaBurst(t, ts, 20, func(int) string { return qaWrong },
			func(i int) string { return fmt.Sprintf("10.%d.0.%d", round, i+1) })
		for _, r := range res {
			if r.code == http.StatusUnauthorized {
				checked++
			}
			checkRefusal(t, r)
		}
	}
	if checked > 5 {
		t.Fatalf("%d checked for one email, want at most 5", checked)
	}
	// Forwarded IPs used only once are not locked: a different email from a
	// fresh forwarded IP is still checked.
	if r := qaLimLogin(t, ts, `{"email":"other@velo.dev","password":"x"}`, "10.200.0.1"); r.code != http.StatusUnauthorized {
		t.Fatalf("other email from fresh IP: %+v, want 401", r)
	}
}

// QA: concurrent correct logins never count: each is 200 or a brief 429 hold,
// and afterwards no counter is left.
func TestQAConcurrentCorrectLogins(t *testing.T) {
	// A real bcrypt cost keeps requests in flight long enough to overlap.
	t.Cleanup(db.SetPasswordCostForTests(bcrypt.DefaultCost))
	ts, srv := qaSetupAdmin(t)
	for round := 0; round < 3; round++ {
		ok := 0
		for _, r := range qaBurst(t, ts, 15, func(int) string { return qaRight }, nil) {
			switch {
			case r.code == http.StatusOK:
				ok++
			case r.code == http.StatusTooManyRequests && r.retry >= 1 && r.retry <= 2:
			default:
				t.Errorf("correct login: %+v, want 200 or a 1-2 s hold", r)
			}
		}
		if ok == 0 {
			t.Errorf("round %d: no correct login got through", round)
		}
	}
	srv.logins.mu.Lock()
	n := len(srv.logins.fails)
	srv.logins.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d limiter entries left after correct logins only", n)
	}
	if r := qaLimLogin(t, ts, qaRight, ""); r.code != http.StatusOK {
		t.Fatalf("sequential correct login after the bursts: %+v", r)
	}
}

// QA: at the limit (4 failures), correct and wrong attempts at once: at most
// one more failure is counted, and the final state is consistent.
func TestQAMixedAtLimit(t *testing.T) {
	// A real bcrypt cost keeps requests in flight long enough to overlap.
	t.Cleanup(db.SetPasswordCostForTests(bcrypt.DefaultCost))
	for iter := 0; iter < 5; iter++ {
		ts, srv := qaSetupAdmin(t)
		for i := 0; i < 4; i++ {
			if r := qaLimLogin(t, ts, `{"email":"x@velo.dev","password":"x"}`, ""); r.code != http.StatusUnauthorized {
				t.Fatalf("setup failure %d: %+v", i, r)
			}
		}
		res := qaBurst(t, ts, 20, func(i int) string {
			if i%2 == 0 {
				return qaRight
			}
			return qaWrong
		}, nil)
		wrong401, ok := 0, 0
		for i, r := range res {
			switch r.code {
			case http.StatusOK:
				if i%2 != 0 {
					t.Errorf("wrong password got 200")
				}
				ok++
			case http.StatusUnauthorized:
				if i%2 == 0 {
					t.Errorf("right password got 401")
				}
				wrong401++
			case http.StatusTooManyRequests:
				checkRefusal(t, r)
			default:
				t.Errorf("status %d", r.code)
			}
		}
		if wrong401 > 1 {
			t.Fatalf("%d wrong checked after 4 failures, want at most 1", wrong401)
		}
		srv.logins.mu.Lock()
		w := srv.logins.fails["ip:127.0.0.1"]
		var count, pending int
		if w != nil {
			count, pending = w.count, w.pending
		}
		srv.logins.mu.Unlock()
		if pending != 0 || count != 4+wrong401 {
			t.Fatalf("ip window count %d pending %d, want %d and 0 (ok=%d)", count, pending, 4+wrong401, ok)
		}
	}
}

// QA: many goroutines reserving and settling on one limiter: never more than
// 5 hold a place at once, and every key ends with nothing pending.
func TestQALimiterReserveConcurrent(t *testing.T) {
	l := newLoginLimiter()
	var mu sync.Mutex
	inFlight, maxInFlight, failures := 0, 0, 0
	var wg sync.WaitGroup
	for g := 0; g < 50; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				res, wait := l.reserve("ip:a", fmt.Sprintf("email:%d", g%3))
				if wait > 0 {
					if wait != time.Second && wait < 14*time.Minute {
						t.Errorf("wait %v", wait)
					}
					continue
				}
				mu.Lock()
				inFlight++
				maxInFlight = max(maxInFlight, inFlight)
				mu.Unlock()
				failed := g%2 == 0
				mu.Lock()
				inFlight--
				if failed {
					failures++
				}
				mu.Unlock()
				l.settle(res, failed)
			}
		}(g)
	}
	wg.Wait()
	if maxInFlight > 5 || failures > 5 {
		t.Fatalf("max in flight %d, failures %d; want at most 5 each", maxInFlight, failures)
	}
	for k, w := range l.fails {
		if w.pending != 0 || w.count > 5 {
			t.Errorf("%s: %+v", k, *w)
		}
	}
}

// QA: Retry-After values with a fake clock: about 900 s right after the 5th
// failure, the rest of the window later, never 0, and gone at the end.
func TestQARetryAfterValues(t *testing.T) {
	ts, srv := qaSetupAdmin(t)
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	srv.logins.now = func() time.Time { return now }
	for i := 0; i < 5; i++ {
		qaLimLogin(t, ts, qaWrong, "")
	}
	for _, c := range []struct {
		after time.Duration
		want  int
	}{
		{0, 901},
		{10 * time.Minute, 301},
		{15*time.Minute - 1500*time.Millisecond, 2},
		{15*time.Minute - 100*time.Millisecond, 1},
	} {
		now = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC).Add(c.after)
		if r := qaLimLogin(t, ts, qaRight, ""); r.code != http.StatusTooManyRequests || r.retry != c.want {
			t.Errorf("at +%v: %+v, want 429 Retry-After %d", c.after, r, c.want)
		}
	}
	now = time.Date(2026, 1, 1, 12, 15, 0, 0, time.UTC)
	if r := qaLimLogin(t, ts, qaRight, ""); r.code != http.StatusOK {
		t.Fatalf("at the end of the window: %+v", r)
	}
}

// QA: the window expires while attempts are in flight. The new window starts
// clean, old reservations settle without touching it, and the new window
// still caps at 5.
func TestQAWindowExpiresWithAttemptsInFlight(t *testing.T) {
	l := newLoginLimiter()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	var old []reservation
	for i := 0; i < 3; i++ {
		res, _ := l.reserve("ip", "email:a")
		l.settle(res, true)
	}
	for i := 0; i < 2; i++ {
		res, wait := l.reserve("ip", "email:a")
		if wait != 0 {
			t.Fatalf("reserve %d: %v", i, wait)
		}
		old = append(old, res)
	}
	if _, wait := l.reserve("ip"); wait != time.Second {
		t.Fatalf("held: %v, want 1s", wait)
	}
	now = now.Add(15 * time.Minute)
	var fresh []reservation
	for i := 0; i < 5; i++ {
		res, wait := l.reserve("ip", "email:a")
		if wait != 0 {
			t.Fatalf("new window reserve %d: %v", i, wait)
		}
		fresh = append(fresh, res)
	}
	if _, wait := l.reserve("ip"); wait != time.Second {
		t.Fatalf("6th in new window: %v, want 1s hold", wait)
	}
	for _, r := range old {
		l.settle(r, true)
	}
	if w := l.fails["ip"]; w.count != 0 || w.pending != 5 {
		t.Fatalf("old settle touched the new window: %+v", *w)
	}
	for _, r := range fresh {
		l.settle(r, true)
	}
	if _, wait := l.reserve("ip"); wait != 15*time.Minute {
		t.Fatalf("after 5 new failures: %v, want 15m", wait)
	}
}

// QA: a store error (not a wrong password) gives every place back.
func TestQAStoreErrorGivesPlaceBack(t *testing.T) {
	ts, srv := qaSetupAdmin(t)
	if err := srv.store.Close(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		r := qaLimLogin(t, ts, qaWrong, "")
		if r.code == http.StatusUnauthorized || r.code == http.StatusTooManyRequests || r.code < 500 {
			t.Fatalf("attempt %d with a closed store: %+v, want 5xx", i, r)
		}
	}
	srv.logins.mu.Lock()
	defer srv.logins.mu.Unlock()
	if len(srv.logins.fails) != 0 {
		for k, w := range srv.logins.fails {
			t.Errorf("%s left: %+v", k, *w)
		}
	}
}

// QA: a panic inside the password check still settles the reservation.
func TestQAPanicGivesPlaceBack(t *testing.T) {
	ts, srv := qaSetupAdmin(t)
	real := srv.store
	srv.store = &db.Store{} // no database: AuthenticatePassword panics
	for i := 0; i < 7; i++ {
		req, _ := http.NewRequest("POST", ts.URL+"/api/auth/login", strings.NewReader(qaWrong))
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	srv.store = real
	srv.logins.mu.Lock()
	n := len(srv.logins.fails)
	srv.logins.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d limiter entries left after panics", n)
	}
	if r := qaLimLogin(t, ts, qaRight, ""); r.code != http.StatusOK {
		t.Fatalf("login after panics: %+v", r)
	}
}

// QA: a disabled account and an unknown email count failures exactly like a
// wrong password (same lock after 5), so the limiter does not reveal which
// emails exist or are disabled.
func TestQADisabledAndUnknownLockAlike(t *testing.T) {
	for _, body := range []string{
		qaWrong,
		`{"email":"off@velo.dev","password":"password123"}`,
		`{"email":"nobody@velo.dev","password":"password123"}`,
	} {
		ts, srv := qaSetupAdmin(t)
		admin, _ := srv.store.AuthenticatePassword("admin@velo.dev", "password123")
		off, err := srv.store.CreateUserDirect("off@velo.dev", "Off", "password123", "member")
		if err != nil {
			t.Fatal(err)
		}
		yes := true
		if _, err := srv.store.UpdateUser(admin.ID, off.ID, db.UpdateUserInput{Disabled: &yes}); err != nil {
			t.Fatal(err)
		}
		var got []int
		for _, r := range qaBurst(t, ts, 12, func(int) string { return body }, nil) {
			got = append(got, r.code)
			checkRefusal(t, r)
		}
		n401 := 0
		for _, c := range got {
			if c == http.StatusUnauthorized {
				n401++
			}
		}
		if n401 > 5 || n401 == 0 {
			t.Errorf("%s: statuses %v", body, got)
		}
		for n401 < 5 {
			if r := qaLimLogin(t, ts, body, ""); r.code == http.StatusUnauthorized {
				n401++
			}
		}
		if r := qaLimLogin(t, ts, body, ""); r.code != http.StatusTooManyRequests || r.retry < 899 {
			t.Errorf("%s: 6th: %+v, want 429 about 900 s", body, r)
		}
	}
}

// QA: memory stays bounded by expiry under many distinct keys, and in-flight
// windows are never pruned.
func TestQAManyKeysPrune(t *testing.T) {
	l := newLoginLimiter()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }
	held, _ := l.reserve("ip:held")
	for i := 0; i < 12000; i++ {
		res, _ := l.reserve(fmt.Sprintf("ip:%d", i))
		l.settle(res, true)
	}
	if len(l.fails) != 12001 {
		t.Fatalf("%d entries, want 12001", len(l.fails))
	}
	now = now.Add(16 * time.Minute)
	res, _ := l.reserve("ip:new")
	if len(l.fails) != 2 {
		t.Fatalf("%d entries after prune, want 2 (held + new)", len(l.fails))
	}
	l.settle(res, false)
	l.settle(held, true)
	// held's window expired; its settle must not crash and the entry it
	// counts into is the old one, which a later reserve replaces.
	if r, wait := l.reserve("ip:held"); wait != 0 || r == nil {
		t.Fatalf("held key after expiry: %v", wait)
	}
}

// QA: settling with no reservation (nil) is harmless.
func TestQASettleNil(t *testing.T) {
	l := newLoginLimiter()
	l.settle(nil, true)
	if len(l.fails) != 0 {
		t.Fatal("settle(nil) created entries")
	}
}
