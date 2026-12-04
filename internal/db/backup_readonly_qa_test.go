package db

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// fileState is what "the source stays byte-identical" means here.
type fileState struct {
	size  int64
	mtime time.Time
	sum   [32]byte
}

func stateOf(t *testing.T, path string) fileState {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fileState{fi.Size(), fi.ModTime(), sha256.Sum256(b)}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return names
}

// rawOpen opens a file without the Store's pragmas (rollback journal).
func rawOpen(t *testing.T, path string) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", fileURI(path))
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	return conn
}

func schemaOf(t *testing.T, path string) (string, int) {
	t.Helper()
	conn, err := sql.Open("sqlite", fileURI(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rows, err := conn.Query(`SELECT type, name, coalesce(sql, '') FROM sqlite_master ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var sb strings.Builder
	for rows.Next() {
		var typ, name, s string
		if err := rows.Scan(&typ, &name, &s); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&sb, "%s %s %s\n", typ, name, s)
	}
	var v int
	if err := conn.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return sb.String(), v
}

// Sources that this build would migrate (old schema), does not know
// (extra tables) or that come from a newer build (higher user_version) are
// read, never written.
func TestQABackupLeavesForeignSchemasByteIdentical(t *testing.T) {
	cases := map[string]string{
		// A v0.1-like database: issues without the columns added later.
		"older schema": `CREATE TABLE projects (id TEXT PRIMARY KEY, key TEXT, name TEXT);
			CREATE TABLE issues (id TEXT PRIMARY KEY, project_id TEXT, title TEXT);
			INSERT INTO projects VALUES ('p1', 'OLD', 'Old');
			INSERT INTO issues VALUES ('i1', 'p1', 'kept');`,
		"unknown extra tables": `CREATE TABLE future_feature (x TEXT);
			CREATE INDEX future_idx ON future_feature(x);
			CREATE VIEW future_view AS SELECT x FROM future_feature;
			INSERT INTO future_feature VALUES ('kept');`,
		"higher user_version": `CREATE TABLE t (x TEXT); INSERT INTO t VALUES ('kept');
			PRAGMA user_version = 999;`,
		"wal mode, newer build": `PRAGMA journal_mode = WAL; CREATE TABLE t (x TEXT);
			INSERT INTO t VALUES ('kept'); PRAGMA user_version = 7;`,
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "velo.db")
			conn := rawOpen(t, src)
			if _, err := conn.Exec(script); err != nil {
				t.Fatal(err)
			}
			conn.Close()
			// Make mtime comparison meaningful even on coarse clocks: pin it.
			pinned := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
			if err := os.Chtimes(src, pinned, pinned); err != nil {
				t.Fatal(err)
			}
			before := stateOf(t, src)
			schemaBefore, uvBefore := schemaOf(t, src)
			filesBefore := dirNames(t, dir)

			out := filepath.Join(t.TempDir(), "backup.db")
			if err := Backup(src, out); err != nil {
				t.Fatalf("Backup: %v", err)
			}

			if after := stateOf(t, src); after != before {
				t.Fatalf("source changed: before %+v after %+v", before, after)
			}
			if got := dirNames(t, dir); strings.Join(got, ",") != strings.Join(filesBefore, ",") {
				t.Fatalf("files next to the source changed: %v -> %v", filesBefore, got)
			}
			schemaAfter, uvAfter := schemaOf(t, src)
			if schemaAfter != schemaBefore || uvAfter != uvBefore {
				t.Fatalf("source schema changed:\n%s(uv %d)\n->\n%s(uv %d)", schemaBefore, uvBefore, schemaAfter, uvAfter)
			}
			schemaOut, uvOut := schemaOf(t, out)
			if schemaOut != schemaBefore || uvOut != uvBefore {
				t.Fatalf("copy differs from source:\n%s(uv %d)\nvs\n%s(uv %d)", schemaOut, uvOut, schemaBefore, uvBefore)
			}
		})
	}
}

// A server Store writes two rows per transaction while backups run; every
// copy must hold an even number of rows (a snapshot, never half a
// transaction), and the writer must never see an error (no SQLITE_BUSY).
func TestQABackupDuringConcurrentWrites(t *testing.T) {
	src := filepath.Join(t.TempDir(), "velo.db")
	st, err := Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.DB().Exec(`CREATE TABLE qa_pairs (n INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123"); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup
	var writeErr error
	var writes int
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			tx, err := st.DB().Begin()
			if err != nil {
				writeErr = err
				return
			}
			if _, err := tx.Exec(`INSERT INTO qa_pairs VALUES (?), (?)`, i, i); err != nil {
				tx.Rollback()
				writeErr = err
				return
			}
			if err := tx.Commit(); err != nil {
				writeErr = err
				return
			}
			writes++
		}
	}()

	outDir := t.TempDir()
	var backupErr error
	counts := []int{}
	for i := 0; i < 15; i++ {
		out := filepath.Join(outDir, fmt.Sprintf("b%d.db", i))
		if err := Backup(src, out); err != nil {
			backupErr = err
			break
		}
		c := rawOpen(t, out)
		var n int
		var check string
		if err := c.QueryRow(`SELECT count(*) FROM qa_pairs`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if err := c.QueryRow(`PRAGMA integrity_check`).Scan(&check); err != nil {
			t.Fatal(err)
		}
		var users int
		if err := c.QueryRow(`SELECT count(*) FROM users`).Scan(&users); err != nil {
			t.Fatal(err)
		}
		c.Close()
		if check != "ok" {
			t.Errorf("copy %d integrity_check: %s", i, check)
		}
		if n%2 != 0 {
			t.Errorf("copy %d holds half a transaction: %d rows", i, n)
		}
		if users != 1 {
			t.Errorf("copy %d lost the admin: %d users", i, users)
		}
		counts = append(counts, n)
	}
	close(stop)
	wg.Wait()
	if backupErr != nil {
		t.Fatalf("Backup during writes: %v", backupErr)
	}
	if writeErr != nil {
		t.Fatalf("server write failed during backup: %v", writeErr)
	}
	for i := 1; i < len(counts); i++ {
		if counts[i] < counts[i-1] {
			t.Errorf("copies went back in time: %v", counts)
		}
	}
	t.Logf("writes=%d copies=%v", writes, counts)
}

// copyFile copies src to dst if src exists.
func copyFile(t *testing.T, src, dst string) bool {
	t.Helper()
	b, err := os.ReadFile(src)
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return true
}

// An unclean stop leaves the last writes only in velo.db-wal. The copy must
// include them, and the main file must stay as it is (a read-only reader
// does not checkpoint).
func TestQABackupWithLeftoverWAL(t *testing.T) {
	for _, withShm := range []bool{true, false} {
		t.Run(fmt.Sprintf("shm=%v", withShm), func(t *testing.T) {
			live := filepath.Join(t.TempDir(), "velo.db")
			st, err := Open(live)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if _, err := st.DB().Exec(`CREATE TABLE qa_wal (x TEXT); INSERT INTO qa_wal VALUES ('only in wal')`); err != nil {
				t.Fatal(err)
			}

			// Snapshot the files while the store is still open: a crash.
			dir := t.TempDir()
			src := filepath.Join(dir, "velo.db")
			copyFile(t, live, src)
			if !copyFile(t, live+"-wal", src+"-wal") {
				t.Fatal("expected a -wal file while the store is open")
			}
			if withShm {
				copyFile(t, live+"-shm", src+"-shm")
			}
			before := stateOf(t, src)
			walBefore := stateOf(t, src+"-wal")

			out := filepath.Join(t.TempDir(), "backup.db")
			if err := Backup(src, out); err != nil {
				t.Fatalf("Backup with leftover WAL: %v", err)
			}
			if after := stateOf(t, src); after != before {
				t.Fatalf("main file changed (checkpoint by a read-only backup?)")
			}
			if after := stateOf(t, src+"-wal"); after.sum != walBefore.sum {
				t.Fatalf("-wal changed")
			}
			c := rawOpen(t, out)
			defer c.Close()
			var x string
			if err := c.QueryRow(`SELECT x FROM qa_wal`).Scan(&x); err != nil || x != "only in wal" {
				t.Fatalf("copy misses the WAL writes: %q %v", x, err)
			}
		})
	}
}

func TestQABackupBadSources(t *testing.T) {
	cases := map[string]func(root string) string{
		"missing":     func(root string) string { return filepath.Join(root, "velo.db") },
		"missing dir": func(root string) string { return filepath.Join(root, "nope", "velo.db") },
		"directory": func(root string) string {
			p := filepath.Join(root, "velo.db")
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
			return p
		},
		"not sqlite": func(root string) string {
			p := filepath.Join(root, "velo.db")
			if err := os.WriteFile(p, bytes.Repeat([]byte("not a sqlite file "), 100), 0o644); err != nil {
				t.Fatal(err)
			}
			return p
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			src := mk(root)
			var before *fileState
			if fi, err := os.Stat(src); err == nil && !fi.IsDir() {
				s := stateOf(t, src)
				before = &s
			}
			rootBefore := dirNames(t, root)
			outDir := t.TempDir()
			out := filepath.Join(outDir, "backup.db")
			if err := Backup(src, out); err == nil {
				t.Fatal("Backup should fail")
			}
			if names := dirNames(t, outDir); len(names) != 0 {
				t.Errorf("a failed backup left %v in the output dir; a retry would be refused", names)
			}
			if before != nil && stateOf(t, src) != *before {
				t.Errorf("source changed")
			}
			if got := dirNames(t, root); strings.Join(got, ",") != strings.Join(rootBefore, ",") {
				t.Errorf("Backup created files or dirs: %v -> %v", rootBefore, got)
			}
		})
	}
}

func makeWALSource(t *testing.T, dir string) string {
	t.Helper()
	src := filepath.Join(dir, "velo.db")
	st, err := Open(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123"); err != nil {
		t.Fatal(err)
	}
	st.Close()
	return src
}

func TestQABackupReadOnlyFileAndDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	t.Run("read-only file", func(t *testing.T) {
		dir := t.TempDir()
		src := makeWALSource(t, dir)
		if err := os.Chmod(src, 0o444); err != nil {
			t.Fatal(err)
		}
		before := stateOf(t, src)
		out := filepath.Join(t.TempDir(), "b.db")
		if err := Backup(src, out); err != nil {
			t.Fatalf("Backup: %v", err)
		}
		if stateOf(t, src) != before {
			t.Fatal("source changed")
		}
	})
	t.Run("read-only directory", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		src := makeWALSource(t, dir)
		filesBefore := dirNames(t, dir)
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o755) })
		before := stateOf(t, src)
		out := filepath.Join(t.TempDir(), "b.db")
		if err := Backup(src, out); err != nil {
			t.Fatalf("Backup from a read-only directory (files %v): %v", filesBefore, err)
		}
		if stateOf(t, src) != before {
			t.Fatal("source changed")
		}
		c := rawOpen(t, out)
		defer c.Close()
		var n int
		if err := c.QueryRow(`SELECT count(*) FROM users`).Scan(&n); err != nil || n != 1 {
			t.Fatalf("copy: %d users, %v", n, err)
		}
	})
	// The server (another user, say) has the database open, so -wal and
	// -shm exist; the backup cannot create files in the directory.
	t.Run("read-only directory, server running", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "data")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(dir, "velo.db")
		st, err := Open(src)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if _, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123"); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0o755) })
		out := filepath.Join(t.TempDir(), "b.db")
		if err := Backup(src, out); err != nil {
			t.Fatalf("Backup (files %v): %v", dirNames(t, dir), err)
		}
	})
}

