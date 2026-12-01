package db

import (
	"errors"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// Login runs bcrypt whether or not the email has an enabled account, so its
// timing does not tell an attacker which emails exist.
func TestLoginComparesAHashForUnknownAndDisabledEmails(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	off, _ := st.CreateUserDirect("off@velo.local", "Off", "secret123", "member")
	yes := true
	if _, err := st.UpdateUser(admin.ID, off.ID, UpdateUserInput{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	compares := 0
	orig := compareHash
	compareHash = func(hash, pw []byte) error { compares++; return orig(hash, pw) }
	t.Cleanup(func() { compareHash = orig })

	for _, email := range []string{"admin@velo.local", "nobody@velo.local", "off@velo.local"} {
		compares = 0
		if _, err := st.AuthenticatePassword(email, "wrong-password"); !errors.Is(err, ErrUnauthorized) {
			t.Fatalf("%s: %v", email, err)
		}
		if compares != 1 {
			t.Fatalf("%s: %d bcrypt comparisons, want 1", email, compares)
		}
	}
	if _, err := st.AuthenticatePassword("admin@velo.local", "secret123"); err != nil {
		t.Fatalf("right password: %v", err)
	}
}

// The dummy hash must cost what a real one costs and be a well-formed hash,
// or the comparison would fail fast and give the timing away again.
func TestDummyHashCostsLikeARealOne(t *testing.T) {
	if cost, err := bcrypt.Cost(dummyHash); err != nil || cost != bcrypt.DefaultCost {
		t.Fatalf("dummy hash cost %d (%v), want %d", cost, err, bcrypt.DefaultCost)
	}
	if err := bcrypt.CompareHashAndPassword(dummyHash, []byte("x")); !errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		t.Fatalf("comparing with the dummy hash: %v, want a mismatch after the full check", err)
	}
}
