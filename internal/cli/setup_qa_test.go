package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/web"
)

const qaSecret = "Pa55-qa-secret-XYZ"

// qaRunAll runs velo with args and returns stdout, stderr and the error.
func qaRunAll(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out string
	errText, err := captureStderr(t, func() error {
		var e error
		out, e = captureStdout(t, func() error { return Run(args) })
		return e
	})
	return out, errText, err
}

// qaNoSecrets fails when a password, a session or an API token shows up in
// what velo printed or returned.
func qaNoSecrets(t *testing.T, what, out, errText string, err error, extra ...string) {
	t.Helper()
	all := out + "\n" + errText
	if err != nil {
		all += "\n" + err.Error()
	}
	for _, s := range append([]string{qaSecret, "vs_", "velo_"}, extra...) {
		if strings.Contains(all, s) {
			t.Errorf("%s: %q appears in the output: %q", what, s, all)
		}
	}
}

func qaWrappedServer(t *testing.T, wrap func(next http.Handler) http.Handler) (string, *db.Store) {
	t.Helper()
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	distFS, _ := web.DistFS()
	srv, _ := server.New(st, dir, distFS)
	ts := httptest.NewServer(wrap(srv))
	t.Cleanup(ts.Close)
	return ts.URL, st
}

func qaNoConfig(t *testing.T, what string) {
	t.Helper()
	if _, err := os.Stat(client.ConfigPath()); err == nil {
		b, _ := os.ReadFile(client.ConfigPath())
		t.Errorf("%s saved a config: %s", what, b)
	}
}

func qaRows(t *testing.T, st *db.Store, table string) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Secrets never show, whatever way setup or login fails or succeeds.
func TestQASetupAndLoginNeverPrintSecrets(t *testing.T) {
	ownConfigDir(t)
	t.Setenv("VELO_PASSWORD", qaSecret)

	url, st := emptyServer(t)
	for _, tc := range []struct {
		name string
		args []string
		env  string
	}{
		{"bad email", []string{"setup", "--url", url, "--email", "not-an-email", "--name", "Ada"}, qaSecret},
		{"short password", []string{"setup", "--url", url, "--email", "ada@velo.dev", "--name", "Ada"}, "abc"},
		{"long password", []string{"setup", "--url", url, "--email", "ada@velo.dev", "--name", "Ada"}, strings.Repeat("x", 73) + qaSecret},
		{"login unknown user", []string{"login", "--url", url, "--email", "nobody@velo.dev"}, qaSecret},
	} {
		t.Setenv("VELO_PASSWORD", tc.env)
		out, errText, err := qaRunAll(t, tc.args...)
		if err == nil {
			t.Errorf("%s: succeeded", tc.name)
		}
		qaNoSecrets(t, tc.name, out, errText, err, tc.env)
	}
	if n := qaRows(t, st, "users"); n != 0 {
		t.Fatalf("failed setups made %d users", n)
	}
	qaNoConfig(t, "failed setups")

	t.Setenv("VELO_PASSWORD", qaSecret)
	// A server that answers 500 to everything.
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "internal error", http.StatusInternalServerError)
	}))
	t.Cleanup(broken.Close)
	for _, cmd := range [][]string{
		{"setup", "--url", broken.URL, "--email", "ada@velo.dev", "--name", "Ada"},
		{"login", "--url", broken.URL, "--email", "ada@velo.dev"},
	} {
		out, errText, err := qaRunAll(t, cmd...)
		if err == nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("%s on a 500 server: %v", cmd[0], err)
		}
		qaNoSecrets(t, cmd[0]+" 500", out, errText, err)
	}

	// An unreachable server.
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
	for _, cmd := range [][]string{
		{"setup", "--url", deadURL, "--email", "ada@velo.dev", "--name", "Ada"},
		{"login", "--url", deadURL, "--email", "ada@velo.dev"},
	} {
		out, errText, err := qaRunAll(t, cmd...)
		if err == nil || !strings.Contains(err.Error(), "could not reach") {
			t.Errorf("%s on a dead server: %v", cmd[0], err)
		}
		qaNoSecrets(t, cmd[0]+" unreachable", out, errText, err)
	}
	qaNoConfig(t, "setups against broken servers")

	// Success: setup then login print neither the password nor the tokens.
	out, errText, err := qaRunAll(t, "setup", "--url", url, "--email", "ada@velo.dev", "--name", "Ada")
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	qaNoSecrets(t, "setup ok", out, errText, err)
	out, errText, err = qaRunAll(t, "login", "--url", url, "--email", "ada@velo.dev")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	qaNoSecrets(t, "login ok", out, errText, err)
	if n := sessionCount(t, st); n != 0 {
		t.Fatalf("%d sessions left", n)
	}
}

