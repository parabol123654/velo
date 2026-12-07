//go:build unix

package agent

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
)

// QA tests for Known gap 19: a command that cannot start must not claim the
// queue, and settings or a token that can never work must stop the runner.

// proxyTo puts a reverse proxy in front of the test server. hook runs first
// for every request; when it returns true it has answered the request itself.
func proxyTo(t *testing.T, target string, hook func(w http.ResponseWriter, r *http.Request) bool) string {
	t.Helper()
	u, _ := url.Parse(target)
	rp := httputil.NewSingleHostReverseProxy(u)
	rp.FlushInterval = -1
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hook != nil && hook(w, r) {
			return
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

// token makes a second token for the admin, for a client that goes through a proxy.
func (e env) token(t *testing.T) string {
	t.Helper()
	tok, _, err := e.st.CreateAPIToken(e.admin.ID, "Claude Code", db.TokenScope{Projects: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func isClaim(r *http.Request) bool {
	return r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/claim")
}

func stateID(t *testing.T, st *db.Store, name string) string {
	t.Helper()
	p, err := st.GetProject("DEV")
	if err != nil {
		t.Fatal(err)
	}
	states, _ := st.ListWorkflowStates(p.ID)
	for _, s := range states {
		if s.Name == name {
			return s.ID
		}
	}
	t.Fatalf("no state %q", name)
	return ""
}

// queueState sums up the queue after a run: the refs that got a comment, and
// any issue left assigned or out of Todo.
func queueState(t *testing.T, e env, n int) (commented []string, moved []string) {
	t.Helper()
	for i := 1; i <= n; i++ {
		ref := "DEV-" + strconv.Itoa(i)
		iss, err := e.st.GetIssue(ref)
		if err != nil {
			t.Fatal(err)
		}
		if iss.AssigneeID != "" || iss.StateName != "Todo" {
			moved = append(moved, ref+" ("+iss.AssigneeName+" / "+iss.StateName+")")
		}
		if cms, _ := e.st.ListComments(iss.ID); len(cms) > 0 {
			commented = append(commented, ref+": "+cms[len(cms)-1].Body)
		}
	}
	return
}

func runQueue(t *testing.T, e env, cfg Config) (error, string) {
	t.Helper()
	cfg.Once = false
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var log syncBuf
	err := Run(ctx, e.api, cfg, &log)
	if ctx.Err() != nil {
		t.Fatalf("Run only returned because the test's deadline passed; log:\n%s", log.String())
	}
	return err, log.String()
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// Every kind of path command that exists but cannot be executed is a start
// failure: one issue is tried and given back, the rest are not touched.
func TestQAStartFailurePathKinds(t *testing.T) {
	cases := map[string]func(dir string) []string{
		"directory": func(dir string) []string {
			p := filepath.Join(dir, "agentdir")
			os.Mkdir(p, 0o755)
			return []string{p}
		},
		"not executable": func(dir string) []string {
			p := filepath.Join(dir, "agent.sh")
			os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o644)
			return []string{p, "{issue}"}
		},
		"broken shebang": func(dir string) []string {
			p := filepath.Join(dir, "agent.sh")
			os.WriteFile(p, []byte("#!/nonexistent/velo-qa-interp\nexit 0\n"), 0o755)
			return []string{p}
		},
		"empty file with exec bit": func(dir string) []string {
			p := filepath.Join(dir, "agent")
			os.WriteFile(p, nil, 0o755)
			return []string{p}
		},
		"{issue} in a path that does not exist": func(dir string) []string {
			return []string{filepath.Join(dir, "run-{issue}.sh"), "{prompt}"}
		},
	}
	for name, mk := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			for i := 0; i < 3; i++ {
				e.issue(t, "Task", 2, "agent")
			}
			cfg := e.cfg(mk(t.TempDir()))
			err, log := runQueue(t, e, cfg)
			if err == nil || !strings.Contains(err.Error(), "could not start") {
				t.Fatalf("Run error = %v; log:\n%s", err, log)
			}
			commented, moved := queueState(t, e, 3)
			if len(moved) != 0 {
				t.Errorf("issues left claimed or moved: %v", moved)
			}
			if len(commented) != 1 || !strings.Contains(commented[0], "could not start") || !strings.Contains(commented[0], "given back: unassigned and in Todo again") {
				t.Errorf("want one 'could not start ... given back' comment, got %q", commented)
			}
		})
	}
}

// A bare command found on PATH when the runner starts, but removed before it
// runs, is a start failure too: the issue is given back.
func TestQACommandRemovedBetweenCheckAndRun(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	e.issue(t, "Two", 1, "agent")
	bin := t.TempDir()
	prog := filepath.Join(bin, "velo-qa-agent")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	e.api = client.New(proxyTo(t, e.url, func(w http.ResponseWriter, r *http.Request) bool {
		if isClaim(r) {
			os.Remove(prog)
		}
		return false
	}), e.token(t))
	err, log := runQueue(t, e, e.cfg([]string{"velo-qa-agent", "{issue}"}))
	if err == nil {
		t.Fatalf("Run returned nil; log:\n%s", log)
	}
	commented, moved := queueState(t, e, 2)
	if len(moved) != 0 || len(commented) != 1 || !strings.Contains(commented[0], "given back") {
		t.Fatalf("moved=%v commented=%q", moved, commented)
	}
}

// {issue} or {prompt} as the bare program name is not on PATH as written, so
// it is refused before anything is claimed, with or without --dry-run.
func TestQATemplateAsProgramName(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	for _, argv0 := range []string{"{issue}", "{prompt}", "run-{issue}"} {
		for _, dry := range []bool{false, true} {
			cfg := e.cfg([]string{argv0})
			cfg.DryRun = dry
			var log bytes.Buffer
			if err := Run(context.Background(), e.api, cfg, &log); err == nil {
				t.Errorf("%s dry=%v: Run returned nil; log:\n%s", argv0, dry, log.String())
			}
		}
	}
	if commented, moved := queueState(t, e, 1); len(moved)+len(commented) != 0 {
		t.Fatalf("issue touched: moved=%v commented=%q", moved, commented)
	}
}

// A relative path command is found in --dir, not in velo agent's own
// directory, and runs normally.
func TestQARelativeCommandWithDir(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "run.sh"), []byte("#!/bin/sh\ncat >/dev/null\ntouch \"ran-$VELO_ISSUE\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := e.cfg([]string{"./run.sh"})
	cfg.Dir = work
	var log bytes.Buffer
	if err := Run(context.Background(), e.api, cfg, &log); err != nil {
		t.Fatalf("Run: %v; log:\n%s", err, log.String())
	}
	if _, err := os.Stat(filepath.Join(work, "ran-DEV-1")); err != nil {
		t.Fatalf("command did not run in --dir: %v; log:\n%s", err, log.String())
	}
	if cm := e.lastComment(t, "DEV-1"); !strings.Contains(cm.Body, "exit code 0") {
		t.Fatalf("comment: %s", cm.Body)
	}
}

// A --dir that exists but cannot be entered passes the check (it is a
// directory) and fails at start: the issue is given back and Run errors.
func TestQADirWithoutPermission(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	for name, mode := range map[string]os.FileMode{"no access": 0o000, "no search bit": 0o600} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.issue(t, "One", 1, "agent")
			e.issue(t, "Two", 1, "agent")
			dir := filepath.Join(t.TempDir(), "locked")
			os.Mkdir(dir, 0o755)
			os.Chmod(dir, mode)
			t.Cleanup(func() { os.Chmod(dir, 0o755) })
			cfg := e.cfg(sh("exit 0"))
			cfg.Dir = dir
			err, log := runQueue(t, e, cfg)
			if err == nil {
				t.Fatalf("Run returned nil; log:\n%s", log)
			}
			commented, moved := queueState(t, e, 2)
			if len(moved) != 0 || len(commented) != 1 || !strings.Contains(commented[0], "could not start") {
				t.Fatalf("moved=%v commented=%q", moved, commented)
			}
		})
	}
}

