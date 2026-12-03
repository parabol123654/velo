package db

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// QA: every refused or accepted login, whatever the shape of the email or
// password, runs exactly one bcrypt comparison against a DefaultCost hash.
func TestQALoginOneFullCostCompareForEveryInputShape(t *testing.T) {
	useRealPasswordCost(t)
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	off, err := st.CreateUserDirect("off@velo.local", "Off", "secret123", "member")
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := st.UpdateUser(admin.ID, off.ID, UpdateUserInput{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	gone, err := st.CreateUserDirect("gone@velo.local", "Gone", "secret123", "member")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(admin.ID, gone.ID); err != nil {
		t.Fatal(err)
	}

	var costs []int
	orig := compareHash
	compareHash = func(hash, pw []byte) error {
		c, err := bcrypt.Cost(hash)
		if err != nil {
			c = -1
		}
		costs = append(costs, c)
		return orig(hash, pw)
	}
	t.Cleanup(func() { compareHash = orig })

	long := strings.Repeat("a", 200)
	cases := []struct {
		name, email, pw string
		ok              bool
	}{
		{"known right", "admin@velo.local", "secret123", true},
		{"known right, upper case and spaces", "  ADMIN@Velo.Local\t", "secret123", true},
		{"known wrong", "admin@velo.local", "nope-nope", false},
		{"known empty password", "admin@velo.local", "", false},
		{"known 200-byte password", "admin@velo.local", long, false},
		{"unknown", "nobody@velo.local", "secret123", false},
		{"unknown upper case", "NOBODY@VELO.LOCAL", "secret123", false},
		{"unknown empty email and password", "", "", false},
		{"unknown 200-byte password", "nobody@velo.local", long, false},
		{"unknown 10k-char email", strings.Repeat("x", 10000) + "@velo.local", "secret123", false},
		{"disabled with right password", "off@velo.local", "secret123", false},
		{"disabled upper case, right password", " OFF@VELO.LOCAL ", "secret123", false},
		{"deleted user, right password", "gone@velo.local", "secret123", false},
	}
	for _, c := range cases {
		costs = nil
		u, err := st.AuthenticatePassword(c.email, c.pw)
		if c.ok {
			if err != nil || u == nil {
				t.Errorf("%s: %v, want success", c.name, err)
			}
		} else if !errors.Is(err, ErrUnauthorized) {
			t.Errorf("%s: %v, want ErrUnauthorized", c.name, err)
		}
		if len(costs) != 1 || costs[0] != bcrypt.DefaultCost {
			t.Errorf("%s: compared hashes with costs %v, want exactly one at %d", c.name, costs, bcrypt.DefaultCost)
		}
	}
}

// QA: the dummy hash must not accept any password a client could plausibly send.
func TestQADummyHashRejectsCommonPasswords(t *testing.T) {
	for _, pw := range []string{"", "password", "secret123", "password123", "admin", "123456", "changeme", "velo"} {
		if bcrypt.CompareHashAndPassword(dummyHash, []byte(pw)) == nil {
			t.Fatalf("dummy hash accepts %q", pw)
		}
	}
}
