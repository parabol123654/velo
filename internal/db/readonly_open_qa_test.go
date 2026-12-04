package db

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Data left by the old Docker image (root-owned) after an unclean stop keeps
// its -wal and -shm files. Velo, now not root, must refuse to start on it
// (README: it stops with "attempt to write a readonly database") instead of
// opening it read-only, passing the health check, and failing every write.
func TestOpenRefusesUnwritableDatabaseWithWAL(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write files without write permission")
	}
	src := filepath.Join(t.TempDir(), "velo.db")
	st, err := Open(src)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// Copy while still open: the -wal and -shm files stay, as after a kill.
	dir := t.TempDir()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(src + suffix)
		if err != nil {
			t.Fatalf("read %s: %v", suffix, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "velo.db"+suffix), b, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.Close()
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	st2, err := Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		// Refused: the operator sees the error at start, naming the cause.
		if !strings.Contains(err.Error(), "readonly") {
			t.Fatalf("refused for another reason: %v", err)
		}
		return
	}
	defer st2.Close()
	_, werr := st2.CreateProject("QA", "QA", "")
	t.Fatalf("Open succeeded on a database it cannot write; a later write fails with: %v", werr)
}
