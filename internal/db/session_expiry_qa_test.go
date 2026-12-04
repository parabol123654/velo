package db

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// QA tests for DeleteExpiredSessions. Expiry is set an hour away from now so
// a clock that steps by seconds cannot change the outcome.

func countSessions(t *testing.T, st *Store) int {
	t.Helper()
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestQADeleteExpiredSessionsEmpty(t *testing.T) {
	st := newTestStore(t)
	n, err := st.DeleteExpiredSessions()
	if err != nil || n != 0 {
		t.Fatalf("empty table: deleted %d, %v", n, err)
	}
}

// A few thousand sessions with mixed expiry, some of a disabled user: only
// the expired ones go, exactly once, and every live one still signs in.
func TestQADeleteExpiredSessionsManyMixed(t *testing.T) {
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateUserDirect("dev@velo.dev", "Dev", "secret123", "member")
	if err != nil {
		t.Fatal(err)
	}
	const total = 3000
	var live []string
	expired := 0
	tx, err := st.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i := 0; i < total; i++ {
		uid := admin.ID
		if i%3 == 0 {
			uid = other.ID
		}
		raw := fmt.Sprintf("vs_qa%06d", i)
		exp := now.Add(time.Hour)
		if i%2 == 0 {
			exp = now.Add(-time.Hour - time.Duration(i)*time.Second)
			expired++
		} else {
			live = append(live, raw)
		}
		if _, err := tx.Exec(`INSERT INTO sessions (token_hash, user_id, expires_at, created_at) VALUES (?, ?, ?, ?)`,
			hashToken(raw), uid, exp, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// Disable "other" behind the store's back: its sessions stay in the
	// table; the live ones are not this function's business.
	if _, err := st.db.Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, now, other.ID); err != nil {
		t.Fatal(err)
	}

	n, err := st.DeleteExpiredSessions()
	if err != nil || n != int64(expired) {
		t.Fatalf("deleted %d, %v; want %d", n, err, expired)
	}
	if left := countSessions(t, st); left != total-expired {
		t.Fatalf("%d sessions left, want %d", left, total-expired)
	}
	var stillExpired int
	rows, err := st.db.Query(`SELECT expires_at FROM sessions`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var e time.Time
		if err := rows.Scan(&e); err != nil {
			t.Fatal(err)
		}
		if !e.After(now) {
			stillExpired++
		}
	}
	rows.Close()
	if stillExpired != 0 {
		t.Fatalf("%d expired sessions survived", stillExpired)
	}
	for i, raw := range live {
		_, err := st.GetUserBySession(raw)
		// Every third session belongs to the disabled user.
		var idx int
		fmt.Sscanf(raw, "vs_qa%06d", &idx)
		if idx%3 == 0 {
			if err == nil {
				t.Fatalf("disabled user's session %d signs in", i)
			}
			continue
		}
		if err != nil {
			t.Fatalf("live session %s lost: %v", raw, err)
		}
	}
	if n, err := st.DeleteExpiredSessions(); err != nil || n != 0 {
		t.Fatalf("second run deleted %d, %v; want 0", n, err)
	}
}

// DeleteExpiredSessions running alongside logins, session checks and other
// cleanups: each expired session is deleted exactly once, no live session
// is lost. Run with -race.
func TestQADeleteExpiredSessionsConcurrent(t *testing.T) {
	st := newTestStore(t)
	u, _ := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	const workers, per = 4, 50
	var deleted atomic.Int64
	var wg sync.WaitGroup
	liveCh := make(chan string, workers*per)
	errs := make(chan error, workers*per*4)
	for w := 0; w < workers; w++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			for i := 0; i < per; i++ {
				ttl := time.Hour
				if i%2 == 0 {
					ttl = -time.Hour
				}
				raw, _, err := st.CreateSession(u.ID, ttl)
				if err != nil {
					errs <- err
					continue
				}
				if ttl > 0 {
					liveCh <- raw
					if _, err := st.GetUserBySession(raw); err != nil {
						errs <- fmt.Errorf("fresh live session: %w", err)
					}
				}
			}
		}()
		go func() {
			defer wg.Done()
			for i := 0; i < per/5; i++ {
				n, err := st.DeleteExpiredSessions()
				if err != nil {
					errs <- err
				}
				deleted.Add(n)
			}
		}()
	}
	wg.Wait()
	close(errs)
	close(liveCh)
	for err := range errs {
		t.Error(err)
	}
	n, err := st.DeleteExpiredSessions()
	if err != nil {
		t.Fatal(err)
	}
	deleted.Add(n)
	if want := int64(workers * per / 2); deleted.Load() != want {
		t.Fatalf("deleted %d in total, want %d (each expired session once)", deleted.Load(), want)
	}
	if left := countSessions(t, st); left != workers*per/2 {
		t.Fatalf("%d sessions left, want %d", left, workers*per/2)
	}
	for raw := range liveCh {
		if _, err := st.GetUserBySession(raw); err != nil {
			t.Fatalf("live session lost: %v", err)
		}
	}
}
