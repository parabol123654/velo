package cli

import (
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// A second velo serve on a data directory another one is using is refused
// before it opens the database (Known gap 29).
func TestServeRefusesALockedDataDir(t *testing.T) {
	dir := t.TempDir()
	lock, err := db.LockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	err = runServe([]string{"-data", dir, "-addr", "127.0.0.1:0"})
	if err == nil || !strings.Contains(err.Error(), "another velo serve") {
		t.Fatalf("serve on a locked data directory: %v", err)
	}
}
