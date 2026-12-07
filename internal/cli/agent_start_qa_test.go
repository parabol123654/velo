//go:build unix

package cli

import (
	"net"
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

// QA for Known gap 19 through the CLI: `velo agent` returns an error (so main
// exits 1) whose text names the cause.

type qaAgentCLI struct {
	st  *db.Store
	url string
	tok string
}

func newQAAgentCLI(t *testing.T) *qaAgentCLI {
	t.Helper()
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	admin, _ := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	tok, _, _ := st.CreateAPIToken(admin.ID, "agent", db.TokenScope{})
	p, _ := st.CreateProject("DEV", "Dev", "")
	st.CreateLabel(p.ID, "agent", "#7c3aed")
	distFS, _ := web.DistFS()
	srv, _ := server.New(st, dir, distFS)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	for i := 0; i < 3; i++ {
		if _, err := client.New(ts.URL, tok).CreateIssue(db.CreateIssueInput{ProjectRef: "DEV", Title: "Task", Priority: 2, LabelIDs: []string{"agent"}}); err != nil {
			t.Fatal(err)
		}
	}
	return &qaAgentCLI{st: st, url: ts.URL, tok: tok}
}

func (e *qaAgentCLI) untouched(t *testing.T) {
	t.Helper()
	for _, ref := range []string{"DEV-1", "DEV-2", "DEV-3"} {
		iss, _ := e.st.GetIssue(ref)
		if iss.AssigneeID != "" || iss.StateName != "Todo" {
			t.Errorf("%s left claimed or moved: %s / %s", ref, iss.AssigneeName, iss.StateName)
		}
	}
}

func TestQAAgentCLIRefusesWithCause(t *testing.T) {
	e := newQAAgentCLI(t)
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, nil, 0o600)
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"unknown command", []string{"--cmd", "velo-no-such-cmd-qa {prompt}"}, []string{"velo-no-such-cmd-qa"}},
		{"unknown command, once", []string{"--once", "--cmd", "velo-no-such-cmd-qa"}, []string{"velo-no-such-cmd-qa"}},
		{"unknown command, dry run", []string{"--dry-run", "--cmd", "velo-no-such-cmd-qa"}, []string{"velo-no-such-cmd-qa"}},
		{"zero timeout", []string{"--timeout", "0s", "--cmd", "/bin/sh"}, []string{"--timeout"}},
		{"negative timeout", []string{"--timeout", "-1m", "--cmd", "/bin/sh"}, []string{"--timeout"}},
		{"zero poll", []string{"--poll", "0s", "--cmd", "/bin/sh"}, []string{"--poll"}},
		{"missing dir", []string{"--dir", filepath.Join(t.TempDir(), "nope"), "--cmd", "/bin/sh"}, []string{"--dir", "nope"}},
		{"dir is a file", []string{"--dir", file, "--cmd", "/bin/sh"}, []string{"--dir", "not a directory"}},
		{"refused token", []string{"--token", "velo_not_a_real_token", "--cmd", "/bin/sh"}, []string{"401", "VELO_TOKEN"}},
		{"refused token, once", []string{"--once", "--token", "velo_not_a_real_token", "--cmd", "/bin/sh"}, []string{"401", "VELO_TOKEN"}},
		{"unknown project", []string{"--project", "NOPE", "--cmd", "/bin/sh"}, []string{"404", "--project"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{"agent", "--url", e.url}, tc.args...)
			if !strings.Contains(strings.Join(tc.args, " "), "--token") {
				args = append(args, "--token", e.tok)
			}
			_, err := captureStderr(t, func() error { return Run(args) })
			if err == nil {
				t.Fatalf("velo %s returned nil", strings.Join(args, " "))
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not name %q", err, w)
				}
			}
			e.untouched(t)
		})
	}
}

// closedURL is a port that was just closed, so a connection is refused at once.
func closedURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return "http://" + l.Addr().String()
}

// --once against a server that is down is an error.
func TestQAAgentCLIOnceServerDown(t *testing.T) {
	_, err := captureStderr(t, func() error {
		return Run([]string{"agent", "--once", "--url", closedURL(t), "--token", "velo_x", "--cmd", "/bin/sh"})
	})
	if err == nil || !strings.Contains(err.Error(), "checking for work") || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("err = %v", err)
	}
}

// --poll 0 is fine with --once (no polling happens).
func TestQAAgentCLIPollZeroWithOnce(t *testing.T) {
	_, err := captureStderr(t, func() error {
		return Run([]string{"agent", "--once", "--poll", "0s", "--url", closedURL(t), "--token", "velo_x", "--cmd", "/bin/sh"})
	})
	if err == nil || strings.Contains(err.Error(), "--poll") {
		t.Fatalf("want the server-down error, not a --poll refusal: %v", err)
	}
}

// A command that cannot start: error names the command and the cause, one
// issue is tried and given back, the rest untouched.
func TestQAAgentCLIStartFailure(t *testing.T) {
	e := newQAAgentCLI(t)
	notExec := filepath.Join(t.TempDir(), "agent.sh")
	os.WriteFile(notExec, []byte("#!/bin/sh\n"), 0o644)
	stderr, err := captureStderr(t, func() error {
		return Run([]string{"agent", "--url", e.url, "--token", e.tok, "--cmd", notExec + " {issue}"})
	})
	if err == nil {
		t.Fatalf("returned nil; stderr:\n%s", stderr)
	}
	for _, w := range []string{"could not start", notExec, "permission denied"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q does not name %q", err, w)
		}
	}
	e.untouched(t)
	n := 0
	for _, ref := range []string{"DEV-1", "DEV-2", "DEV-3"} {
		iss, _ := e.st.GetIssue(ref)
		cms, _ := e.st.ListComments(iss.ID)
		n += len(cms)
	}
	if n != 1 {
		t.Errorf("want one comment in the queue, got %d", n)
	}
}
