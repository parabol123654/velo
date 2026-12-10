package db

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readOnlyDataDir is a cleanly stopped data directory this user cannot write.
func readOnlyDataDir(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root writes any directory")
	}
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func lockDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
}

// Gap 17: a velo.db-wal without velo.db-shm holds changes the file lacks.
func TestBackupRefusesUnreadableWAL(t *testing.T) {
	dir := readOnlyDataDir(t)
	if err := os.WriteFile(filepath.Join(dir, "velo.db-wal"), []byte("not empty"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockDir(t, dir)
	out := filepath.Join(t.TempDir(), "b.db")
	err := Backup(filepath.Join(dir, "velo.db"), out)
	if err == nil || !strings.Contains(err.Error(), "velo.db-wal") || !strings.Contains(err.Error(), "velo.db-shm") {
		t.Fatalf("want an error naming velo.db-wal and velo.db-shm, got %v", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a refused backup left a file")
	}
}

// Gap 17: a server that starts and writes during the copy must never yield a
// silently torn copy.
func TestBackupRefusesFileChangedDuringCopy(t *testing.T) {
	dir := readOnlyDataDir(t)
	dbPath := filepath.Join(dir, "velo.db")
	lockDir(t, dir)
	afterImmutableCopy = func(p string) {
		later := time.Now().Add(time.Second)
		if err := os.Chtimes(p, later, later); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { afterImmutableCopy = func(string) {} })
	out := filepath.Join(t.TempDir(), "b.db")
	err := Backup(dbPath, out)
	if err == nil || !strings.Contains(err.Error(), "changed during the backup") {
		t.Fatalf("want an error saying the file changed, got %v", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("the torn copy was kept")
	}
}

// Gap 17 review: a server that starts during the copy makes velo.db-wal
// even when its checkpoint leaves velo.db's mtime alone (coarse clocks).
func TestBackupRefusesWALAppearingDuringCopy(t *testing.T) {
	dir := readOnlyDataDir(t)
	dbPath := filepath.Join(dir, "velo.db")
	lockDir(t, dir)
	afterImmutableCopy = func(p string) {
		_ = os.Chmod(dir, 0o755)
		if err := os.WriteFile(p+"-wal", nil, 0o644); err != nil {
			t.Error(err)
		}
		_ = os.Chmod(dir, 0o555)
	}
	t.Cleanup(func() { afterImmutableCopy = func(string) {} })
	out := filepath.Join(t.TempDir(), "b.db")
	if err := Backup(dbPath, out); err == nil || !strings.Contains(err.Error(), "changed during the backup") {
		t.Fatalf("want a refusal, got %v", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("the copy was kept")
	}
}

// Gap 17 review: an output that cannot be written is named as such, not as
// a velo.db-shm problem, also while a server's velo.db-wal holds changes.
func TestBackupOutputErrorIsNotBlamedOnTheSource(t *testing.T) {
	dir := t.TempDir()
	st, err := Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close() // open: velo.db-wal and velo.db-shm exist, as with a running server
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	err = Backup(filepath.Join(dir, "velo.db"), filepath.Join(t.TempDir(), "missing", "b.db"))
	if err == nil || strings.Contains(err.Error(), "velo.db-shm") || !strings.Contains(err.Error(), "unable to open") {
		t.Fatalf("want SQLite's error about the output, got %v", err)
	}
}

// Gap 17 review: while the fallback copies, velo serve cannot take the data
// directory, and a running one makes the backup say so.
func TestBackupHoldsTheDataDirLock(t *testing.T) {
	dir := readOnlyDataDir(t)
	dbPath := filepath.Join(dir, "velo.db")
	srv, err := LockDataDir(dir) // a server that ran once, then stopped
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	lockDir(t, dir)
	afterImmutableCopy = func(string) {
		_ = os.Chmod(dir, 0o755)
		defer os.Chmod(dir, 0o555)
		if l, err := LockDataDir(dir); err == nil {
			l.Close()
			t.Error("velo serve could take the data directory during the backup")
		} else if !strings.Contains(err.Error(), "another velo serve") {
			t.Errorf("want the lock refused as held, got %v", err)
		}
	}
	t.Cleanup(func() { afterImmutableCopy = func(string) {} })
	if err := Backup(dbPath, filepath.Join(t.TempDir(), "b.db")); err != nil {
		t.Fatalf("backup: %v", err)
	}

	// A running server holds the lock: the backup names it.
	afterImmutableCopy = func(string) {}
	_ = os.Chmod(dir, 0o755)
	srv, err = LockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	_ = os.Chmod(dir, 0o555)
	err = Backup(dbPath, filepath.Join(t.TempDir(), "b2.db"))
	if err == nil || !strings.Contains(err.Error(), "velo serve is running") {
		t.Fatalf("want a refusal naming the running server, got %v", err)
	}
}
