package db

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// qaStoppedDataDir is a data directory a velo serve ran on and then stopped
// cleanly (velo.db and velo.lock, no -wal or -shm), holding project DEV.
func qaStoppedDataDir(t *testing.T) string {
	t.Helper()
	dir := readOnlyDataDir(t)
	l, err := LockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func qaNames(t *testing.T, dir string) []string {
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
	return n
}

// qaAsWritable runs f with dir writable, as the server's user could.
func qaAsWritable(t *testing.T, dir string, f func()) {
	t.Helper()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Error(err)
		}
	}()
	f()
}

func qaCopyHasDEV(t *testing.T, out string) {
	t.Helper()
	c, err := sql.Open("sqlite", fileURI(out)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var key string
	if err := c.QueryRow(`SELECT key FROM projects`).Scan(&key); err != nil || key != "DEV" {
		t.Fatalf("copy lacks project DEV: %q %v", key, err)
	}
	var ok string
	if err := c.QueryRow(`PRAGMA integrity_check`).Scan(&ok); err != nil || ok != "ok" {
		t.Fatalf("copy integrity: %q %v", ok, err)
	}
}

func qaHook(t *testing.T, f func(string)) {
	t.Helper()
	afterImmutableCopy = f
	t.Cleanup(func() { afterImmutableCopy = func(string) {} })
}

// Leftover and odd files in a cleanly stopped data directory the user
// cannot write: the backup succeeds, holds the data, and leaves the data
// directory exactly as it was.
func TestQABackupUnwritableLeftovers(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string)
	}{
		{"plain", func(t *testing.T, dir string) {}},
		{"no velo.lock", func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "velo.lock")); err != nil {
				t.Fatal(err)
			}
		}},
		{"unreadable velo.lock", func(t *testing.T, dir string) {
			p := filepath.Join(dir, "velo.lock")
			if err := os.Chmod(p, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
		}},
		{"read-only velo.lock", func(t *testing.T, dir string) {
			if err := os.Chmod(filepath.Join(dir, "velo.lock"), 0o444); err != nil {
				t.Fatal(err)
			}
		}},
		{"garbage velo.lock-journal", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "velo.lock-journal"), []byte("leftover journal bytes"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"empty velo.lock-journal", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "velo.lock-journal"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"empty velo.lock", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "velo.lock"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"velo.lock not a database", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "velo.lock"), []byte("this is not sqlite at all, just text bytes here"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"empty velo.db-wal", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "velo.db-wal"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"read-only empty velo.db-wal", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "velo.db-wal"), nil, 0o444); err != nil {
				t.Fatal(err)
			}
		}},
		{"velo.db-shm without -wal", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "velo.db-shm"), make([]byte, 32768), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{"read-only velo.db-shm without -wal", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "velo.db-shm"), make([]byte, 32768), 0o444); err != nil {
				t.Fatal(err)
			}
		}},
		{"read-only empty -wal and -shm", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "velo.db-wal"), nil, 0o444); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "velo.db-shm"), make([]byte, 32768), 0o444); err != nil {
				t.Fatal(err)
			}
		}},
		{"read-only velo.db", func(t *testing.T, dir string) {
			if err := os.Chmod(filepath.Join(dir, "velo.db"), 0o444); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := qaStoppedDataDir(t)
			c.setup(t, dir)
			before := qaNames(t, dir)
			lockDir(t, dir)
			out := filepath.Join(t.TempDir(), "b.db")
			if err := Backup(filepath.Join(dir, "velo.db"), out); err != nil {
				t.Fatalf("backup: %v", err)
			}
			qaCopyHasDEV(t, out)
			if after := qaNames(t, dir); strings.Join(after, ",") != strings.Join(before, ",") {
				t.Errorf("data dir changed: %v -> %v", before, after)
			}
		})
	}
}

