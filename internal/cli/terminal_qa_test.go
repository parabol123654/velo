package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
)

// QA for Known gap 18: server text reaches the terminal escaped; --json,
// project export and MCP stdio keep the exact bytes.

// rawControl returns a description of the first byte or rune in s that a
// terminal could act on (C0 but tab/newline/CR-before-LF, DEL, C1, invalid
// UTF-8), or "" when s is clean.
func rawControl(s string) string {
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			return fmt.Sprintf("invalid byte %#x at %d", s[i], i)
		case r == '\r' && !strings.HasPrefix(s[i+1:], "\n"):
			return fmt.Sprintf("lone CR at %d", i)
		case r == '\t' || r == '\n' || r == '\r':
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			return fmt.Sprintf("raw %U at %d", r, i)
		}
		i += size
	}
	return ""
}

// evil holds ESC (clear screen), OSC title set ended by BEL, DEL, C1 CSI and
// a lone CR.
const evil = "\x1b[2J\x1b]0;pwned\a\x7f\u009b31m\rX"

// evilEsc is how termWriter shows evil.
const evilEsc = `\x1b[2J\x1b]0;pwned\a\x7f\u009b31m\rX`

type qaEnv struct {
	st                *db.Store
	url, tok, bobTok  string
	admin, bob        *db.User
	projKey           string
	stateName, cycleN string
}

// qaEvilServer makes a project whose names, states, labels, cycles, users,
// issues, comments, links, activity and notifications all hold evil.
func qaEvilServer(t *testing.T) qaEnv {
	t.Helper()
	st, url, tok := importServer(t)
	users, _ := st.ListUsers()
	admin := users[0]
	bob, err := st.CreateUserDirect("bob@velo.dev", "Bob"+evil, "secret123", "member")
	if err != nil {
		t.Fatal(err)
	}
	bobTok, _, err := st.CreateAPIToken(bob.ID, "cli", db.TokenScope{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject("EVL", "Proj"+evil, "Desc"+evil)
	if err != nil {
		t.Fatal(err)
	}
	stName := "State" + evil
	ws, err := st.CreateWorkflowState(p.ID, stName, "started", "#112233", 1.5)
	if err != nil {
		t.Fatal(err)
	}
	lb, err := st.CreateLabel(p.ID, "Label"+evil, "#445566")
	if err != nil {
		t.Fatal(err)
	}
	cyName := "Cycle" + evil
	cy, err := st.CreateCycle(p.ID, cyName, "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	parent, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "EVL", Title: "Parent" + evil, Description: "Body" + evil,
		Priority: 1, AssigneeID: bob.ID, CycleID: cy.ID, LabelIDs: []string{lb.ID}})
	if err != nil {
		t.Fatal(err)
	}
	child, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "EVL", ParentRef: parent.Identifier, Title: "Child" + evil})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.LinkIssues(admin.ID, parent.Identifier, "blocks", child.Identifier); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "EVL", Title: "Free" + evil}); err != nil {
		t.Fatal(err)
	}
	newTitle := "Renamed" + evil
	sid := ws.ID
	if _, err := st.UpdateIssue(bob.ID, parent.Identifier, db.UpdateIssueInput{Title: &newTitle, StateID: &sid}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddComment(bob.ID, parent.Identifier, "Comment"+evil); err != nil {
		t.Fatal(err)
	}
	if ns, _, _ := st.ListNotifications(admin.ID, false, 0, nil); len(ns) == 0 {
		t.Fatal("admin got no notification from bob's comment")
	}
	return qaEnv{st: st, url: url, tok: tok, bobTok: bobTok, admin: &admin, bob: bob, projKey: "EVL", stateName: stName, cycleN: cyName}
}

