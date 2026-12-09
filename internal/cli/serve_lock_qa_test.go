package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// QA for Known gap 29: the data directory lock and the maintenance commands.

// A refused second server does not create or touch the database.
func TestQAServeLockedLeavesNoDatabase(t *testing.T) {
	dir := t.TempDir()
	lock, err := db.LockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := runServe([]string{"-data", dir, "-addr", "127.0.0.1:0"}); err == nil {
		t.Fatal("serve on a locked data directory started")
	}
	if _, err := os.Stat(filepath.Join(dir, "velo.db")); !os.IsNotExist(err) {
		t.Errorf("a refused serve made velo.db: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "uploads")); !os.IsNotExist(err) {
		t.Errorf("a refused serve made uploads/: %v", err)
	}
}

// velo backup and velo uploads prune still work while a server holds the lock.
func TestQABackupAndPruneWhileLocked(t *testing.T) {
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := os.MkdirAll(filepath.Join(dir, "uploads"), 0o755); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(dir, "uploads", "0123456789abcdef01234567.txt")
	if err := os.WriteFile(orphan, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	lock, err := db.LockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	out := filepath.Join(t.TempDir(), "backup.db")
	if _, err := captureStdout(t, func() error { return runBackup([]string{"--data", dir, out}) }); err != nil {
		t.Fatalf("backup while locked: %v", err)
	}
	if fi, err := os.Stat(out); err != nil || fi.Size() == 0 {
		t.Fatalf("no backup: %v", err)
	}
	if _, err := captureStdout(t, func() error { return runUploads([]string{"prune", "--data", dir}) }); err != nil {
		t.Fatalf("uploads prune while locked: %v", err)
	}
	if _, err := captureStdout(t, func() error { return runUploads([]string{"prune", "--data", dir, "--apply"}) }); err != nil {
		t.Fatalf("uploads prune --apply while locked: %v", err)
	}
}

// A data directory this user cannot write stops serve with a message that
// says so.
func TestQAServeUnwritableDataDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes any directory")
	}
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
	for _, dir := range []string{parent, filepath.Join(parent, "data")} {
		err := runServe([]string{"-data", dir, "-addr", "127.0.0.1:0"})
		if err == nil {
			t.Fatalf("serve on %s started", dir)
		}
		if !strings.Contains(err.Error(), "cannot write") && !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("serve on %s: %v, want it to name the permission problem", dir, err)
		}
	}
}
