package cli

import (
	"bufio"
	"encoding/json"
	"errors"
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

// QA for Known gap 30 (CLI errors that say what to do next).

type qaHintEnv struct {
	url, tok string
	st       *db.Store
	admin    *db.User
}

// qaHintStore is hintServer plus the store, so tests can make other tokens
// and users. DEV has DEV-1; OPS has OPS-1.
func qaHintStore(t *testing.T) qaHintEnv {
	t.Helper()
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	admin, err := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := st.CreateAPIToken(admin.ID, "cli", db.TokenScope{})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"DEV", "OPS"} {
		p, err := st.CreateProject(key, key, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: p.Key, Title: "First"}); err != nil {
			t.Fatal(err)
		}
	}
	distFS, _ := web.DistFS()
	srv, err := server.New(st, dir, distFS)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return qaHintEnv{ts.URL, tok, st, admin}
}

func qaOwnConfig(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)
}

func qaToken(t *testing.T, e qaHintEnv, scope db.TokenScope) string {
	t.Helper()
	tok, _, err := e.st.CreateAPIToken(e.admin.ID, "qa", scope)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// A read-only or project-restricted token is a valid token: login saves it.
func TestQALoginAcceptsScopedTokens(t *testing.T) {
	e := qaHintStore(t)
	for name, scope := range map[string]db.TokenScope{
		"read-only":  {Access: "read"},
		"restricted": {Projects: []string{"OPS"}},
		"both":       {Access: "read", Projects: []string{"OPS"}},
	} {
		qaOwnConfig(t)
		tok := qaToken(t, e, scope)
		out, err := captureStdout(t, func() error { return Run([]string{"login", "--url", e.url, "--token", tok}) })
		if err != nil || !strings.Contains(out, "admin@velo.dev") {
			t.Errorf("%s token: login %q %v, want success", name, out, err)
			continue
		}
		if cfg := client.LoadConfig("", ""); cfg.Token != tok {
			t.Errorf("%s token not saved: %+v", name, cfg)
		}
	}
}

// A token of a disabled user is refused and not saved.
func TestQALoginRefusesDisabledUserToken(t *testing.T) {
	qaOwnConfig(t)
	e := qaHintStore(t)
	u, err := e.st.CreateUserDirect("bob@velo.dev", "Bob", "secret123", "member")
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := e.st.CreateAPIToken(u.ID, "bob", db.TokenScope{})
	if err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := e.st.UpdateUser(e.admin.ID, u.ID, db.UpdateUserInput{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	if err := runErr(t, "login", "--url", e.url, "--token", tok); err == nil || !strings.Contains(err.Error(), "not saved") {
		t.Fatalf("disabled user's token: %v, want refused", err)
	}
	if _, err := os.Stat(client.ConfigPath()); err == nil {
		t.Fatal("a disabled user's token was saved")
	}
}

// A saved config survives every refused login.
func TestQALoginRefusedKeepsSavedConfig(t *testing.T) {
	qaOwnConfig(t)
	e := qaHintStore(t)
	if _, err := captureStdout(t, func() error { return Run([]string{"login", "--url", e.url, "--token", e.tok}) }); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(client.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><html><body>hello</body></html>"))
	}))
	defer html.Close()
	html500 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "<html>bad gateway</html>", http.StatusBadGateway)
	}))
	defer html500.Close()
	empty := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer empty.Close()
	for name, args := range map[string][]string{
		"bad token":          {"login", "--url", e.url, "--token", "velo_nope"},
		"unreachable":        {"login", "--url", unreachableURL, "--token", e.tok},
		"wrong path prefix":  {"login", "--url", e.url + "/velo", "--token", e.tok},
		"html 200":           {"login", "--url", html.URL, "--token", e.tok},
		"html 502":           {"login", "--url", html500.URL, "--token", e.tok},
		"json without user":  {"login", "--url", empty.URL, "--token", e.tok},
		"no scheme":          {"login", "--url", strings.TrimPrefix(e.url, "http://"), "--token", e.tok},
		"bad token with env": {"login", "--url", e.url, "--token", "velo_nope2"},
	} {
		err := runErr(t, args...)
		if err == nil || !strings.Contains(err.Error(), "not saved") {
			t.Errorf("%s: %v, want refused with 'not saved'", name, err)
		}
		after, _ := os.ReadFile(client.ConfigPath())
		if string(after) != string(before) {
			t.Errorf("%s: the saved config changed:\n%s", name, after)
		}
	}
}

