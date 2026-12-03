package db

import (
	"errors"
	"testing"
	"time"
)

// Setup on a server that has users, an invite that cannot be used, and a
// valid invite for an email already registered are refused before bcrypt
// runs, so these public endpoints cost no CPU (former Known gap 6 of the
// 2026-12-03 audit).
func TestSetupAndUnknownInviteRefuseWithoutHashing(t *testing.T) {
	st := newTestStore(t)
	hashes := 0
	orig := generateHash
	generateHash = func(pw []byte, cost int) ([]byte, error) { hashes++; return orig(pw, cost) }
	t.Cleanup(func() { generateHash = orig })

	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil || hashes != 1 {
		t.Fatalf("first setup: %v, %d hashes, want 1", err, hashes)
	}
	expired, err := st.CreateInvite(admin.ID, "member", -time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	used, err := st.CreateInvite(admin.ID, "member", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcceptInvite(used.Code, "first@velo.local", "First", "secret123"); err != nil {
		t.Fatal(err)
	}
	open, err := st.CreateInvite(admin.ID, "member", time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		do   func() error
		want error
	}{
		{"setup with users", func() error {
			_, err := st.CreateFirstAdmin("second@velo.local", "Second", "secret123")
			return err
		}, ErrConflict},
		{"unknown invite", func() error {
			_, err := st.AcceptInvite("nosuchcode", "x@velo.local", "X", "secret123")
			return err
		}, ErrNotFound},
		{"expired invite", func() error {
			_, err := st.AcceptInvite(expired.Code, "y@velo.local", "Y", "secret123")
			return err
		}, ErrValidation},
		{"used invite", func() error {
			_, err := st.AcceptInvite(used.Code, "z@velo.local", "Z", "secret123")
			return err
		}, ErrValidation},
		{"valid invite, email taken", func() error {
			_, err := st.AcceptInvite(open.Code, " First@velo.local", "Again", "secret123")
			return err
		}, ErrConflict},
	} {
		hashes = 0
		if err := tc.do(); !errors.Is(err, tc.want) {
			t.Fatalf("%s: %v, want %v", tc.name, err, tc.want)
		}
		if hashes != 0 {
			t.Errorf("%s: bcrypt ran %d times before the refusal, want 0", tc.name, hashes)
		}
	}

	fresh, err := st.CreateInvite(admin.ID, "member", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	hashes = 0
	if _, err := st.AcceptInvite(fresh.Code, "new@velo.local", "New", "secret123"); err != nil || hashes != 1 {
		t.Fatalf("valid invite: %v, %d hashes, want 1", err, hashes)
	}
}
