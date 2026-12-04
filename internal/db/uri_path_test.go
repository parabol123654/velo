package db

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A data directory may contain '#', '?' or '%'. Unescaped, SQLite reads them
// as URI syntax: the path is cut short and mode=ro is lost, so backup made an
// empty file next to the database and reported success.
func TestPathWithURICharacters(t *testing.T) {
	for _, dir := range []string{"a#b", "a?b", "a%41b"} {
		t.Run(dir, func(t *testing.T) {
			root := t.TempDir()
			p := filepath.Join(root, dir, "velo.db")
			s, err := Open(p)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.DB().Exec(`CREATE TABLE marker (x)`); err != nil {
				t.Fatal(err)
			}
			s.Close()
			out := filepath.Join(root, "backup.db")
			if err := Backup(p, out); err != nil {
				t.Fatal(err)
			}
			b, err := Open(out)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			var n int
			if err := b.DB().QueryRow(`SELECT count(*) FROM sqlite_master WHERE name = 'marker'`).Scan(&n); err != nil || n != 1 {
				t.Fatalf("backup misses the marker table (n=%d, err=%v)", n, err)
			}
			entries, _ := os.ReadDir(root)
			for _, e := range entries {
				if e.Name() != dir && !strings.HasPrefix(e.Name(), "backup.db") {
					t.Errorf("stray file %q created next to the data directory", e.Name())
				}
			}
		})
	}
}
