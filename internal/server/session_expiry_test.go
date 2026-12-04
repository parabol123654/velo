package server

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/web"
)

// Starting the server clears sessions that expired while it was down.
func TestNewDeletesExpiredSessions(t *testing.T) {
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	u, _ := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	st.CreateSession(u.ID, -time.Hour)
	distFS, _ := web.DistFS()
	if _, err := New(st, dir, distFS); err != nil {
		t.Fatal(err)
	}
	var n int
	st.DB().QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d expired sessions left after start", n)
	}
}

// A stream opened with a session ends once the session expires, checked at
// each keepalive; a token's stream goes on.
func TestStreamEndsWhenSessionExpires(t *testing.T) {
	ts, srv := newTestServer(t)
	srv.hub.keepalive = 20 * time.Millisecond
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	sess := sessionOf(t, body)
	_, body = call(t, "POST", ts.URL+"/api/tokens", sess, `{"name":"t"}`)
	var created struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal([]byte(body), &created); err != nil || created.Token == "" {
		t.Fatalf("create token: %s", body)
	}
	tok := created.Token

	viaSession := openStream(t, ts, bearer(sess))
	viaToken := openStream(t, ts, bearer(tok))
	if _, err := srv.store.DB().Exec(`UPDATE sessions SET expires_at = ?`, time.Now().UTC().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !streamEnds(viaSession) {
		t.Fatal("the stream outlived its expired session")
	}
	if streamEnds(viaToken) {
		t.Fatal("a token's stream ended")
	}
}
