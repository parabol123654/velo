package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/web"
)

// emptyServer is a Velo server with no users yet.
func emptyServer(t *testing.T) (string, *db.Store) {
	t.Helper()
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	distFS, _ := web.DistFS()
	srv, _ := server.New(st, dir, distFS)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts.URL, st
}

func ownConfigDir(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	t.Setenv("VELO_URL", "")
	t.Setenv("VELO_TOKEN", "")
}

// withStdin runs f with stdin reading text.
func withStdin(t *testing.T, text string, f func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = w.WriteString(text); w.Close() }()
	saved := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = saved; r.Close() }()
	f()
}

// Gap 33: the first admin and a token can be made without a browser.
func TestSetupMakesTheFirstAdminAndAToken(t *testing.T) {
	ownConfigDir(t)
	url, st := emptyServer(t)
	t.Setenv("VELO_PASSWORD", "secret123")
	out, err := captureStdout(t, func() error {
		return Run([]string{"setup", "--url", url, "--email", "Ada@Velo.dev", "--name", "Ada"})
	})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if strings.Contains(out, "velo_") {
		t.Errorf("setup printed the token: %q", out)
	}
	cfg := client.LoadConfig("", "")
	if cfg.URL != url || !strings.HasPrefix(cfg.Token, "velo_") {
		t.Fatalf("saved config = %+v", cfg)
	}
	who, err := client.New(cfg.URL, cfg.Token).Whoami()
	if err != nil || who == nil || who.Role != "admin" || who.Email != "ada@velo.dev" {
		t.Fatalf("the saved token is %+v %v, want the new admin", who, err)
	}
	// The session used to make the token is not left behind.
	var sessions int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("%d sessions left (%v)", sessions, err)
	}
	// A second setup is refused: the server has its admin.
	if err := runErr(t, "setup", "--url", url, "--email", "eve@velo.dev", "--name", "Eve"); err == nil || !strings.Contains(err.Error(), "velo login") {
		t.Fatalf("second setup: %v, want a refusal that points at velo login", err)
	}
}

func TestSetupReadsThePasswordFromStdin(t *testing.T) {
	ownConfigDir(t)
	url, _ := emptyServer(t)
	t.Setenv("VELO_PASSWORD", "")
	var err error
	withStdin(t, "secret123\n", func() {
		err = runErr(t, "setup", "--url", url, "--email", "ada@velo.dev", "--name", "Ada", "--password-stdin")
	})
	if err != nil {
		t.Fatalf("setup --password-stdin: %v", err)
	}
	if cfg := client.LoadConfig("", ""); !strings.HasPrefix(cfg.Token, "velo_") {
		t.Fatalf("no token saved: %+v", cfg)
	}
}

func TestSetupNeedsAPassword(t *testing.T) {
	ownConfigDir(t)
	url, st := emptyServer(t)
	t.Setenv("VELO_PASSWORD", "")
	err := runErr(t, "setup", "--url", url, "--email", "ada@velo.dev", "--name", "Ada")
	if err == nil || !strings.Contains(err.Error(), "VELO_PASSWORD") || !strings.Contains(err.Error(), "--password-stdin") {
		t.Fatalf("setup without a password: %v", err)
	}
	if has, _ := st.HasUsers(); has {
		t.Fatal("setup without a password made a user")
	}
	for _, flagged := range []string{"--password", "--password=secret123"} {
		if err := runErr(t, "setup", "--url", url, "--email", "a@b.c", "--name", "A", flagged, "secret123"); err == nil {
			t.Fatalf("setup accepted %s on the command line", flagged)
		}
	}
}

// An existing user gets a token with their email and password.
func TestLoginWithEmailAndPassword(t *testing.T) {
	ownConfigDir(t)
	url, st := emptyServer(t)
	if _, err := st.CreateFirstAdmin("ada@velo.dev", "Ada", "secret123"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VELO_PASSWORD", "wrong-password")
	if err := runErr(t, "login", "--url", url, "--email", "ada@velo.dev"); err == nil {
		t.Fatal("login with a wrong password succeeded")
	}
	if cfg := client.LoadConfig("", ""); cfg.Token != "" {
		t.Fatalf("a refused login saved %+v", cfg)
	}
	t.Setenv("VELO_PASSWORD", "secret123")
	out, err := captureStdout(t, func() error { return Run([]string{"login", "--url", url, "--email", "ada@velo.dev"}) })
	if err != nil || !strings.Contains(out, "Ada") {
		t.Fatalf("login --email: %q %v", out, err)
	}
	cfg := client.LoadConfig("", "")
	if who, err := client.New(cfg.URL, cfg.Token).Whoami(); err != nil || who == nil || who.Email != "ada@velo.dev" {
		t.Fatalf("saved token is %+v %v", who, err)
	}
	if n := sessionCount(t, st); n != 0 {
		t.Fatalf("login --email left %d sessions", n)
	}
	if err := runErr(t, "login", "--url", url, "--email", "ada@velo.dev", "--token", cfg.Token); err == nil {
		t.Fatal("login took both --email and --token")
	}
}

func sessionCount(t *testing.T, st *db.Store) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// When making the token fails, the session used for it is still ended and
// nothing is saved.
func TestSetupEndsTheSessionWhenTheTokenFails(t *testing.T) {
	ownConfigDir(t)
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	distFS, _ := web.DistFS()
	srv, _ := server.New(st, dir, distFS)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tokens" {
			http.Error(w, `{"error":"no tokens today"}`, http.StatusInternalServerError)
			return
		}
		srv.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	t.Setenv("VELO_PASSWORD", "secret123")
	if err := runErr(t, "setup", "--url", ts.URL, "--email", "ada@velo.dev", "--name", "Ada"); err == nil {
		t.Fatal("setup succeeded without a token")
	}
	if n := sessionCount(t, st); n != 0 {
		t.Fatalf("a failed setup left %d sessions", n)
	}
	if cfg := client.LoadConfig("", ""); cfg.Token != "" {
		t.Fatalf("a failed setup saved %+v", cfg)
	}
}