// What --password-stdin takes from stdin, and that it wins over VELO_PASSWORD.
func TestQAPasswordStdinShapes(t *testing.T) {
	for _, tc := range []struct {
		name, stdin, env string
		want             string // the password the admin ends up with; "" = refused
	}{
		{"spaces and unicode", "  pa ss wörd ✓ \n", "", "  pa ss wörd ✓ "},
		{"CRLF", "secret123\r\n", "", "secret123"},
		{"no newline", "secret123", "", "secret123"},
		{"several lines", "secret123\nsecond-line\nthird\n", "", "secret123"},
		{"only newlines", "\n\n\n", "", ""},
		{"empty stdin", "", "", ""},
		{"stdin wins over VELO_PASSWORD", "from-stdin\n", "from-env-1", "from-stdin"},
		{"empty stdin does not fall back to VELO_PASSWORD", "", "from-env-1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ownConfigDir(t)
			url, st := emptyServer(t)
			t.Setenv("VELO_PASSWORD", tc.env)
			var out, errText string
			var err error
			withStdin(t, tc.stdin, func() {
				out, errText, err = qaRunAll(t, "setup", "--url", url, "--email", "ada@velo.dev", "--name", "Ada", "--password-stdin")
			})
			if tc.want == "" {
				if err == nil || !strings.Contains(err.Error(), "no password") {
					t.Fatalf("setup: %v, want a no password error", err)
				}
				if n := qaRows(t, st, "users"); n != 0 {
					t.Fatalf("made %d users", n)
				}
				qaNoConfig(t, tc.name)
				return
			}
			if err != nil {
				t.Fatalf("setup: %v", err)
			}
			qaNoSecrets(t, tc.name, out, errText, err, tc.want)
			if _, err := st.AuthenticatePassword("ada@velo.dev", tc.want); err != nil {
				t.Fatalf("the password set is not %q: %v", tc.want, err)
			}
		})
	}
}

func TestQASetupValidationSavesNothing(t *testing.T) {
	ownConfigDir(t)
	url, st := emptyServer(t)
	for _, tc := range []struct {
		email, name, pw, want string
	}{
		{"not-an-email", "Ada", "secret123", "valid email"},
		{"ada@velo.dev", "Ada", "abc", "at least 6"},
		{"ada@velo.dev", "Ada", strings.Repeat("p", 73), "at most 72"},
	} {
		t.Setenv("VELO_PASSWORD", tc.pw)
		err := runErr(t, "setup", "--url", url, "--email", tc.email, "--name", tc.name)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "400") {
			t.Errorf("setup %q/%q: %v, want a 400 with %q", tc.email, tc.pw, err, tc.want)
		}
	}
	// Missing or blank flags are refused before any request.
	t.Setenv("VELO_PASSWORD", "secret123")
	for _, args := range [][]string{
		{"setup", "--url", url, "--name", "Ada"},
		{"setup", "--url", url, "--email", "ada@velo.dev"},
		{"setup", "--url", url, "--email", "ada@velo.dev", "--name", "   "},
		{"setup", "--url", url, "--email", "  ", "--name", "Ada"},
	} {
		if err := runErr(t, args...); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("%v: %v, want usage", args, err)
		}
	}
	if n := qaRows(t, st, "users"); n != 0 {
		t.Fatalf("made %d users", n)
	}
	if n := sessionCount(t, st); n != 0 {
		t.Fatalf("%d sessions", n)
	}
	qaNoConfig(t, "refused setups")
}