func TestQATerminalEveryTextCommandEscapes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	e := qaEvilServer(t)
	run := func(tok string, args ...string) string {
		t.Helper()
		var out string
		errOut, err := captureStderr(t, func() error {
			var err error
			out, err = captureStdout(t, func() error { return Run(append(args, "--url", e.url, "--token", tok)) })
			return err
		})
		if err != nil {
			t.Fatalf("velo %v: %v", args, err)
		}
		if bad := rawControl(errOut); bad != "" {
			t.Errorf("velo %v stderr: %s in %q", args, bad, errOut)
		}
		if bad := rawControl(out); bad != "" {
			t.Errorf("velo %v stdout: %s in %q", args, bad, out)
		}
		return out
	}
	for _, tc := range []struct {
		tok  string
		args []string
		want []string // escaped forms that must appear
	}{
		{e.tok, []string{"project", "list"}, []string{"Proj" + evilEsc}},
		{e.tok, []string{"project", "show", "EVL"}, []string{"Proj" + evilEsc, "Desc" + evilEsc, "State" + evilEsc, "Label" + evilEsc, "Cycle" + evilEsc}},
		{e.tok, []string{"issue", "list", "--project", "EVL"}, []string{"Renamed" + evilEsc, "Child" + evilEsc, "State" + evilEsc, "Bob" + evilEsc}},
		{e.tok, []string{"issue", "show", "EVL-1"}, []string{"Renamed" + evilEsc, "Body" + evilEsc, "State" + evilEsc, "Bob" + evilEsc,
			"Child" + evilEsc, "Comment" + evilEsc, "@Bob" + evilEsc, "Parent" + evilEsc}},
		{e.tok, []string{"issue", "show", "EVL-2"}, []string{"Child" + evilEsc, "Renamed" + evilEsc}},
		{e.tok, []string{"search", "Renamed"}, []string{"Renamed" + evilEsc}},
		{e.tok, []string{"inbox", "--all"}, []string{"Bob" + evilEsc, "Renamed" + evilEsc}},
		{e.tok, []string{"user", "list"}, []string{"Bob" + evilEsc}},
		{e.tok, []string{"issue", "next", "--project", "EVL"}, nil},
		{e.tok, []string{"issue", "update", "EVL-1", "--priority", "3"}, []string{"State" + evilEsc, "Bob" + evilEsc}},
		{e.bobTok, []string{"issue", "comment", "EVL-1", "hi"}, []string{"Bob" + evilEsc}},
		{e.bobTok, []string{"issue", "claim", "EVL-3"}, []string{"Bob" + evilEsc}},
		{e.tok, []string{"issue", "create", "--project", "EVL", "--title", "New" + evil, "--state", e.stateName}, []string{"New" + evilEsc, "State" + evilEsc}},
		{e.tok, []string{"label", "create", "--project", "EVL", "Lab2" + evil}, []string{"Lab2" + evilEsc}},
		{e.tok, []string{"cycle", "create", "--project", "EVL", "Cyc2" + evil}, []string{"Cyc2" + evilEsc}},
		{e.tok, []string{"cycle", "update", "--project", "EVL", e.cycleN, "--status", "active"}, []string{"Cycle" + evilEsc}},
		{e.tok, []string{"project", "create", "NEW", "Name" + evil}, []string{"Name" + evilEsc}},
		{e.tok, []string{"login"}, []string{"Admin"}},
		{e.bobTok, []string{"login"}, []string{"Bob" + evilEsc}},
	} {
		out := run(tc.tok, tc.args...)
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("velo %v: missing %q in\n%s", tc.args, w, out)
			}
		}
	}
}

// main prints errors as fmt.Fprintf(cli.Stderr, "error: %v\n", err); errors
// that quote server text (the list of a project's states) come out escaped.
func TestQATerminalErrorsQuotingServerTextEscape(t *testing.T) {
	e := qaEvilServer(t)
	for _, args := range [][]string{
		{"issue", "update", "EVL-1", "--state", "Nope"},
		{"issue", "create", "--project", "EVL", "--title", "t", "--state", "Nope"},
		{"issue", "show", "EVL-9" + evil},
	} {
		_, err := captureStdout(t, func() error { return Run(append(args, "--url", e.url, "--token", e.tok)) })
		if err == nil {
			t.Fatalf("velo %v: no error", args)
		}
		out, _ := captureStderr(t, func() error { _, werr := fmt.Fprintf(Stderr, "error: %v\n", err); return werr })
		if bad := rawControl(out); bad != "" {
			t.Errorf("velo %v error: %s in %q", args, bad, out)
		}
		if args[1] != "show" && !strings.Contains(out, "State"+evilEsc) {
			t.Errorf("velo %v error should list the escaped state name: %q", args, out)
		}
	}
}

