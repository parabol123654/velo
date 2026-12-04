package cli

import (
	"os"
	"testing"

	"github.com/parabol123654/velo/internal/db"
	"golang.org/x/crypto/bcrypt"
)

// New password hashes use bcrypt's lowest cost in tests; see
// SetPasswordCostForTests. The saved config lives in a temporary directory and
// VELO_URL points at a closed port, so a test that forgets --url or --token
// never reaches the developer's server or token.
func TestMain(m *testing.M) {
	db.SetPasswordCostForTests(bcrypt.MinCost)
	dir, err := os.MkdirTemp("", "velo-cli-test-")
	if err != nil {
		panic(err)
	}
	for k, v := range map[string]string{
		"HOME": dir, "XDG_CONFIG_HOME": dir, "APPDATA": dir,
		"VELO_URL": unreachableURL, "VELO_TOKEN": "",
	} {
		os.Setenv(k, v)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