// Setup on an installed server: refusal pointing at velo login, the old
// config kept byte for byte.
func TestQASetupOnInstalledServerKeepsConfig(t *testing.T) {
	ownConfigDir(t)
	url, st := emptyServer(t)
	if _, err := st.CreateFirstAdmin("ada@velo.dev", "Ada", "secret123"); err != nil {
		t.Fatal(err)
	}
	if err := client.SaveConfig(client.Config{URL: "http://old.example", Token: "velo_oldtoken"}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(client.ConfigPath())
	t.Setenv("VELO_PASSWORD", "secret123")
	_, _, err := qaRunAll(t, "setup", "--url", url, "--email", "eve@velo.dev", "--name", "Eve")
	if err == nil || !strings.Contains(err.Error(), "velo login --url "+url) {
		t.Fatalf("setup on an installed server: %v", err)
	}
	after, _ := os.ReadFile(client.ConfigPath())
	if string(before) != string(after) {
		t.Fatalf("config changed:\n%s\n->\n%s", before, after)
	}
	if n := qaRows(t, st, "users"); n != 1 {
		t.Fatalf("%d users", n)
	}
	if n := sessionCount(t, st); n != 0 {
		t.Fatalf("%d sessions", n)
	}
}

// Refused setups and wrong passwords share the login counter: after five,
// the CLI reports the 429 plainly.
func TestQASetupAndLoginRateLimited(t *testing.T) {
	ownConfigDir(t)
	url, st := emptyServer(t)
	if _, err := st.CreateFirstAdmin("ada@velo.dev", "Ada", "secret123"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VELO_PASSWORD", "secret123")
	var last error
	for i := 0; i < 6; i++ {
		last = runErr(t, "setup", "--url", url, "--email", "eve@velo.dev", "--name", "Eve")
	}
	if last == nil || !strings.Contains(last.Error(), "429") || !strings.Contains(last.Error(), "too many") {
		t.Fatalf("6th refused setup: %v, want a 429", last)
	}
	t.Logf("6th setup: %v", last)

	url2, st2 := emptyServer(t)
	if _, err := st2.CreateFirstAdmin("ada@velo.dev", "Ada", "secret123"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VELO_PASSWORD", "wrong-password")
	for i := 0; i < 5; i++ {
		if err := runErr(t, "login", "--url", url2, "--email", "ada@velo.dev"); err == nil || !strings.Contains(err.Error(), "401") {
			t.Fatalf("wrong password %d: %v", i, err)
		}
	}
	t.Setenv("VELO_PASSWORD", "secret123")
	err := runErr(t, "login", "--url", url2, "--email", "ada@velo.dev")
	if err == nil || !strings.Contains(err.Error(), "429") || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("login after 5 failures: %v, want a 429", err)
	}
	qaNoConfig(t, "rate-limited attempts")
	if n := sessionCount(t, st2); n != 0 {
		t.Fatalf("%d sessions", n)
	}
}

func TestQALoginAccounts(t *testing.T) {
	ownConfigDir(t)
	url, st := emptyServer(t)
	if _, err := st.CreateFirstAdmin("ada@velo.dev", "Ada", "secret123"); err != nil {
		t.Fatal(err)
	}
	bob, err := st.CreateUserDirect("bob@velo.dev", "Bob", "bobsecret", "member")
	if err != nil {
		t.Fatal(err)
	}
	carl, err := st.CreateUserDirect("carl@velo.dev", "Carl", "carlsecret", "member")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`UPDATE users SET disabled_at = CURRENT_TIMESTAMP WHERE id = ?`, carl.ID); err != nil {
		t.Fatal(err)
	}

	// A disabled user is refused, and nothing is saved.
	t.Setenv("VELO_PASSWORD", "carlsecret")
	if err := runErr(t, "login", "--url", url, "--email", "carl@velo.dev"); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("disabled user login: %v", err)
	}
	qaNoConfig(t, "disabled user's login")

	// A member gets a token with the member's own access.
	t.Setenv("VELO_PASSWORD", "bobsecret")
	if err := runErr(t, "login", "--url", url, "--email", "BOB@velo.dev"); err != nil {
		t.Fatalf("member login: %v", err)
	}
	cfg := client.LoadConfig("", "")
	who, err := client.New(cfg.URL, cfg.Token).Whoami()
	if err != nil || who == nil || who.ID != bob.ID || who.Role != "member" {
		t.Fatalf("member token is %+v %v", who, err)
	}
	req, _ := http.NewRequest("POST", url+"/api/users", strings.NewReader(`{"email":"x@velo.dev","name":"X","password":"secret123"}`))
	req.Header.Set("Authorization", "Bearer "+cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("member token on an admin endpoint: %d, want 403", resp.StatusCode)
	}
	if n := sessionCount(t, st); n != 0 {
		t.Fatalf("%d sessions", n)
	}
	var name string
	if err := st.DB().QueryRow(`SELECT name FROM api_tokens WHERE user_id = ?`, bob.ID).Scan(&name); err != nil || !strings.HasPrefix(name, "velo CLI") {
		t.Fatalf("token name %q %v", name, err)
	}
}

