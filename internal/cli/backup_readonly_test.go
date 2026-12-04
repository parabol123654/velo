package cli

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

func tableNames(t *testing.T, path string) []string {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rows, err := conn.Query(`SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	return names
}

// Gap 14: a CLI newer than the running server must not change the schema
// under it, so backup copies the database as it is and never migrates.
func TestBackupDoesNotMigrateSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "velo.db")
	conn, err := sql.Open("sqlite", "file:"+filepath.ToSlash(src))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`CREATE TABLE old_only (x TEXT); INSERT INTO old_only VALUES ('kept')`); err != nil {
		t.Fatal(err)
	}
	conn.Close()

	out := filepath.Join(t.TempDir(), "backup.db")
	if err := runBackup([]string{"--data", dir, out}); err != nil {
		t.Fatalf("backup: %v", err)
	}
	if got := tableNames(t, src); len(got) != 1 || got[0] != "old_only" {
		t.Fatalf("source schema changed by backup: %v", got)
	}
	if got := tableNames(t, out); len(got) != 1 || got[0] != "old_only" {
		t.Fatalf("backup is not a copy of the source: %v", got)
	}
}

// Backup only reads, so a database file it cannot write is still backed up.
func TestBackupOfReadOnlyFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "velo.db")
	st, err := db.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := os.Chmod(src, 0o444); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "backup.db")
	if err := runBackup([]string{"--data", dir, out}); err != nil {
		t.Fatalf("backup of a read-only file: %v", err)
	}
	if got := tableNames(t, out); len(got) == 0 {
		t.Fatal("backup is empty")
	}
}
