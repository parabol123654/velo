package db

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// QA: a login with a password over 72 bytes takes the same path as any other
// refused login (one bcrypt comparison), for known and unknown emails, so its
// timing reveals nothing. Counted, not timed, so the wall clock cannot flake it.
func TestQALongPasswordLoginRunsOneCompareForKnownAndUnknown(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123"); err != nil {
		t.Fatal(err)
	}
	calls := 0
	orig := compareHash
	compareHash = func(hash, pw []byte) error { calls++; return orig(hash, pw) }
	t.Cleanup(func() { compareHash = orig })

	for _, pw := range []string{strings.Repeat("a", 73), strings.Repeat("a", 1<<20)} {
		for _, email := range []string{"admin@velo.local", "nobody@velo.local"} {
			calls = 0
			_, err := st.AuthenticatePassword(email, pw)
			if !errors.Is(err, ErrUnauthorized) {
				t.Errorf("%s with %d bytes: %v, want ErrUnauthorized", email, len(pw), err)
			}
			if calls != 1 {
				t.Errorf("%s with %d bytes: %d bcrypt compares, want 1", email, len(pw), calls)
			}
		}
	}
}

// QA: every store setter refuses 73 bytes with ErrValidation and writes nothing.
func TestQAStoreSettersRefuse73BytesWithoutWriting(t *testing.T) {
	st := newTestStore(t)
	p73 := strings.Repeat("y", 73)

	if _, err := st.CreateFirstAdmin("admin@velo.local", "Admin", p73); !errors.Is(err, ErrValidation) {
		t.Fatalf("CreateFirstAdmin 73: %v, want ErrValidation", err)
	}
	if has, _ := st.HasUsers(); has {
		t.Fatal("CreateFirstAdmin 73 wrote a user")
	}
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateUserDirect("u@velo.local", "U", p73, "member"); !errors.Is(err, ErrValidation) {
		t.Errorf("CreateUserDirect 73: %v, want ErrValidation", err)
	}
	inv, err := st.CreateInvite(admin.ID, "member", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcceptInvite(inv.Code, "i@velo.local", "I", p73); !errors.Is(err, ErrValidation) {
		t.Errorf("AcceptInvite 73: %v, want ErrValidation", err)
	}
	if err := st.ChangePassword(admin.ID, "secret123", p73, ""); !errors.Is(err, ErrValidation) {
		t.Errorf("ChangePassword 73: %v, want ErrValidation", err)
	}
	if err := st.ResetPassword(admin.ID, p73); !errors.Is(err, ErrValidation) {
		t.Errorf("ResetPassword 73: %v, want ErrValidation", err)
	}

	users, err := st.ListUsers()
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 {
		t.Errorf("users after refused setters: %d, want 1", len(users))
	}
	if _, err := st.AuthenticatePassword("admin@velo.local", "secret123"); err != nil {
		t.Errorf("admin password changed by a refused setter: %v", err)
	}
	if _, err := st.AcceptInvite(inv.Code, "i@velo.local", "I", "valid123"); err != nil {
		t.Errorf("invite consumed by a refused accept: %v", err)
	}
}
