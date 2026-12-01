package cli

import (
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// QA: velo issue list --priority: 0-4 filter (0 = no priority), -1 (the
// default) means no filter, anything else is an error (exit 1) naming the
// value, with nothing printed on stdout.
func TestQACLIIssueListPriority(t *testing.T) {
	e := qaQueryCLI(t) // DEV-1 p4, DEV-2 p2, DEV-3 p3, OPS-1 p4
	users, _ := e.st.ListUsers()
	if _, err := e.st.CreateIssue(users[0].ID, db.CreateIssueInput{ProjectRef: "DEV", Title: "no prio"}); err != nil { // DEV-4 p0
		t.Fatal(err)
	}
	list := func(args ...string) (string, error) {
		return captureStdout(t, func() error {
			return Run(append([]string{"issue", "list", "--url", e.url, "--token", e.tok, "--json"}, args...))
		})
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--priority", "4"}, "DEV-1,OPS-1"},
		{[]string{"--priority", "0"}, "DEV-4"},
		{[]string{"--priority", "1"}, ""},
		{[]string{"--priority", "-1"}, "DEV-1,DEV-2,DEV-3,DEV-4,OPS-1"},
		{[]string{"--priority=-1"}, "DEV-1,DEV-2,DEV-3,DEV-4,OPS-1"},
		{[]string{"--priority", "2", "--project", "DEV"}, "DEV-2"},
	} {
		out, err := list(tc.args...)
		if err != nil {
			t.Errorf("%v: %v", tc.args, err)
			continue
		}
		got := ""
		if strings.TrimSpace(out) != "null" {
			got = qaIDs(t, out)
		}
		if got != tc.want {
			t.Errorf("%v: got [%s] want [%s]", tc.args, got, tc.want)
		}
	}
	for _, p := range []string{"7", "5", "-2", "-100", "1000000"} {
		out, err := list("--priority", p)
		if err == nil || !strings.Contains(err.Error(), "priority") || !strings.Contains(err.Error(), p) {
			t.Errorf("--priority %s: want an error naming priority and %s, got %v (stdout %q)", p, p, err, out)
		}
		if strings.TrimSpace(out) != "" {
			t.Errorf("--priority %s: printed output despite the error: %q", p, out)
		}
	}
	// --priority=-2 form too.
	if out, err := list("--priority=-2"); err == nil || !strings.Contains(err.Error(), "-2") || strings.TrimSpace(out) != "" {
		t.Errorf("--priority=-2: err %v, stdout %q", err, out)
	}
	// Not an integer: the flag parser refuses it before any request.
	if out, err := list("--priority", "urgent"); err == nil {
		t.Errorf("--priority urgent: no error, stdout %q", out)
	}
}
