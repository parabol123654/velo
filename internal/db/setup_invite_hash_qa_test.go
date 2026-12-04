package db

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countHashesQA wraps generateHash with an atomic counter, safe for
// goroutines.
func countHashesQA(t *testing.T) *atomic.Int64 {
	var n atomic.Int64
	orig := generateHash
	generateHash = func(pw []byte, cost int) ([]byte, error) { n.Add(1); return orig(pw, cost) }
	t.Cleanup(func() { generateHash = orig })
	return &n
}

// Parallel first-admin setups: exactly one succeeds, every other is
// ErrConflict, and exactly one user exists.
func TestQAParallelCreateFirstAdmin(t *testing.T) {
	st := newTestStore(t)
	var wg sync.WaitGroup
	var ok, conflict, other atomic.Int64
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := st.CreateFirstAdmin(fmt.Sprintf("a%d@velo.local", i), "A", "secret123")
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, ErrConflict):
				conflict.Add(1)
			default:
				other.Add(1)
				t.Errorf("unexpected error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	users, err := st.ListUsers()
	if err != nil {
		t.Fatal(err)
	}
	if ok.Load() != 1 || conflict.Load() != 15 || len(users) != 1 || users[0].Role != "admin" {
		t.Fatalf("ok %d conflict %d other %d users %d", ok.Load(), conflict.Load(), other.Load(), len(users))
	}
}

// Parallel accepts of one code: exactly one user; the rest ErrValidation
// (used) and never an internal error.
func TestQAParallelAcceptInviteOneCode(t *testing.T) {
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := st.CreateInvite(admin.ID, "member", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var ok, used atomic.Int64
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := st.AcceptInvite(inv.Code, fmt.Sprintf("m%d@velo.local", i), "M", "secret123")
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, ErrValidation):
				used.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}(i)
	}
	wg.Wait()
	users, _ := st.ListUsers()
	if ok.Load() != 1 || used.Load() != 15 || len(users) != 2 {
		t.Fatalf("ok %d used %d users %d", ok.Load(), used.Load(), len(users))
	}
}

// Parallel accepts of different codes for one email: one user with that
// email, the rest ErrConflict, and the losing codes stay usable.
func TestQAParallelAcceptSameEmail(t *testing.T) {
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for i := 0; i < 8; i++ {
		inv, err := st.CreateInvite(admin.ID, "member", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		codes = append(codes, inv.Code)
	}
	var wg sync.WaitGroup
	var ok, conflict atomic.Int64
	for i, c := range codes {
		wg.Add(1)
		go func(i int, c string) {
			defer wg.Done()
			// Vary case and spaces: they all normalize to one email.
			email := []string{"same@velo.local", " SAME@velo.local", "Same@Velo.Local "}[i%3]
			_, err := st.AcceptInvite(c, email, "S", "secret123")
			switch {
			case err == nil:
				ok.Add(1)
			case errors.Is(err, ErrConflict):
				conflict.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}(i, c)
	}
	wg.Wait()
	if ok.Load() != 1 || conflict.Load() != 7 {
		t.Fatalf("ok %d conflict %d", ok.Load(), conflict.Load())
	}
	invs, _ := st.ListInvites()
	usedN := 0
	for _, inv := range invs {
		if inv.UsedBy != nil {
			usedN++
		}
	}
	if usedN != 1 {
		t.Fatalf("%d invites marked used, want 1", usedN)
	}
}

// Unknown codes sent in parallel never reach bcrypt; neither do codes that
// differ from a real one only in case, and a padded real code is accepted.
func TestQAUnknownCodesNeverHash(t *testing.T) {
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := st.CreateInvite(admin.ID, "member", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	hashes := countHashesQA(t)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			code := fmt.Sprintf("bad%d", i)
			if i == 0 {
				code = strings.ToUpper(inv.Code)
			}
			if code == inv.Code {
				return // the code has no letters; nothing to test for case
			}
			if _, err := st.AcceptInvite(code, "x@velo.local", "X", "secret123"); !errors.Is(err, ErrNotFound) {
				t.Errorf("code %q: %v, want ErrNotFound", code, err)
			}
			if _, err := st.CreateFirstAdmin("y@velo.local", "Y", "secret123"); !errors.Is(err, ErrConflict) {
				t.Errorf("setup: %v, want ErrConflict", err)
			}
		}(i)
	}
	wg.Wait()
	if n := hashes.Load(); n != 0 {
		t.Fatalf("bcrypt ran %d times for refused requests, want 0", n)
	}
	if _, err := st.AcceptInvite("\t "+inv.Code+" \n", "x@velo.local", "X", "secret123"); err != nil || hashes.Load() != 1 {
		t.Fatalf("padded code: %v, %d hashes", err, hashes.Load())
	}
}