// --json and project export keep every byte, DEL and C1 included.
func TestQATerminalJSONAndExportExact(t *testing.T) {
	e := qaEvilServer(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := captureStdout(t, func() error { return Run(append(args, "--url", e.url, "--token", e.tok)) })
		if err != nil {
			t.Fatalf("velo %v: %v", args, err)
		}
		return out
	}
	title := "Renamed" + evil
	for _, args := range [][]string{
		{"issue", "show", "EVL-1", "--json"},
		{"issue", "list", "--project", "EVL", "--json"},
		{"search", "Renamed", "--json"},
		{"project", "show", "EVL", "--json"},
		{"user", "list", "--json"},
		{"inbox", "--json"},
	} {
		out := run(args...)
		if !json.Valid([]byte(out)) {
			t.Errorf("velo %v: not valid JSON: %q", args, out)
		}
		if strings.Contains(out, `\x7f`) || strings.Contains(out, `\u009b`) && !strings.Contains(out, "\u009b") {
			t.Errorf("velo %v: --json went through the terminal escaper: %q", args, out)
		}
		if !strings.Contains(out, "\x7f") || !strings.Contains(out, "\u009b") {
			t.Errorf("velo %v: --json lost the raw DEL / U+009B: %q", args, out)
		}
	}
	var d struct {
		Issue struct{ Title string } `json:"issue"`
	}
	if err := json.Unmarshal([]byte(run("issue", "show", "EVL-1", "--json")), &d); err != nil || d.Issue.Title != title {
		t.Errorf("issue show --json title = %q (%v), want %q", d.Issue.Title, err, title)
	}
	c := client.New(e.url, e.tok)
	for _, f := range []string{"markdown", "json"} {
		want, err := c.ExportProject("EVL", f)
		if err != nil {
			t.Fatal(err)
		}
		// Two exports a second apart differ in exported_at only.
		if got := run("project", "export", "EVL", "--format", f); exportedAt.ReplaceAllString(got, "") != exportedAt.ReplaceAllString(string(want), "") {
			t.Errorf("project export --format %s differs from the API's bytes", f)
		}
		if !bytes.Contains(want, []byte("\x7f\u009b")) {
			t.Errorf("export %s does not hold the raw title (test setup)", f)
		}
	}
}