// --url with a trailing slash still logs in, and later commands work.
func TestQALoginTrailingSlashAndSpaces(t *testing.T) {
	qaOwnConfig(t)
	e := qaHintStore(t)
	if _, err := captureStdout(t, func() error {
		return Run([]string{"login", "--url", " " + e.url + "/ ", "--token", " " + e.tok + " "})
	}); err != nil {
		t.Fatalf("login with trailing slash and spaces: %v", err)
	}
	t.Setenv("VELO_URL", "")
	out, err := captureStdout(t, func() error { return Run([]string{"issue", "show", "DEV-1"}) })
	if err != nil || !strings.Contains(out, "DEV-1") {
		t.Fatalf("issue show after login: %q %v", out, err)
	}
}

// A 403 (read-only token writing, restricted token outside its projects)
// must not get the 401 login hint; a 401 still unwraps to the APIError.
func TestQAForbiddenHasNoLoginHint(t *testing.T) {
	e := qaHintStore(t)
	ro := qaToken(t, e, db.TokenScope{Access: "read"})
	ops := qaToken(t, e, db.TokenScope{Projects: []string{"OPS"}})
	for name, args := range map[string][]string{
		"read-only comment":   {"issue", "comment", "DEV-1", "hi", "--token", ro},
		"read-only create":    {"issue", "create", "--project", "DEV", "--title", "x", "--token", ro},
		"read-only update":    {"issue", "update", "DEV-1", "--state", "Done", "--token", ro},
		"restricted show":     {"issue", "show", "DEV-1", "--token", ops},
		"restricted proj":     {"project", "show", "DEV", "--token", ops},
		"restricted user add": {"user", "list", "--token", ro},
	} {
		err := runErr(t, append(args, "--url", e.url)...)
		if err == nil {
			continue // allowed (user list may be readable)
		}
		if strings.Contains(err.Error(), "velo login") {
			t.Errorf("%s: %v, a refusal that is not a 401 got the login hint", name, err)
		}
	}
	err := runErr(t, "issue", "show", "DEV-1", "--url", e.url, "--token", "velo_nope")
	var ae *client.APIError
	if !errors.As(err, &ae) || ae.Status != http.StatusUnauthorized {
		t.Fatalf("401 does not unwrap to APIError 401: %v", err)
	}
	// VELO_TOKEN set to a bad value gets the hint too.
	t.Setenv("VELO_TOKEN", "velo_bad_env")
	if err := runErr(t, "project", "list", "--url", e.url); err == nil || !strings.Contains(err.Error(), "VELO_TOKEN") {
		t.Fatalf("bad VELO_TOKEN: %v", err)
	}
}