// A failed logout is a warning: the token is still saved, and the warning
// does not show the session.
func TestQALogoutFailureIsAWarning(t *testing.T) {
	ownConfigDir(t)
	url, st := qaWrappedServer(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/auth/logout" {
				http.Error(w, "nope", http.StatusInternalServerError)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	t.Setenv("VELO_PASSWORD", qaSecret)
	out, errText, err := qaRunAll(t, "setup", "--url", url, "--email", "ada@velo.dev", "--name", "Ada")
	if err != nil {
		t.Fatalf("setup with a failing logout: %v", err)
	}
	if !strings.Contains(errText, "could not end the sign-in session") {
		t.Fatalf("no warning on stderr: %q", errText)
	}
	qaNoSecrets(t, "failed logout", out, errText, err)
	if cfg := client.LoadConfig("", ""); !strings.HasPrefix(cfg.Token, "velo_") {
		t.Fatalf("token not saved: %+v", cfg)
	}
	if n := sessionCount(t, st); n != 1 {
		t.Fatalf("%d sessions, want the one the failed logout left", n)
	}
}

// When the config cannot be written, the session is ended, and the API
// token just made (whose value is now lost) is not left on the server.
func TestQASetupConfigUnwritable(t *testing.T) {
	ownConfigDir(t)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", blocker) // a file: velo/ cannot be made in it
	url, st := emptyServer(t)
	t.Setenv("VELO_PASSWORD", qaSecret)
	out, errText, err := qaRunAll(t, "setup", "--url", url, "--email", "ada@velo.dev", "--name", "Ada")
	if err == nil {
		t.Fatal("setup succeeded without saving the token")
	}
	qaNoSecrets(t, "unwritable config", out, errText, err)
	if n := sessionCount(t, st); n != 0 {
		t.Fatalf("%d sessions", n)
	}
	if n := qaRows(t, st, "api_tokens"); n != 0 {
		t.Errorf("an unsaved setup left %d API tokens on the server, whose value nobody has", n)
	}
}

func TestQASetupURLShapes(t *testing.T) {
	ownConfigDir(t)
	url, st := emptyServer(t)
	t.Setenv("VELO_PASSWORD", "secret123")

	// A wrong path: refused, nothing made or saved.
	_, _, err := qaRunAll(t, "setup", "--url", url+"/velo", "--email", "ada@velo.dev", "--name", "Ada")
	if err == nil {
		t.Fatal("setup on a wrong path succeeded")
	}
	t.Logf("wrong path: %v", err)
	if len(err.Error()) > 500 {
		t.Errorf("wrong path error is %d bytes long: %.300q", len(err.Error()), err.Error())
	}
	if n := qaRows(t, st, "users"); n != 0 {
		t.Fatalf("%d users", n)
	}
	qaNoConfig(t, "setup on a wrong path")

	// A trailing slash works, and the saved config works.
	if err := runErr(t, "setup", "--url", url+"/", "--email", "ada@velo.dev", "--name", "Ada"); err != nil {
		t.Fatalf("setup with a trailing slash: %v", err)
	}
	if n := sessionCount(t, st); n != 0 {
		t.Fatalf("%d sessions after a trailing-slash setup", n)
	}
	if err := runErr(t, "project", "list"); err != nil {
		t.Fatalf("project list with the saved config: %v", err)
	}
}

// After setup, other commands and velo mcp work with the saved token.
func TestQAAfterSetupCommandsAndMCPWork(t *testing.T) {
	ownConfigDir(t)
	url, _ := emptyServer(t)
	t.Setenv("VELO_PASSWORD", "secret123")
	if err := runErr(t, "setup", "--url", url, "--email", "ada@velo.dev", "--name", "Ada"); err != nil {
		t.Fatal(err)
	}
	if err := runErr(t, "project", "create", "QA", "QA project"); err != nil {
		t.Fatalf("project create: %v", err)
	}
	if err := runErr(t, "issue", "create", "--project", "QA", "--title", "First"); err != nil {
		t.Fatalf("issue create: %v", err)
	}
	out, err := captureStdout(t, func() error { return Run([]string{"issue", "list", "--json"}) })
	if err != nil || !strings.Contains(out, "QA-1") {
		t.Fatalf("issue list: %q %v", out, err)
	}

	reqs := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"qa","version":"1"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_projects","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_issue","arguments":{"ref":"QA-404"}}}`,
	}, "\n") + "\n"
	var mcpOut string
	withStdin(t, reqs, func() {
		mcpOut, err = captureStdout(t, func() error { return Run([]string{"mcp"}) })
	})
	if err != nil {
		t.Fatalf("mcp: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(mcpOut), "\n")
	if len(lines) != 3 {
		t.Fatalf("mcp gave %d lines: %s", len(lines), mcpOut)
	}
	if !strings.Contains(lines[1], "QA project") || strings.Contains(lines[1], `"isError":true`) {
		t.Fatalf("list_projects: %s", lines[1])
	}
	if !strings.Contains(lines[2], "error") && !strings.Contains(lines[2], `"isError":true`) {
		t.Fatalf("get_issue of an unknown issue: %s", lines[2])
	}
}

// velo login --token is unchanged; mixed and stray arguments are refused.
func TestQALoginTokenAndArgs(t *testing.T) {
	ownConfigDir(t)
	url, st := emptyServer(t)
	admin, err := st.CreateFirstAdmin("ada@velo.dev", "Ada", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := st.CreateAPIToken(admin.ID, "qa", db.TokenScope{})
	if err != nil {
		t.Fatal(err)
	}
	if err := runErr(t, "login", "--url", url, "--token", "velo_bogus"); err == nil {
		t.Fatal("login took a bad token")
	}
	qaNoConfig(t, "bad token")
	if err := runErr(t, "login", "--url", url); err == nil || !strings.Contains(err.Error(), "--token") || !strings.Contains(err.Error(), "--email") {
		t.Fatalf("login without anything: %v", err)
	}
	if err := runErr(t, "login", "--url", url, "--token", tok); err != nil {
		t.Fatalf("login --token: %v", err)
	}
	if cfg := client.LoadConfig("", ""); cfg.Token != tok || cfg.URL != url {
		t.Fatalf("saved %+v", cfg)
	}

	t.Setenv("VELO_PASSWORD", "secret123")
	before, _ := os.ReadFile(client.ConfigPath())
	for _, args := range [][]string{
		{"login", "--url", url, "--email", "ada@velo.dev", "--token", tok},
		{"login", "--url", url, "--token", tok, "--email", "ada@velo.dev"},
		{"login", "--url", url, "--email", "ada@velo.dev", "extra"},
		{"login", "extra", "--url", url, "--email", "ada@velo.dev"},
		{"setup", "--url", url, "--email", "ada@velo.dev", "--name", "Ada", "extra"},
		{"setup", "extra", "--url", url, "--email", "ada@velo.dev", "--name", "Ada"},
		{"setup", "--url", url, "--email", "ada@velo.dev", "--name", "Ada", "--password", "secret123"},
	} {
		if err := runErr(t, args...); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
	after, _ := os.ReadFile(client.ConfigPath())
	if string(before) != string(after) {
		t.Fatalf("refused commands changed the config")
	}
	if n := sessionCount(t, st); n != 0 {
		t.Fatalf("%d sessions", n)
	}
	if n := qaRows(t, st, "api_tokens"); n != 1 {
		t.Fatalf("%d API tokens, want only the first", n)
	}
}

// Two setups at once: exactly one admin; the other is told to log in.
func TestQAConcurrentSetups(t *testing.T) {
	for round := 0; round < 3; round++ {
		ownConfigDir(t)
		url, st := emptyServer(t)
		t.Setenv("VELO_PASSWORD", "secret123")
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i := range errs {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				email := []string{"ada@velo.dev", "eve@velo.dev"}[i]
				errs[i] = Run([]string{"setup", "--url", url, "--email", email, "--name", "N"})
			}(i)
		}
		wg.Wait()
		ok, refused := 0, 0
		for _, err := range errs {
			switch {
			case err == nil:
				ok++
			case strings.Contains(err.Error(), "velo login"):
				refused++
			default:
				t.Errorf("round %d: unexpected error %v", round, err)
			}
		}
		if ok != 1 || refused != 1 {
			t.Fatalf("round %d: %d ok, %d refused (%v)", round, ok, refused, errs)
		}
		var admins int
		if err := st.DB().QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'admin'`).Scan(&admins); err != nil || admins != 1 {
			t.Fatalf("round %d: %d admins (%v)", round, admins, err)
		}
		if n := sessionCount(t, st); n != 0 {
			t.Fatalf("round %d: %d sessions", round, n)
		}
	}
}