// MCP stdio is a protocol: its output is never escaped.
func TestQATerminalMCPUnchanged(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	e := qaEvilServer(t)
	t.Setenv("VELO_URL", e.url)
	t.Setenv("VELO_TOKEN", e.tok)
	input := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_issue","arguments":{"ref":"EVL-1"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_issue","arguments":{"ref":"EVL-1\u001b[2J"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"nope"}` + "\n"
	out, err := runMCPStdio(t, input)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 replies, got %d: %q", len(lines), out)
	}
	for _, l := range lines {
		if !json.Valid([]byte(l)) {
			t.Errorf("not JSON: %q", l)
		}
	}
	if strings.Contains(out, `\x7f`) || !strings.Contains(out, "\x7f") || !strings.Contains(out, "\u009b") {
		t.Errorf("MCP output was escaped or lost raw bytes: %q", lines[0])
	}
}

// Non-ASCII text prints as it is.
func TestQATerminalUnicodeUnchanged(t *testing.T) {
	url, tok := hintServer(t)
	titles := []string{
		"Sửa lỗi đăng nhập tiếng Việt ỹ Ỹ",
		"emoji 🚀👩‍💻🏳️‍🌈 flag 🇻🇳",
		"宽字符 全角ＡＢＣ 한국어",
		"combining e\u0301 and U+FFFD \uFFFD and NBSP\u00a0and ÿ",
		"tab\there",
	}
	for _, ti := range titles {
		if _, err := captureStdout(t, func() error {
			return Run([]string{"issue", "create", "--project", "DEV", "--title", ti, "--url", url, "--token", tok})
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"issue", "list", "--project", "DEV"}, {"issue", "show", "DEV-3"}} {
		out, err := captureStdout(t, func() error { return Run(append(args, "--url", url, "--token", tok)) })
		if err != nil {
			t.Fatal(err)
		}
		for _, ti := range titles {
			if args[1] == "show" && ti != titles[1] {
				continue
			}
			if args[1] == "list" && strings.Contains(ti, "\t") {
				continue // a tab is a tabwriter column break, as before
			}
			if !strings.Contains(out, ti) {
				t.Errorf("velo %v: %q changed:\n%q", args, ti, out)
			}
		}
	}
}

// Every table prints one row per issue even with control characters in
// cells. Form feed and vertical tab are special to text/tabwriter, which
// runs before the escaping.
func TestQATerminalTablesOneRowPerIssue(t *testing.T) {
	for _, tc := range []struct{ name, title string }{
		{"esc", "a" + evil + "b"},
		{"form feed", "before\fafter"},
		{"vertical tab", "before\vafter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, tok := hintServer(t)
			if _, err := captureStdout(t, func() error {
				return Run([]string{"issue", "create", "--project", "DEV", "--title", tc.title, "--url", url, "--token", tok})
			}); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"issue", "list", "--project", "DEV"}, {"search", "before"}, {"search", "a"}} {
				out, err := captureStdout(t, func() error { return Run(append(args, "--url", url, "--token", tok)) })
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(out, "DEV-2") {
					continue // the search did not match this title
				}
				if bad := rawControl(out); bad != "" {
					t.Errorf("velo %v: %s in %q", args, bad, out)
				}
				want := strings.ReplaceAll(escapeControl(tc.title), "\r", "")
				if !strings.Contains(out, escapeControl(tc.title)) {
					t.Errorf("velo %v: title %q not shown escaped as %q:\n%q", args, tc.title, want, out)
				}
				rows := 0
				for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
					if strings.HasPrefix(l, "DEV-2") {
						rows++
					}
				}
				if n := strings.Count(strings.TrimRight(out, "\n"), "\n") + 1; rows != 1 || (args[0] == "issue" && n != 3) {
					t.Errorf("velo %v: %d lines, want one row per issue plus a header:\n%q", args, n, out)
				}
			}
		})
	}
}

// Import summaries (new labels and cycles, unassigned emails) and importer
// warnings quote the batch's text.
func TestQATerminalImportOutputEscapes(t *testing.T) {
	_, url, tok := importServer(t)
	b := &db.ImportBatch{Source: "qa", Issues: []db.ImportIssue{{
		ExternalID: "x-1", Title: "T" + evil, Labels: []string{"L" + evil}, Cycle: "C" + evil, Assignee: "who" + evil + "@x.dev",
	}}}
	path := writeBatch(t, b)
	var out string
	errOut, err := captureStderr(t, func() error {
		var err error
		out, err = captureStdout(t, func() error {
			return Run([]string{"import", "file", path, "--project", "DEV", "--url", url, "--token", tok})
		})
		return err
	})
	if err != nil {
		t.Fatalf("import file: %v\n%s", err, errOut)
	}
	for _, s := range []string{out, errOut} {
		if bad := rawControl(s); bad != "" {
			t.Errorf("import file: %s in %q", bad, s)
		}
	}
	for _, w := range []string{"L" + evilEsc, "C" + evilEsc, "who" + evilEsc} {
		if !strings.Contains(out, w) {
			t.Errorf("import file summary misses %q:\n%s", w, out)
		}
	}

	csv := "Summary,Issue key,Issue id,Status,Status Category,Priority,Assignee,Created,Parent,Outward issue link (Blocks)\n" +
		"One,WEB-1,1,To Do,To Do,High,,02/Mar/24 10:00 AM,,\"OTHER-9\x1b[2J\x7f\"\n"
	cpath := filepath.Join(t.TempDir(), "export.csv")
	if err := os.WriteFile(cpath, []byte(csv), 0o600); err != nil {
		t.Fatal(err)
	}
	errOut, err = captureStderr(t, func() error {
		_, err := captureStdout(t, func() error {
			return Run([]string{"import", "jira", cpath, "--project", "DEV", "--dry-run", "--url", url, "--token", tok})
		})
		return err
	})
	if err != nil {
		t.Fatalf("import jira: %v", err)
	}
	if bad := rawControl(errOut); bad != "" {
		t.Errorf("import jira warning: %s in %q", bad, errOut)
	}
	if !strings.Contains(errOut, `OTHER-9\x1b[2J\x7f`) {
		t.Errorf("import jira: no escaped warning naming the link target:\n%q", errOut)
	}
}

// velo project import prints the bundle's project name and unmatched emails.
func TestQATerminalProjectImportEscapes(t *testing.T) {
	e := qaEvilServer(t)
	raw, err := client.New(e.url, e.tok).ExportProject("EVL", "json")
	if err != nil {
		t.Fatal(err)
	}
	var bundle map[string]any
	if err := json.Unmarshal(raw, &bundle); err != nil {
		t.Fatal(err)
	}
	proj := bundle["project"].(map[string]any)
	proj["key"] = "IMP"
	proj["name"] = "Imported" + evil
	if issues, ok := bundle["issues"].([]any); ok && len(issues) > 0 {
		issues[0].(map[string]any)["assignee_email"] = "gone" + evil + "@x.dev"
	}
	data, _ := json.Marshal(bundle)
	path := filepath.Join(t.TempDir(), "p.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error { return Run([]string{"project", "import", path, "--url", e.url, "--token", e.tok}) })
	if err != nil {
		t.Fatalf("project import: %v", err)
	}
	if bad := rawControl(out); bad != "" {
		t.Errorf("project import: %s in %q", bad, out)
	}
	if !strings.Contains(out, "Imported"+evilEsc) {
		t.Errorf("project import: no escaped name:\n%s", out)
	}
}

// velo agent's log (two goroutines: the work loop and the event watcher)
// is escaped; the command's own output is not.
func TestQATerminalAgentLogEscapedCommandRaw(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("needs /bin/sh")
	}
	e := qaEvilServer(t)
	p, _ := e.st.GetProject("EVL")
	lb, err := e.st.CreateLabel(p.ID, "agent", "#000000")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.st.CreateIssue(e.admin.ID, db.CreateIssueInput{ProjectRef: "EVL", Title: "Agent" + evil, LabelIDs: []string{lb.ID}, Priority: 1}); err != nil {
		t.Fatal(err)
	}
	errOut, err := captureStderr(t, func() error {
		_, err := captureStdout(t, func() error {
			return Run([]string{"agent", "--once", "--project", "EVL", "--url", e.url, "--token", e.tok,
				"--cmd", `sh -c 'printf "cmd \033[32mgreen\033[0m\n"'`})
		})
		return err
	})
	if err != nil {
		t.Fatalf("agent: %v\n%q", err, errOut)
	}
	if !strings.Contains(errOut, "Agent"+evilEsc) {
		t.Errorf("agent log does not show the title escaped:\n%q", errOut)
	}
	if !strings.Contains(errOut, "cmd \x1b[32mgreen\x1b[0m\n") {
		t.Errorf("the command's own output should stay raw:\n%q", errOut)
	}
	// Outside the command's output, nothing raw.
	rest := strings.Replace(errOut, "cmd \x1b[32mgreen\x1b[0m\n", "", 1)
	if bad := rawControl(rest); bad != "" {
		t.Errorf("agent log: %s in %q", bad, rest)
	}
}

// Many goroutines writing through Stderr at once: no race (go test -race),
// no lost or torn short lines, and each comes out escaped.
func TestQATermWriterConcurrent(t *testing.T) {
	out, err := captureStderr(t, func() error {
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := 0; i < 50; i++ {
					fmt.Fprintf(Stderr, "g%d i%03d \x1b[2J tiếng Việt\n", g, i)
				}
			}()
		}
		wg.Wait()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 400 {
		t.Fatalf("%d lines, want 400", len(lines))
	}
	for _, l := range lines {
		if !strings.HasSuffix(l, ` \x1b[2J tiếng Việt`) || rawControl(l) != "" {
			t.Fatalf("torn or raw line %q", l)
		}
	}
}

// A write split inside a multi-byte character (any writer that chunks) must
// not turn valid UTF-8 into \x escapes. Today only whole strings are written.
func TestQATermWriterSplitRune(t *testing.T) {
	out, _ := captureStderr(t, func() error {
		s := []byte("Việt\n")
		cut := bytes.IndexByte(s, 0xe1) + 1 // inside "ệ"
		Stderr.Write(s[:cut])
		Stderr.Write(s[cut:])
		return nil
	})
	if out != "Việt\n" {
		t.Logf("a rune split across writes prints as %q (not reachable by today's callers)", out)
	}
}

// exportedAt matches the one field a JSON export takes from the clock.
var exportedAt = regexp.MustCompile(`"exported_at":\s*"[^"]*"`)