// When the give-back is refused (the token can no longer write the issue),
// the comment says so, the log says so, and Run still stops with an error.
func TestQAReleaseRefused(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	e.issue(t, "Two", 1, "agent")
	e.api = client.New(proxyTo(t, e.url, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "PATCH" {
			http.Error(w, `{"error":"token is read-only now"}`, http.StatusForbidden)
			return true
		}
		return false
	}), e.token(t))
	notExec := filepath.Join(t.TempDir(), "agent.sh")
	os.WriteFile(notExec, []byte("#!/bin/sh\n"), 0o644)
	err, log := runQueue(t, e, e.cfg([]string{notExec}))
	if err == nil {
		t.Fatalf("Run returned nil; log:\n%s", log)
	}
	if !strings.Contains(log, "could not give DEV-") {
		t.Errorf("log does not say the issue could not be given back:\n%s", log)
	}
	var claimed, commented int
	for _, ref := range []string{"DEV-1", "DEV-2"} {
		iss, _ := e.st.GetIssue(ref)
		if iss.AssigneeID != "" {
			claimed++
		}
		if cms, _ := e.st.ListComments(iss.ID); len(cms) > 0 {
			commented++
			if b := cms[len(cms)-1].Body; !strings.Contains(b, "could not be given back") || !strings.Contains(b, "by hand") {
				t.Errorf("%s comment: %s", ref, b)
			}
		}
	}
	if claimed != 1 || commented != 1 {
		t.Fatalf("want exactly one issue claimed and commented, got %d claimed, %d commented", claimed, commented)
	}
}

