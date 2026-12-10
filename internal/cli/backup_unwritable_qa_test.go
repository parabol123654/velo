package cli

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// qaStoppedReadOnlyDataDir is a data directory a velo serve ran on and then
// stopped cleanly, which this user can read but not write.
func qaStoppedReadOnlyDataDir(t *testing.T) string {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root writes any directory")
	}
	dir := t.TempDir()
	l, err := db.LockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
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
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	return dir
}

func qaDirNames(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var n []string
	for _, e := range entries {
		n = append(n, e.Name())
	}
	sort.Strings(n)
	return strings.Join(n, ",")
}

// velo backup through Run from a stopped server's data directory (velo.lock
// included) that this user cannot write: it succeeds, says so, and leaves the
// data directory as it was.
func TestQARunBackupUnwritableDataDir(t *testing.T) {
	dir := qaStoppedReadOnlyDataDir(t)
	before := qaDirNames(t, dir)
	out := filepath.Join(t.TempDir(), "b.db")
	got, err := captureStdout(t, func() error { return Run([]string{"backup", "--data", dir, out}) })
	if err != nil {
		t.Fatalf("velo backup: %v", err)
	}
	if !strings.Contains(got, "Backed up") {
		t.Errorf("stdout: %q", got)
	}
	if after := qaDirNames(t, dir); after != before {
		t.Errorf("data dir changed: %s -> %s", before, after)
	}
	st, err := db.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.GetProject("DEV"); err != nil {
		t.Fatalf("copy lacks DEV: %v", err)
	}
	// A second run onto the same output is a conflict, and keeps the copy.
	if err := Run([]string{"backup", "--data", dir, out}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("second backup onto the same file: %v", err)
	}
}

// An unreadable velo.db: the error must name the file, not only SQLite's
// "unable to open database file (14)". Older than gap 17's fix: main's Backup
// gives the same bare error.
func TestQARunBackupUnreadableDatabaseNamesIt(t *testing.T) {
	for _, writable := range []bool{false, true} {
		name := "unwritable dir"
		if writable {
			name = "writable dir"
		}
		t.Run(name, func(t *testing.T) {
			dir := qaStoppedReadOnlyDataDir(t)
			p := filepath.Join(dir, "velo.db")
			if err := os.Chmod(p, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
			if writable {
				if err := os.Chmod(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			outDir := t.TempDir()
			err := Run([]string{"backup", "--data", dir, filepath.Join(outDir, "b.db")})
			if err == nil || !strings.Contains(err.Error(), p) {
				t.Errorf("want an error naming %s, got %v", p, err)
			}
			if names := qaDirNames(t, outDir); names != "" {
				t.Errorf("left %s in the output dir", names)
			}
		})
	}
}