func TestQABackupOutputEdgeCases(t *testing.T) {
	dir := t.TempDir()
	src := makeWALSource(t, dir)
	before := stateOf(t, src)

	t.Run("output exists", func(t *testing.T) {
		out := filepath.Join(t.TempDir(), "b.db")
		if err := os.WriteFile(out, []byte("precious"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := Backup(src, out); !errors.Is(err, ErrConflict) {
			t.Fatalf("want ErrConflict, got %v", err)
		}
		if b, _ := os.ReadFile(out); string(b) != "precious" {
			t.Fatal("existing output overwritten")
		}
	})
	t.Run("output is a directory", func(t *testing.T) {
		out := t.TempDir()
		if err := Backup(src, out); err == nil {
			t.Fatal("want an error")
		}
	})
	t.Run("output in missing dir", func(t *testing.T) {
		parent := t.TempDir()
		out := filepath.Join(parent, "missing", "b.db")
		if err := Backup(src, out); err == nil {
			t.Fatal("want an error")
		}
		if names := dirNames(t, parent); len(names) != 0 {
			t.Fatalf("created %v", names)
		}
	})
	t.Run("output same as source", func(t *testing.T) {
		if err := Backup(src, src); !errors.Is(err, ErrConflict) {
			t.Fatalf("want ErrConflict, got %v", err)
		}
		// Same file, other spelling.
		alt := filepath.Join(dir, ".", "..", filepath.Base(dir), "velo.db")
		if err := Backup(src, alt); !errors.Is(err, ErrConflict) {
			t.Fatalf("want ErrConflict, got %v", err)
		}
	})
	if stateOf(t, src) != before {
		t.Fatal("source changed")
	}
}

// Directory and file names that are URI syntax or need encoding, for the
// source (through fileURI) and for the output (VACUUM INTO's argument).
func TestQABackupOddPaths(t *testing.T) {
	names := []string{
		"with space", "ünïcødé ✓", "a#b", "a?b", "a%b", "a%25b", "trail?",
		"%", "?", "#", "a?mode=memory", "a&mode=rw", "a%3Fb", "x?vfs=unix-none",
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			src := makeWALSource(t, filepath.Join(root, name))
			before := stateOf(t, src)
			rootBefore := dirNames(t, root)

			outDir := filepath.Join(root, "out "+name)
			if err := os.Mkdir(outDir, 0o755); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(outDir, name+".db")
			if err := Backup(src, out); err != nil {
				t.Fatalf("Backup: %v", err)
			}
			if stateOf(t, src) != before {
				t.Fatal("source changed")
			}
			if got := dirNames(t, outDir); len(got) != 1 || got[0] != name+".db" {
				t.Fatalf("output dir holds %v, want exactly %q", got, name+".db")
			}
			if got := dirNames(t, root); len(got) != len(rootBefore)+1 {
				t.Fatalf("stray files next to the data dir: %v", got)
			}
			c, err := Open(out)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if has, err := c.HasUsers(); err != nil || !has {
				t.Fatalf("copy lacks the admin: %v %v", has, err)
			}
		})
	}
}