// When neither the give-back nor the comment gets through, Run still errors
// and the log names both failures.
func TestQAReleaseAndCommentRefused(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	e.api = client.New(proxyTo(t, e.url, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "PATCH" || strings.HasSuffix(r.URL.Path, "/comments") {
			http.Error(w, `{"error":"token revoked"}`, http.StatusUnauthorized)
			return true
		}
		return false
	}), e.token(t))
	err, log := runQueue(t, e, e.cfg([]string{t.TempDir()}))
	if err == nil {
		t.Fatalf("Run returned nil; log:\n%s", log)
	}
	for _, want := range []string{"could not give DEV-1 back", "could not comment on DEV-1"} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
}

// Someone moves the issue between next and claim. Giving it back restores the
// state next saw (Todo), so that move is undone: a documented limit (SPEC,
// Agent runner). The window is two back-to-back requests, and closing it
// would need the claim to answer the state it replaced.
func TestQAStateMovedBetweenNextAndClaim(t *testing.T) {
	for _, moveTo := range []string{"In Review", "Backlog"} {
		t.Run(moveTo, func(t *testing.T) {
			e := newEnv(t)
			e.issue(t, "One", 1, "agent")
			target := stateID(t, e.st, moveTo)
			e.api = client.New(proxyTo(t, e.url, func(w http.ResponseWriter, r *http.Request) bool {
				if isClaim(r) {
					if _, err := e.st.UpdateIssue(e.admin.ID, "DEV-1", db.UpdateIssueInput{StateID: &target}); err != nil {
						t.Errorf("move: %v", err)
					}
				}
				return false
			}), e.token(t))
			err, log := runQueue(t, e, e.cfg([]string{t.TempDir()}))
			if err == nil {
				t.Fatalf("Run returned nil; log:\n%s", log)
			}
			iss, _ := e.st.GetIssue("DEV-1")
			if iss.AssigneeID != "" {
				t.Errorf("still assigned to %s", iss.AssigneeName)
			}
			if iss.StateName != "Todo" {
				t.Errorf("given back to %q; want Todo, the state next saw (moved to %q meanwhile)", iss.StateName, moveTo)
			}
		})
	}
}

// --once with the server down is an error, not "no issue is waiting".
func TestQAOnceServerDown(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := "http://" + l.Addr().String()
	l.Close()
	cfg := Config{Label: "agent", Cmd: sh("exit 0"), Timeout: time.Minute, Once: true}
	var log bytes.Buffer
	err = Run(context.Background(), client.New(down, "velo_x"), cfg, &log)
	if err == nil || !strings.Contains(err.Error(), "checking for work") {
		t.Fatalf("Run = %v; log:\n%s", err, log.String())
	}
	if strings.Contains(log.String(), "no issue is waiting") {
		t.Errorf("log claims an empty queue:\n%s", log.String())
	}
}

// --dry-run with the server down must not report an empty queue and exit 0
// either: like --once, it checks once and the answer is all it reports.
func TestQADryRunServerDown(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := "http://" + l.Addr().String()
	l.Close()
	cfg := Config{Label: "agent", Cmd: sh("exit 0"), Timeout: time.Minute, DryRun: true}
	var log bytes.Buffer
	err = Run(context.Background(), client.New(down, "velo_x"), cfg, &log)
	if err == nil {
		t.Fatalf("--dry-run with the server down returned nil; log:\n%s", log.String())
	}
}

