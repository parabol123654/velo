package server

import (
	"os"
	"testing"

	"github.com/parabol123654/velo/internal/db"
	"golang.org/x/crypto/bcrypt"
)

// New password hashes use bcrypt's lowest cost in tests; see
// SetPasswordCostForTests.
func TestMain(m *testing.M) {
	db.SetPasswordCostForTests(bcrypt.MinCost)
	os.Exit(m.Run())
}