// A single "-" is not a flag: it is sent as a reference and named as not
// found. A comment body or check item that looks like a flag is text.
func TestQAPositionalEdgeCases(t *testing.T) {
	e := qaHintStore(t)
	err := runErr(t, "issue", "show", "-", "--url", e.url, "--token", e.tok)
	if err == nil || strings.Contains(err.Error(), "is a flag") {
		t.Errorf("issue show -: %v, want a not-found error, not a flag error", err)
	}
	for _, body := range []string{"--force", "-5", "-", "--"} {
		if err := runErr(t, "issue", "comment", "DEV-1", body, "--url", e.url, "--token", e.tok); err != nil {
			t.Errorf("comment body %q: %v", body, err)
		}
	}
	d, err := client.New(e.url, e.tok).GetIssueDetail("DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range d.Comments {
		got[c.Body] = true
	}
	for _, body := range []string{"--force", "-5", "-", "--"} {
		if !got[body] {
			t.Errorf("comment %q not stored as written; have %v", body, got)
		}
	}
	// Positional check: a flag as the second ref of link/unlink is refused
	// before a request (the server is unreachable here).
	for _, args := range [][]string{
		{"issue", "link", "DEV-1", "blocks", "--json"},
		{"issue", "unlink", "DEV-1", "--json"},
		{"project", "export", "-x"},
	} {
		err := runErr(t, append(args, "--url", unreachableURL, "--token", e.tok)...)
		if err == nil || !strings.Contains(err.Error(), "is a flag") {
			t.Errorf("%v: %v, want a flag error before any request", args, err)
		}
	}
}

// A 404 "not found" from something other than the named issue must not
// claim the named issue is missing.
func TestQANotFoundDoesNotBlameTheWrongIssue(t *testing.T) {
	e := qaHintStore(t)
	for _, args := range [][]string{
		{"issue", "update", "DEV-1", "--parent", "DEV-99"},
		{"issue", "update", "DEV-1", "--cycle", "nope"},
		{"issue", "update", "DEV-1", "--assignee", "nobody@velo.dev"},
		{"issue", "update", "DEV-1", "--label", "nolabel"},
		{"issue", "check", "DEV-1", "no such item"},
		{"issue", "link", "DEV-1", "nokind", "OPS-1"},
	} {
		err := runErr(t, append(args, "--url", e.url, "--token", e.tok)...)
		if err == nil {
			continue
		}
		if strings.Contains(err.Error(), "issue DEV-1 not found") {
			t.Errorf("%v: %v, but DEV-1 exists", args, err)
		}
	}
	// project export of a missing project names it.
	if err := runErr(t, "project", "export", "NOPE", "--url", e.url, "--token", e.tok); err == nil || !strings.Contains(err.Error(), "NOPE") {
		t.Errorf("project export NOPE: %v", err)
	}
}

