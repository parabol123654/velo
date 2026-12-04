package cli

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/web"
)

// QA: velo mcp --allow-delete, through the real flag parsing and stdio.

// runMCPStdio runs `velo mcp args...` with stdin set to input and returns
// what it wrote to stdout.
func runMCPStdio(t *testing.T, input string, args ...string) (string, error) {
	t.Helper()
	inPath := filepath.Join(t.TempDir(), "in")
	if err := os.WriteFile(inPath, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(inPath)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan []byte)
	go func() { b, _ := io.ReadAll(r); done <- b }()
	savedIn, savedOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = in, w
	runErr := Run(append([]string{"mcp"}, args...))
	os.Stdin, os.Stdout = savedIn, savedOut
	_ = w.Close()
	return string(<-done), runErr
}

func TestQAMCPAllowDeleteFlag(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no saved config
	t.Setenv("VELO_URL", "")
	t.Setenv("VELO_TOKEN", "")
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	admin, _ := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	tok, _, _ := st.CreateAPIToken(admin.ID, "mcp", db.TokenScope{})
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	distFS, _ := web.DistFS()
	srv, _ := server.New(st, dir, distFS)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	input := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delete_issue","arguments":{"ref":"DEV-1"}}}` + "\n"

	for _, tc := range []struct {
		flags   []string
		allowed bool
	}{
		{nil, false},
		{[]string{"--allow-delete=false"}, false},
		{[]string{"-allow-delete=0"}, false},
		{[]string{"--allow-delete"}, true},
		{[]string{"--allow-delete=true"}, true},
		{[]string{"-allow-delete=1"}, true},
		{[]string{"--allow-delete", "--allow-delete=false"}, false}, // last one wins
	} {
		iss, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "DEV", Title: "victim"})
		if err != nil {
			t.Fatal(err)
		}
		ref := iss.Identifier
		in := strings.ReplaceAll(input, "DEV-1", ref)
		args := append([]string{"--url", ts.URL, "--token", tok}, tc.flags...)
		out, err := runMCPStdio(t, in, args...)
		if err != nil {
			t.Fatalf("%v: %v", tc.flags, err)
		}
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) != 2 {
			t.Fatalf("%v: want 2 responses, got %q", tc.flags, out)
		}
		listed := strings.Contains(lines[0], `"name":"delete_issue"`)
		var call struct {
			Error *struct {
				Code int `json:"code"`
			} `json:"error"`
		}
		_ = json.Unmarshal([]byte(lines[1]), &call)
		_, getErr := st.GetIssue(ref)
		stillThere := getErr == nil
		if tc.allowed {
			if !listed || call.Error != nil || stillThere {
				t.Errorf("%v: want listed and deleted; listed=%v err=%+v still there=%v", tc.flags, listed, call.Error, stillThere)
			}
		} else {
			if listed || call.Error == nil || call.Error.Code != -32602 || !stillThere {
				t.Errorf("%v: want hidden, -32602 and kept; listed=%v err=%+v still there=%v", tc.flags, listed, call.Error, stillThere)
			}
			if _, err := st.DeleteIssue(ref); err != nil { // clean up for the next case
				t.Fatal(err)
			}
		}
	}

	// A bad value is a usage error, and the server never starts.
	out, err := runMCPStdio(t, input, "--url", ts.URL, "--token", tok, "--allow-delete=maybe")
	if err == nil {
		t.Errorf("--allow-delete=maybe: want an error, got output %q", out)
	}
	if strings.Contains(out, `"jsonrpc"`) {
		t.Errorf("--allow-delete=maybe: server answered: %q", out)
	}
}

// velo help documents the flag.
func TestQAMCPHelpMentionsAllowDelete(t *testing.T) {
	out, _ := captureStdout(t, func() error { return Run([]string{"help"}) })
	if !strings.Contains(out, "--allow-delete") {
		t.Errorf("help does not mention --allow-delete:\n%s", out)
	}
}
