package db

import (
	"path/filepath"
	"testing"
	"time"
)

// Expired sessions are removed in bulk, not only when someone presents one.
func TestDeleteExpiredSessions(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, _ := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	if _, _, err := st.CreateSession(u.ID, -time.Hour); err != nil {
		t.Fatal(err)
	}
	live, _, _ := st.CreateSession(u.ID, time.Hour)
	n, err := st.DeleteExpiredSessions()
	if err != nil || n != 1 {
		t.Fatalf("deleted %d, %v; want 1", n, err)
	}
	var left int
	st.DB().QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&left)
	if left != 1 {
		t.Fatalf("%d sessions left, want 1", left)
	}
	if _, err := st.GetUserBySession(live); err != nil {
		t.Fatalf("live session lost: %v", err)
	}
}
