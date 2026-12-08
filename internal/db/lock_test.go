package db

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// One server per data directory (Known gap 29): a second lock on the same
// directory is refused while the first is held, and granted once it is let go.
func TestLockDataDir(t *testing.T) {
	dir := t.TempDir()
	first, err := LockDataDir(dir)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}
	if second, err := LockDataDir(dir); err == nil {
		_ = second.Close()
		t.Fatal("a second lock on the same data directory was granted")
	} else if !strings.Contains(err.Error(), "another velo serve") {
		t.Fatalf("second lock: %v, want it to name another velo serve", err)
	}
	if other, err := LockDataDir(t.TempDir()); err != nil {
		t.Fatalf("lock on another directory: %v", err)
	} else {
		_ = other.Close()
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := LockDataDir(dir)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	_ = again.Close()
}

// The health check runs a query, so a store whose database is gone fails it.
func TestPingQueriesTheDatabase(t *testing.T) {
	s, err := Open(t.TempDir() + "/velo.db")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Ping(context.Background()); err != nil {
		t.Fatalf("ping: %v", err)
	}
	_ = s.Close()
	if err := s.Ping(context.Background()); err == nil {
		t.Fatal("ping on a closed store succeeded")
	}
}

// A data directory this user cannot write is refused with a message that says
// so, not SQLite's "unable to open database file".
func TestLockDataDirUnwritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes any directory")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	l, err := LockDataDir(dir)
	if err == nil {
		_ = l.Close()
		t.Fatal("locked a directory this user cannot write")
	}
	if !strings.Contains(err.Error(), "cannot write the data directory") {
		t.Fatalf("error %q does not say the directory cannot be written", err)
	}
}

// A velo.lock that is not a lock file Velo made is refused with a message
// that names it, so the user can remove it; Velo never deletes it.
func TestLockDataDirJunkFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "velo.lock")
	if err := os.WriteFile(path, []byte("this is not an sqlite database"), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := LockDataDir(dir)
	if err == nil {
		_ = l.Close()
		t.Fatal("locked through a junk velo.lock")
	}
	if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "remove it") {
		t.Fatalf("error %q does not name %s and say to remove it", err, path)
	}
}