// --dry-run with a bare command that is not on PATH is refused and changes nothing.
func TestQADryRunMissingCommand(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	cfg := e.cfg([]string{"velo-no-such-command-qa", "{prompt}"})
	cfg.DryRun = true
	var log bytes.Buffer
	err := Run(context.Background(), e.api, cfg, &log)
	if err == nil || !strings.Contains(err.Error(), "velo-no-such-command-qa") {
		t.Fatalf("Run = %v; log:\n%s", err, log.String())
	}
	if commented, moved := queueState(t, e, 1); len(moved)+len(commented) != 0 {
		t.Fatalf("dry run touched the issue: moved=%v commented=%q", moved, commented)
	}
}

// Ctrl-C while the issue is being claimed (so before the command starts) is
// an interruption, not a start failure: Run returns without an error, does
// not say the command could not start, and touches no other issue.
func TestQAInterruptBeforeStart(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	e.issue(t, "Two", 1, "agent")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.api = client.New(proxyTo(t, e.url, func(w http.ResponseWriter, r *http.Request) bool {
		if isClaim(r) {
			cancel()
		}
		return false
	}), e.token(t))
	cfg := e.cfg(sh("exit 0"))
	cfg.Once = false
	var log syncBuf
	done := make(chan error, 1)
	go func() { done <- Run(ctx, e.api, cfg, &log) }()
	var err error
	select {
	case err = <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("Run did not return after the interruption; log:\n%s", log.String())
	}
	if err != nil {
		t.Errorf("Run = %v, want nil for an interruption", err)
	}
	var touched []string
	for _, ref := range []string{"DEV-1", "DEV-2"} {
		iss, _ := e.st.GetIssue(ref)
		cms, _ := e.st.ListComments(iss.ID)
		if iss.AssigneeID != "" || len(cms) > 0 {
			touched = append(touched, ref)
		}
		for _, c := range cms {
			if strings.Contains(c.Body, "could not start") {
				t.Errorf("%s: an interruption was reported as a start failure: %s", ref, c.Body)
			}
		}
	}
	if len(touched) > 1 {
		t.Errorf("more than one issue touched: %v", touched)
	}
}

// Many issues waiting and a command that cannot start: exactly one issue
// (the one next picks: highest priority) gets the comment, and none is left
// claimed or moved.
func TestQAManyQueuedExactlyOneTouched(t *testing.T) {
	e := newEnv(t)
	prios := []int{0, 1, 2, 3, 2, 1, 0, 1, 2, 4, 3, 1}
	for _, p := range prios {
		e.issue(t, "Task", p, "agent")
	}
	err, log := runQueue(t, e, e.cfg([]string{filepath.Join(t.TempDir(), "missing-agent")}))
	if err == nil {
		t.Fatalf("Run returned nil; log:\n%s", log)
	}
	commented, moved := queueState(t, e, len(prios))
	if len(moved) != 0 {
		t.Errorf("left claimed or moved: %v", moved)
	}
	if len(commented) != 1 || !strings.HasPrefix(commented[0], "DEV-10:") {
		t.Errorf("want only DEV-10 (priority 4) commented, got %q", commented)
	}
	if n := strings.Count(log, "working on"); n != 1 {
		t.Errorf("log shows %d runs, want 1:\n%s", n, log)
	}
}

func watchEventsGoroutines() int {
	buf := make([]byte, 1<<20)
	n := runtime.Stack(buf, true)
	return strings.Count(string(buf[:n]), "agent.watchEvents(")
}

// When Run stops with an error, the event watcher it started must stop too:
// otherwise a library caller (or a test) keeps an SSE connection open and
// gets "event stream unavailable" lines in its log after Run returned.
func TestQAErrorStopsEventWatcher(t *testing.T) {
	e := newEnv(t)
	e.issue(t, "One", 1, "agent")
	before := watchEventsGoroutines()
	// Cancelled only at the end: the caller's ctx is still live when Run errors.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cfg := e.cfg([]string{filepath.Join(t.TempDir(), "missing-agent")})
	cfg.Once = false
	var log syncBuf
	if err := Run(ctx, e.api, cfg, &log); err == nil || ctx.Err() != nil {
		t.Fatalf("Run = %v, want a start-failure error before the deadline", err)
	}
	for end := time.Now().Add(5 * time.Second); watchEventsGoroutines() > before; {
		if time.Now().After(end) {
			t.Fatalf("watchEvents still running after Run returned an error (%d before, %d now)", before, watchEventsGoroutines())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
