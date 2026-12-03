package db

import (
	"os"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

// New password hashes use bcrypt's lowest cost in tests; see
// SetPasswordCostForTests.
func TestMain(m *testing.M) {
	SetPasswordCostForTests(bcrypt.MinCost)
	os.Exit(m.Run())
}

// useRealPasswordCost makes new hashes cost bcrypt.DefaultCost for one
// test, for tests that check login timing parity with dummyHash.
func useRealPasswordCost(t *testing.T) {
	t.Cleanup(SetPasswordCostForTests(bcrypt.DefaultCost))
}
