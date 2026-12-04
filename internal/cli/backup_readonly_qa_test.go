package cli

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

func qaSum(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

// `velo backup` through Run, on a data directory whose name holds URI
// syntax, against a database from an older build: the source stays
// byte-identical and the copy holds its data.
func TestQARunBackupOldSchemaOddDataDir(t *testing.T) {
	// Subtest temp dirs carry the subtest name, so plain paths come from here.
	plain := t.TempDir()
	for i, name := range []string{"data", "my data", "dátá", "a#b", "a?b", "50%", "x%25y", "end?"} {
		t.Run(name, func(t *testing.T) {
			dataDir := filepath.Join(t.TempDir(), name)
			if err := os.Mkdir(dataDir, 0o755); err != nil {
				t.Fatal(err)
			}
			src := filepath.Join(dataDir, "velo.db")
			// Build the old database at a URI-free path, then move it, so
			// the test does not depend on fileURI.
			link := filepath.Join(plain, fmt.Sprintf("old%d.db", i))
			conn, err := sql.Open("sqlite", "file:"+link)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Exec(`CREATE TABLE issues (id TEXT, title TEXT); INSERT INTO issues VALUES ('1', 'kept'); PRAGMA user_version = 3`); err != nil {
				t.Fatal(err)
			}
			conn.Close()
			if err := os.Rename(link, src); err != nil {
				t.Fatal(err)
			}
			before := qaSum(t, src)

			out := filepath.Join(plain, fmt.Sprintf("backup%d.db", i))
			if err := Run([]string{"backup", "--data", dataDir, out}); err != nil {
				t.Fatalf("velo backup: %v", err)
			}
			if qaSum(t, src) != before {
				t.Fatal("source changed")
			}
			entries, _ := os.ReadDir(dataDir)
			if len(entries) != 1 {
				var n []string
				for _, e := range entries {
					n = append(n, e.Name())
				}
				t.Fatalf("data dir now holds %v", n)
			}
			c, err := sql.Open("sqlite", "file:"+out+"?mode=ro")
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			var title string
			var uv int
			if err := c.QueryRow(`SELECT title FROM issues`).Scan(&title); err != nil || title != "kept" {
				t.Fatalf("copy: %q %v", title, err)
			}
			if err := c.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil || uv != 3 {
				t.Fatalf("copy user_version %d %v", uv, err)
			}
			var tables int
			c.QueryRow(`SELECT count(*) FROM sqlite_master`).Scan(&tables)
			if tables != 1 {
				t.Fatalf("copy has %d schema objects; backup migrated something", tables)
			}
		})
	}
}

func TestQARunBackupErrors(t *testing.T) {
	good := t.TempDir()
	st, err := db.Open(filepath.Join(good, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	existing := filepath.Join(t.TempDir(), "exists.db")
	if err := os.WriteFile(existing, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	notDB := t.TempDir()
	if err := os.WriteFile(filepath.Join(notDB, "velo.db"), []byte(strings.Repeat("garbage ", 200)), 0o644); err != nil {
		t.Fatal(err)
	}
	dirAsDB := t.TempDir()
	if err := os.Mkdir(filepath.Join(dirAsDB, "velo.db"), 0o755); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]string{
		"no output":         {"backup", "--data", good},
		"missing data dir":  {"backup", "--data", filepath.Join(t.TempDir(), "nope"), filepath.Join(t.TempDir(), "b.db")},
		"output exists":     {"backup", "--data", good, existing},
		"output is source":  {"backup", "--data", good, filepath.Join(good, "velo.db")},
		"output dir absent": {"backup", "--data", good, filepath.Join(t.TempDir(), "no", "b.db")},
		"not sqlite":        {"backup", "--data", notDB, filepath.Join(t.TempDir(), "b.db")},
		"velo.db is a dir":  {"backup", "--data", dirAsDB, filepath.Join(t.TempDir(), "b.db")},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			if err := Run(args); err == nil {
				t.Fatalf("velo %v should fail", args)
			}
		})
	}
	if b, _ := os.ReadFile(existing); string(b) != "keep" {
		t.Fatal("existing output overwritten")
	}
	if _, err := os.Stat(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("backup created the missing data dir")
	}
}

// A data directory the backup user cannot write (a read-only mount, or a
// server running as another user that was stopped cleanly). Backup only
// reads, so it should still work.
func TestQARunBackupReadOnlyDataDir(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	dataDir := filepath.Join(t.TempDir(), "data")
	st, err := db.Open(filepath.Join(dataDir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := os.Chmod(dataDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dataDir, 0o755) })
	out := filepath.Join(t.TempDir(), "b.db")
	if err := Run([]string{"backup", "--data", dataDir, out}); err != nil {
		t.Fatalf("velo backup of a read-only data dir: %v", err)
	}
}

// The output path is a file name, not an SQLite URI. VACUUM INTO reads a
// name starting with "file:" as a URI, so `velo backup file:b.db` reports
// "Backed up ... to file:b.db" but writes b.db, and the "already exists"
// check looks at the wrong file.
func TestQARunBackupOutputNamedLikeURI(t *testing.T) {
	data := t.TempDir()
	st, err := db.Open(filepath.Join(data, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	work := t.TempDir()
	t.Chdir(work)
	if err := Run([]string{"backup", "--data", data, "file:b.db"}); err != nil {
		t.Fatalf("velo backup: %v", err)
	}
	entries, _ := os.ReadDir(work)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 1 || names[0] != "file:b.db" {
		t.Fatalf("backup to %q wrote %v", "file:b.db", names)
	}
}
