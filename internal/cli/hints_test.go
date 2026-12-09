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

// CLI errors say what to do next (Known gap 30).

func hintServer(t *testing.T) (url, tok string) {
	t.Helper()
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	admin, _ := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	tok, _, _ = st.CreateAPIToken(admin.ID, "cli", db.TokenScope{})
	p, _ := st.CreateProject("DEV", "Dev", "")
	if _, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: p.Key, Title: "First"}); err != nil {
		t.Fatal(err)
	}
	distFS, _ := web.DistFS()
	srv, _ := server.New(st, dir, distFS)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts.URL, tok
}

func runErr(t *testing.T, args ...string) error {
	t.Helper()
	_, err := captureStdout(t, func() error { return Run(args) })
	return err
}

func TestBadTokenSaysHowToLogIn(t *testing.T) {
	url, _ := hintServer(t)
	err := runErr(t, "issue", "list", "--url", url, "--token", "velo_not_a_token")
	if err == nil || !strings.Contains(err.Error(), "velo login") || !strings.Contains(err.Error(), "VELO_TOKEN") {
		t.Fatalf("401: %v, want it to mention velo login and VELO_TOKEN", err)
	}
}

func TestNotFoundNamesTheReference(t *testing.T) {
	url, tok := hintServer(t)
	for _, args := range [][]string{
		{"issue", "show", "DEV-9"},
		{"issue", "update", "DEV-9", "--title", "x"},
		{"issue", "comment", "DEV-9", "hi"},
		{"issue", "claim", "DEV-9"},
		{"issue", "delete", "DEV-9"},
		{"issue", "check", "DEV-9", "item"},
		{"issue", "link", "DEV-1", "blocks", "DEV-9"},
	} {
		err := runErr(t, append(args, "--url", url, "--token", tok)...)
		if err == nil || !strings.Contains(err.Error(), "DEV-9") {
			t.Errorf("%v: %v, want it to name DEV-9", args, err)
		}
	}
	if err := runErr(t, "project", "show", "NOPE", "--url", url, "--token", tok); err == nil || !strings.Contains(err.Error(), "NOPE") {
		t.Errorf("project show NOPE: %v, want it to name NOPE", err)
	}
}

func TestFlagBeforeTheReference(t *testing.T) {
	url, tok := hintServer(t)
	for _, args := range [][]string{
		{"issue", "show", "--json", "DEV-1"},
		{"issue", "update", "--state", "Done", "DEV-1"},
		{"issue", "comment", "--url", url, "DEV-1", "hi"},
		{"issue", "link", "DEV-1", "--x", "blocks", "DEV-2"},
		{"issue", "unlink", "DEV-1", "--x", "DEV-2"},
		{"issue", "claim", "--x", "DEV-1"},
		{"issue", "check", "--index", "1", "DEV-1"},
		{"issue", "delete", "--x", "DEV-1"},
		{"project", "show", "--json", "DEV"},
		{"project", "export", "--format", "json", "DEV"},
	} {
		err := runErr(t, append(args, "--url", url, "--token", tok)...)
		if err == nil || !strings.Contains(err.Error(), "first") {
			t.Errorf("%v: %v, want it to say to put the reference first", args, err)
		}
		if err != nil && strings.Contains(err.Error(), "/api/") {
			t.Errorf("%v: a request was sent for a flag: %v", args, err)
		}
	}
	// A comment body may start with "-" (a Markdown list).
	if err := runErr(t, "issue", "comment", "DEV-1", "- item", "--url", url, "--token", tok); err != nil {
		t.Errorf("comment starting with -: %v", err)
	}
}

func TestBadStateListsTheStates(t *testing.T) {
	url, tok := hintServer(t)
	for _, args := range [][]string{
		{"issue", "update", "DEV-1", "--state", "Nope"},
		{"issue", "create", "--project", "DEV", "--title", "x", "--state", "Nope"},
	} {
		err := runErr(t, append(args, "--url", url, "--token", tok)...)
		if err == nil || !strings.Contains(err.Error(), "Nope") || !strings.Contains(err.Error(), "Todo") || !strings.Contains(err.Error(), "Done") {
			t.Errorf("%v: %v, want it to name Nope and list the states", args, err)
		}
	}
}

func TestLoginChecksTheToken(t *testing.T) {
	dir := t.TempDir() // its own config, not the package's shared one
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	url, tok := hintServer(t)
	if err := runErr(t, "login", "--url", url, "--token", "velo_not_a_token"); err == nil || !strings.Contains(err.Error(), "not saved") {
		t.Fatalf("login with a bad token: %v, want it refused and not saved", err)
	}
	if _, err := os.Stat(client.ConfigPath()); err == nil {
		t.Fatal("a refused token was saved")
	}
	if err := runErr(t, "login", "--url", unreachableURL, "--token", tok); err == nil || !strings.Contains(err.Error(), "not saved") {
		t.Fatalf("login to an unreachable server: %v", err)
	}
	out, err := captureStdout(t, func() error { return Run([]string{"login", "--url", url, "--token", tok}) })
	if err != nil || !strings.Contains(out, "admin@velo.dev") {
		t.Fatalf("good login: %q %v, want it to say who is logged in", out, err)
	}
	if cfg := client.LoadConfig("", ""); cfg.Token != tok {
		t.Fatalf("good token not saved: %+v", cfg)
	}
}

// velo mcp without a token still starts (a client may only list its tools),
// but says on stderr how to give it one.
func TestMCPWithoutATokenSaysHow(t *testing.T) {
	// An empty stdin, so the server stops at once wherever the test runs.
	empty, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	saved := os.Stdin
	os.Stdin = empty
	t.Cleanup(func() { os.Stdin = saved })
	out, err := captureStderr(t, func() error { return Run([]string{"mcp"}) })
	if err != nil {
		t.Fatalf("mcp without a token: %v", err)
	}
	if !strings.Contains(out, "velo login") || !strings.Contains(out, "VELO_TOKEN") {
		t.Fatalf("mcp without a token printed %q, want how to give one", out)
	}
}

// A 404 that says more than "not found" keeps the server's words.
func TestUnlinkNotLinkedKeepsTheServerMessage(t *testing.T) {
	url, tok := hintServer(t)
	if err := runErr(t, "issue", "create", "--project", "DEV", "--title", "Second", "--url", url, "--token", tok); err != nil {
		t.Fatal(err)
	}
	err := runErr(t, "issue", "unlink", "DEV-1", "DEV-2", "--url", url, "--token", tok)
	if err == nil || !strings.Contains(err.Error(), "not linked") {
		t.Fatalf("unlink of issues that are not linked: %v", err)
	}
}

// A server that answers but is not Velo (a wrong --url, say) is not reported
// as unreachable, and login does not suggest running velo login.
func TestLoginToSomethingElse(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html>not velo</html>"))
	}))
	t.Cleanup(html.Close)
	err := runErr(t, "login", "--url", html.URL, "--token", "velo_x")
	if err == nil || strings.Contains(err.Error(), "could not reach") || !strings.Contains(err.Error(), "not saved") {
		t.Fatalf("login to a server that is not Velo: %v", err)
	}
	unauthorized := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"proxy says no"}`, http.StatusUnauthorized)
	}))
	t.Cleanup(unauthorized.Close)
	err = runErr(t, "login", "--url", unauthorized.URL, "--token", "velo_x")
	if err == nil || strings.Contains(err.Error(), "Log in with") {
		t.Fatalf("login answered 401 suggests logging in: %v", err)
	}
}
