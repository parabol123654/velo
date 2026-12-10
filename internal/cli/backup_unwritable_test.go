package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// Known gap 17: after a clean stop there is no velo.db-shm, and a read-only
// connection to a WAL database must create one, which a user who cannot
// write the data directory cannot do. Backup must still work, or say why.
func TestBackupFromUnwritableDataDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes any directory")
	}
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"velo.db-wal", "velo.db-shm"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Fatalf("%s left after a clean close", f)
		}
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	out := filepath.Join(t.TempDir(), "backup.db")
	if _, err := captureStdout(t, func() error { return runBackup([]string{"--data", dir, out}) }); err != nil {
		t.Fatalf("backup from a directory this user cannot write: %v", err)
	}
	copy, err := db.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer copy.Close()
	if p, err := copy.GetProject("DEV"); err != nil || p.Key != "DEV" {
		t.Fatalf("the backup lacks the project: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "velo.db") {
		t.Errorf("backup left files in the data directory: %v", entries)
	}
}