// While the fallback copies, velo serve must not be able to take the data
// directory, whatever leftover sits next to velo.lock; where it can (a
// velo.lock this user cannot lock), the before/after check must catch what it
// writes. Never a kept copy alongside a server that got in.
func TestQABackupServerCannotStartDuringCopy(t *testing.T) {
	cases := []struct {
		name     string
		journal  []byte
		mustLock bool
	}{
		{"no journal", nil, true},
		// What a killed velo serve leaves: exclusive locking mode keeps a
		// 512-byte journal with a zeroed header.
		{"zeroed journal", make([]byte, 512), true},
		{"garbage journal", []byte("leftover"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := qaStoppedDataDir(t)
			if c.journal != nil {
				if err := os.WriteFile(filepath.Join(dir, "velo.lock-journal"), c.journal, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			lockDir(t, dir)
			var lockErr error
			qaHook(t, func(p string) {
				qaAsWritable(t, dir, func() {
					l, err := LockDataDir(dir)
					if err == nil {
						// The server got in: it opens the database and writes.
						st, oerr := Open(p)
						if oerr != nil {
							t.Error(oerr)
						} else {
							if _, err := st.CreateProject("OPS", "Ops", ""); err != nil {
								t.Error(err)
							}
							defer st.Close()
						}
						l.Close()
					}
					lockErr = err
				})
			})
			out := filepath.Join(t.TempDir(), "b.db")
			err := Backup(filepath.Join(dir, "velo.db"), out)
			if lockErr == nil {
				if c.mustLock {
					t.Errorf("velo serve took the data directory during the backup")
				}
				if err == nil || !strings.Contains(err.Error(), "changed during the backup") {
					t.Fatalf("a server got in during the copy, and the backup said %v", err)
				}
				if _, serr := os.Stat(out); serr == nil {
					t.Fatal("the copy was kept")
				}
				return
			}
			if err != nil {
				t.Fatalf("backup: %v", err)
			}
			qaCopyHasDEV(t, out)
		})
	}
}

// A velo serve that cannot start because a backup holds velo.lock should say
// so, not blame another velo serve.
func TestQAServerRefusalDuringBackupSaysWhy(t *testing.T) {
	dir := qaStoppedDataDir(t)
	lockDir(t, dir)
	var lockErr error
	qaHook(t, func(string) {
		qaAsWritable(t, dir, func() {
			l, err := LockDataDir(dir)
			if err == nil {
				l.Close()
			}
			lockErr = err
		})
	})
	if err := Backup(filepath.Join(dir, "velo.db"), filepath.Join(t.TempDir(), "b.db")); err != nil {
		t.Fatalf("backup: %v", err)
	}
	if lockErr == nil {
		t.Fatal("velo serve could start during the backup")
	}
	if !strings.Contains(lockErr.Error(), "backup") {
		t.Errorf("velo serve's refusal does not say a backup holds the directory: %v", lockErr)
	}
}

// A server running as another user: -wal and -shm exist and this user may
// only read them, and the server holds velo.lock. The backup refuses and
// names the server, or copies a consistent database; never leaves a file.
func TestQABackupWhileServerOfAnotherUserRuns(t *testing.T) {
	for _, c := range []struct {
		lockReadable bool
		walShmMode   os.FileMode
	}{{true, 0o444}, {false, 0o444}, {true, 0}, {false, 0}} {
		name := fmt.Sprintf("lock readable=%v wal/shm mode=%o", c.lockReadable, c.walShmMode)
		lockReadable := c.lockReadable
		t.Run(name, func(t *testing.T) {
			dir := readOnlyDataDir(t)
			l, err := LockDataDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			st, err := Open(filepath.Join(dir, "velo.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if _, err := st.CreateProject("OPS", "Ops", ""); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"velo.db-wal", "velo.db-shm"} {
				p := filepath.Join(dir, f)
				if err := os.Chmod(p, c.walShmMode); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(p, 0o644)
			}
			if !lockReadable {
				p := filepath.Join(dir, "velo.lock")
				if err := os.Chmod(p, 0); err != nil {
					t.Fatal(err)
				}
				defer os.Chmod(p, 0o644)
			}
			before := qaNames(t, dir)
			lockDir(t, dir)
			outDir := t.TempDir()
			out := filepath.Join(outDir, "b.db")
			err = Backup(filepath.Join(dir, "velo.db"), out)
			if err == nil {
				// SQLite read through the server's shared memory: fine if
				// the copy is whole and current.
				c, _ := sql.Open("sqlite", fileURI(out)+"?mode=ro")
				defer c.Close()
				var n int
				if err := c.QueryRow(`SELECT count(*) FROM projects WHERE key IN ('DEV','OPS')`).Scan(&n); err != nil || n != 2 {
					t.Fatalf("copy is not current: %d %v", n, err)
				}
				return
			}
			t.Logf("refusal: %v", err)
			if !strings.Contains(err.Error(), "velo serve") || !strings.Contains(err.Error(), "user") {
				t.Errorf("refusal does not name the server and the user: %v", err)
			}
			if names := qaNames(t, outDir); len(names) != 0 {
				t.Errorf("refusal left %v in the output dir", names)
			}
			if after := qaNames(t, dir); strings.Join(after, ",") != strings.Join(before, ",") {
				t.Errorf("data dir changed: %v -> %v", before, after)
			}
		})
	}
}

// Errors from the fallback path name their cause.
func TestQABackupUnwritableErrorsNameTheCause(t *testing.T) {
	t.Run("output in a missing directory", func(t *testing.T) {
		dir := qaStoppedDataDir(t)
		lockDir(t, dir)
		out := filepath.Join(t.TempDir(), "missing", "b.db")
		err := Backup(filepath.Join(dir, "velo.db"), out)
		t.Logf("error: %v", err)
		if err == nil || strings.Contains(err.Error(), "velo.db-shm") || strings.Contains(err.Error(), "velo serve") {
			t.Errorf("want an error about the output, got %v", err)
		}
	})
	t.Run("output in an unwritable directory", func(t *testing.T) {
		dir := qaStoppedDataDir(t)
		lockDir(t, dir)
		outDir := t.TempDir()
		lockDir(t, outDir)
		err := Backup(filepath.Join(dir, "velo.db"), filepath.Join(outDir, "b.db"))
		t.Logf("error: %v", err)
		if err == nil || strings.Contains(err.Error(), "velo.db-shm") || strings.Contains(err.Error(), "velo serve") {
			t.Errorf("want an error about the output, got %v", err)
		}
		if names := qaNames(t, outDir); len(names) != 0 {
			t.Errorf("left %v", names)
		}
	})
	t.Run("output already exists", func(t *testing.T) {
		dir := qaStoppedDataDir(t)
		lockDir(t, dir)
		out := filepath.Join(t.TempDir(), "b.db")
		if err := os.WriteFile(out, []byte("keep me"), 0o644); err != nil {
			t.Fatal(err)
		}
		err := Backup(filepath.Join(dir, "velo.db"), out)
		if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "already exists") {
			t.Errorf("want ErrConflict naming the output, got %v", err)
		}
		if b, _ := os.ReadFile(out); string(b) != "keep me" {
			t.Errorf("existing output overwritten")
		}
	})
	t.Run("output is the data dir's velo.db", func(t *testing.T) {
		dir := qaStoppedDataDir(t)
		lockDir(t, dir)
		p := filepath.Join(dir, "velo.db")
		before, _ := os.ReadFile(p)
		err := Backup(p, p)
		if err == nil {
			t.Fatal("backed up over the source")
		}
		if after, _ := os.ReadFile(p); string(after) != string(before) {
			t.Fatal("source changed")
		}
	})
	t.Run("velo.db-wal with changes, as a crashed server leaves", func(t *testing.T) {
		dir := qaStoppedDataDir(t)
		// A real WAL holding a commit: copy the -wal of an open store.
		src := filepath.Join(dir, "velo.db")
		st, err := Open(src)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateProject("OPS", "Ops", ""); err != nil {
			t.Fatal(err)
		}
		wal, err := os.ReadFile(src + "-wal")
		if err != nil {
			t.Fatal(err)
		}
		// Close checkpoints and deletes -wal; put the uncheckpointed copy back
		// together with the pre-checkpoint database is not possible, so keep
		// the store's state and just leave the -wal in place without -shm.
		st.Close()
		if err := os.WriteFile(src+"-wal", wal, 0o644); err != nil {
			t.Fatal(err)
		}
		lockDir(t, dir)
		outDir := t.TempDir()
		err = Backup(src, filepath.Join(outDir, "b.db"))
		if err == nil || !strings.Contains(err.Error(), "velo.db-wal") {
			t.Errorf("want a refusal naming velo.db-wal, got %v", err)
		}
		if names := qaNames(t, outDir); len(names) != 0 {
			t.Errorf("left %v", names)
		}
	})
}

// The fallback is only for want of velo.db-shm: a missing velo.db stays
// SQLite's plain error, not a fallback message.
func TestQABackupMissingSourceWithWAL(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "velo.db-wal"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	lockDir(t, dir)
	outDir := t.TempDir()
	err := Backup(filepath.Join(dir, "velo.db"), filepath.Join(outDir, "b.db"))
	t.Logf("error: %v", err)
	if err == nil {
		t.Fatal("backed up a missing database")
	}
	if names := qaNames(t, outDir); len(names) != 0 {
		t.Errorf("left %v in the output dir", names)
	}
}