// The server accepts a state name in another case (and, on update, with
// spaces); such a name must not be reported as missing.
func TestQAStateCaseAndSpaces(t *testing.T) {
	e := qaHintStore(t)
	for _, args := range [][]string{
		{"issue", "update", "DEV-1", "--state", "done"},
		{"issue", "update", "DEV-1", "--state", " Todo "},
		{"issue", "create", "--project", "DEV", "--title", "x", "--state", "done"},
		{"issue", "create", "--project", "dev", "--title", "y", "--state", "DONE"},
	} {
		if err := runErr(t, append(args, "--url", e.url, "--token", e.tok)...); err != nil {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// Create trims nothing, update trims the state: " Done " works on update
// but on create is reported as not a state while "Done" is in the list.
func TestQACreateStateWithSpaces(t *testing.T) {
	e := qaHintStore(t)
	err := runErr(t, "issue", "create", "--project", "DEV", "--title", "x", "--state", " Done ", "--url", e.url, "--token", e.tok)
	if err != nil {
		t.Errorf("create --state ' Done ': %v (update accepts the same value)", err)
	}
}

// badState must not list the states of a project the token cannot see.
func TestQABadStateHiddenProject(t *testing.T) {
	e := qaHintStore(t)
	ops := qaToken(t, e, db.TokenScope{Projects: []string{"OPS"}})
	for _, args := range [][]string{
		{"issue", "create", "--project", "DEV", "--title", "x", "--state", "Nope"},
		{"issue", "update", "DEV-1", "--state", "Nope"},
	} {
		err := runErr(t, append(args, "--url", e.url, "--token", ops)...)
		if err == nil {
			t.Errorf("%v: allowed with an OPS-only token", args)
			continue
		}
		if strings.Contains(err.Error(), "Todo") || strings.Contains(err.Error(), "use one of") {
			t.Errorf("%v: %v, leaks DEV's states to an OPS-only token", args, err)
		}
	}
	// A valid OPS update with a bad state still lists OPS's states.
	err := runErr(t, "issue", "update", "OPS-1", "--state", "Nope", "--url", e.url, "--token", ops)
	if err == nil || !strings.Contains(err.Error(), "use one of") || !strings.Contains(err.Error(), "OPS") {
		t.Errorf("OPS update with bad state: %v", err)
	}
}

// With a token, velo mcp prints nothing to stderr and answers on stdout;
// without one, the hint goes to stderr only and the tools still list.
func TestQAMCPStdoutStaysProtocol(t *testing.T) {
	e := qaHintStore(t)
	run := func(args ...string) (stdout, stderr string) {
		t.Helper()
		in, err := os.CreateTemp(t.TempDir(), "in")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = in.WriteString(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}` + "\n" +
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n" +
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_issue","arguments":{"ref":"DEV-1"}}}` + "\n")
		_, _ = in.Seek(0, 0)
		defer in.Close()
		saved := os.Stdin
		os.Stdin = in
		defer func() { os.Stdin = saved }()
		var runErr error
		stderr, _ = captureStderr(t, func() error {
			stdout, runErr = captureStdout(t, func() error { return Run(append([]string{"mcp"}, args...)) })
			return nil
		})
		if runErr != nil {
			t.Fatalf("mcp %v: %v", args, runErr)
		}
		return stdout, stderr
	}
	check := func(label, stdout string) []map[string]any {
		t.Helper()
		var msgs []map[string]any
		sc := bufio.NewScanner(strings.NewReader(stdout))
		sc.Buffer(nil, 4<<20)
		for sc.Scan() {
			var m map[string]any
			if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
				t.Fatalf("%s: stdout line is not JSON-RPC: %q", label, sc.Text())
			}
			msgs = append(msgs, m)
		}
		if len(msgs) != 3 {
			t.Fatalf("%s: %d answers, want 3:\n%s", label, len(msgs), stdout)
		}
		return msgs
	}

	out, errOut := run("--url", e.url, "--token", e.tok)
	if errOut != "" {
		t.Errorf("mcp with a token wrote to stderr: %q", errOut)
	}
	msgs := check("with token", out)
	if b, _ := json.Marshal(msgs[2]); !strings.Contains(string(b), "First") {
		t.Errorf("get_issue with a token: %s", b)
	}

	t.Setenv("VELO_TOKEN", e.tok)
	if _, errOut := run("--url", e.url); errOut != "" {
		t.Errorf("mcp with VELO_TOKEN wrote to stderr: %q", errOut)
	}
	t.Setenv("VELO_TOKEN", "")

	out, errOut = run("--url", e.url)
	if !strings.Contains(errOut, "VELO_TOKEN") {
		t.Errorf("mcp without a token: stderr %q", errOut)
	}
	if strings.Contains(out, "velo login") {
		t.Errorf("the hint leaked into stdout: %q", out)
	}
	check("without token", out)
}

// A check item that looks like a flag is reached with "--"; positional()
// only looks at the reference, so it does not get in the way.
func TestQACheckItemLooksLikeAFlag(t *testing.T) {
	e := qaHintStore(t)
	if err := runErr(t, "issue", "update", "DEV-1", "--desc", "- [ ] -5\n- [ ] --force", "--url", e.url, "--token", e.tok); err != nil {
		t.Fatal(err)
	}
	for _, item := range []string{"-5", "--force"} {
		out, err := captureStdout(t, func() error {
			return Run([]string{"issue", "check", "DEV-1", "--url", e.url, "--token", e.tok, "--", item})
		})
		if err != nil || !strings.Contains(out, "- [x] "+item) {
			t.Errorf("check %q: %q %v", item, out, err)
		}
	}
}
