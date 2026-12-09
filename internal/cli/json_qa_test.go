package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/web"
)

// QA for --json on issue create/update/next/claim/check/comment and search.

// jsonQAServer is hintServer plus a read-only token.
func jsonQAServer(t *testing.T) (url, tok, readTok string) {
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
	tok, _, _ = st.CreateAPIToken(admin.ID, "cli", db.TokenScope{})
	readTok, _, _ = st.CreateAPIToken(admin.ID, "ro", db.TokenScope{Access: "read"})
	p, _ := st.CreateProject("DEV", "Dev", "")
	if _, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: p.Key, Title: "First"}); err != nil {
		t.Fatal(err)
	}
	distFS, _ := web.DistFS()
	srv, _ := server.New(st, dir, distFS)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts.URL, tok, readTok
}

// oneJSON checks that out is exactly one JSON value and nothing else, and
// decodes it into v.
func oneJSON(t *testing.T, label, out string, v any) {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(out))
	if err := dec.Decode(v); err != nil {
		t.Fatalf("%s: not JSON: %v\n%s", label, err, out)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		t.Fatalf("%s: more than one value on stdout (%v): %q", label, err, out)
	}
	if !strings.HasSuffix(out, "}\n") && !strings.HasSuffix(out, "]\n") && out != "null\n" {
		t.Fatalf("%s: trailing text after the value: %q", label, out)
	}
}

func jsonRun(t *testing.T, url, tok string, args ...string) (string, error) {
	t.Helper()
	return captureStdout(t, func() error { return Run(append(args, "--url", url, "--token", tok)) })
}

func mustJSONObject(t *testing.T, url, tok string, args ...string) map[string]any {
	t.Helper()
	out, err := jsonRun(t, url, tok, args...)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	var v map[string]any
	oneJSON(t, strings.Join(args, " "), out, &v)
	return v
}

// keysOf lists m's keys, leaving out db.Issue's omitempty fields, which
// come and go with the data.
func keysOf(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		switch k {
		case "parent_id", "parent_identifier", "assignee_id", "assignee_name", "cycle_id", "cycle_name", "due_date", "sub_issues", "links":
			continue
		}
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// Every command's output is one JSON value and nothing more.
func TestQAJSONOutputIsOneValueOnly(t *testing.T) {
	url, tok, _ := jsonQAServer(t)
	mustJSONObject(t, url, tok, "issue", "create", "--project", "DEV", "--title", "Two", "--desc", "- [ ] a\n- [ ] b", "--json")
	mustJSONObject(t, url, tok, "issue", "update", "DEV-2", "--priority", "2", "--json")
	mustJSONObject(t, url, tok, "issue", "check", "DEV-2", "--index", "1", "--json")
	mustJSONObject(t, url, tok, "issue", "comment", "DEV-2", "hi", "--json")
	mustJSONObject(t, url, tok, "issue", "next", "--project", "DEV", "--json")
	mustJSONObject(t, url, tok, "issue", "claim", "DEV-2", "--json")
	out, err := jsonRun(t, url, tok, "search", "Two", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var hits []map[string]any
	oneJSON(t, "search", out, &hits)
	if len(hits) != 1 {
		t.Fatalf("search hits: %v", hits)
	}
}

// --json before, between and after check's positional arguments.
func TestQACheckJSONAnyPosition(t *testing.T) {
	url, tok, _ := jsonQAServer(t)
	mustJSONObject(t, url, tok, "issue", "create", "--project", "DEV", "--title", "C", "--desc", "- [ ] one\n- [ ] two\n- [ ] three", "--json")
	cases := [][]string{
		{"issue", "check", "DEV-2", "--json", "one"},
		{"issue", "check", "DEV-2", "two", "--json"},
		{"issue", "check", "DEV-2", "--json", "--index", "3"},
		{"issue", "check", "DEV-2", "--uncheck", "--json", "one"},
	}
	for _, c := range cases {
		v := mustJSONObject(t, url, tok, c...)
		if _, ok := v["description"].(string); !ok {
			t.Errorf("%v: %v", c, v)
		}
	}
	// --json placed in front of the flags that follow the item.
	out, err := captureStdout(t, func() error {
		return Run([]string{"issue", "check", "DEV-2", "--url", url, "--json", "two", "--token", tok, "--uncheck"})
	})
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	oneJSON(t, "check interleaved", out, &v)
	if strings.Contains(v["description"].(string), "[x] two") {
		t.Errorf("uncheck ignored: %v", v["description"])
	}
}

// --json=false prints text.
func TestQAJSONFalsePrintsText(t *testing.T) {
	url, tok, _ := jsonQAServer(t)
	for _, args := range [][]string{
		{"issue", "create", "--project", "DEV", "--title", "T", "--json=false"},
		{"issue", "update", "DEV-2", "--title", "T2", "--json=false"},
		{"issue", "comment", "DEV-2", "x", "--json=false"},
		{"issue", "next", "--project", "DEV", "--json=false"},
		{"issue", "claim", "DEV-2", "--json=false"},
		{"search", "T2", "--json=false"},
	} {
		out, err := jsonRun(t, url, tok, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if json.Valid([]byte(out)) || strings.HasPrefix(strings.TrimSpace(out), "{") {
			t.Errorf("%v: printed JSON: %q", args, out)
		}
	}
}

// Unicode, quotes, backslashes, tabs and newlines come out as valid JSON
// and decode back to what was sent.
func TestQAJSONUnicodeAndNewlines(t *testing.T) {
	url, tok, _ := jsonQAServer(t)
	title := `Tiêu đề "quoted" \back <b>&amp; 日本語 🚀`
	body := "line one\nline\ttwo\r\n\"three\" </script>   end"
	v := mustJSONObject(t, url, tok, "issue", "create", "--project", "DEV", "--title", title, "--json")
	if v["title"] != title {
		t.Errorf("title: %q, want %q", v["title"], title)
	}
	c := mustJSONObject(t, url, tok, "issue", "comment", "DEV-2", body, "--json")
	if c["body"] != body {
		t.Errorf("body: %q, want %q", c["body"], body)
	}
	v = mustJSONObject(t, url, tok, "issue", "update", "DEV-2", "--desc", body, "--json")
	if v["description"] != body {
		t.Errorf("description: %q, want %q", v["description"], body)
	}
}

// Errors print no JSON and leave stdout empty.
func TestQAJSONErrorsLeaveStdoutEmpty(t *testing.T) {
	url, tok, readTok := jsonQAServer(t)
	for _, c := range []struct {
		tok  string
		args []string
	}{
		{readTok, []string{"issue", "create", "--project", "DEV", "--title", "x", "--json"}},
		{readTok, []string{"issue", "update", "DEV-1", "--title", "x", "--json"}},
		{readTok, []string{"issue", "comment", "DEV-1", "x", "--json"}},
		{readTok, []string{"issue", "claim", "DEV-1", "--json"}},
		{readTok, []string{"issue", "check", "DEV-1", "x", "--json"}},
		{tok, []string{"issue", "create", "--project", "NOPE", "--title", "x", "--json"}},
		{tok, []string{"issue", "create", "--project", "DEV", "--title", "x", "--state", "Nope", "--json"}},
		{tok, []string{"issue", "create", "--project", "DEV", "--title", "x", "--priority", "9", "--json"}},
		{tok, []string{"issue", "create", "--project", "DEV", "--title", "", "--json"}},
		{tok, []string{"issue", "update", "DEV-9", "--title", "x", "--json"}},
		{tok, []string{"issue", "claim", "DEV-9", "--json"}},
		{tok, []string{"issue", "comment", "DEV-9", "x", "--json"}},
		{tok, []string{"issue", "check", "DEV-1", "no such item", "--json"}},
		{tok, []string{"issue", "next", "--project", "NOPE", "--json"}},
		{"velo_not_a_token", []string{"search", "x", "--json"}},
		{"velo_not_a_token", []string{"issue", "next", "--project", "DEV", "--json"}},
	} {
		out, err := jsonRun(t, url, c.tok, c.args...)
		if err == nil {
			t.Errorf("%v: no error, out %q", c.args, out)
			continue
		}
		if out != "" {
			t.Errorf("%v: stdout %q on error %v", c.args, out, err)
		}
	}
	// The read-only create is refused with a 403, not printed.
	_, err := jsonRun(t, url, readTok, "issue", "create", "--project", "DEV", "--title", "x", "--json")
	if err == nil || !strings.Contains(err.Error(), "403") && !strings.Contains(strings.ToLower(err.Error()), "read") {
		t.Errorf("read-only create: %v, want a 403/read-only error", err)
	}
}

// search's own flags where the query belongs are refused; other text that
// starts with "-" is searched.
func TestQASearchDashQueries(t *testing.T) {
	url, tok, _ := jsonQAServer(t)
	for _, q := range []string{"--json", "-json", "--json=1", "--json=false", "--url=x", "-url", "--token", "--token=abc", "---json"} {
		out, err := captureStdout(t, func() error { return Run([]string{"search", q, "--url", unreachableURL}) })
		if err == nil || !strings.Contains(err.Error(), "first") || strings.Contains(err.Error(), "127.0.0.1") {
			t.Errorf("search %q: %v, want refused before a request", q, err)
		}
		if out != "" {
			t.Errorf("search %q: stdout %q", q, out)
		}
	}
	for _, q := range []string{"-v", "--", "-", "-h", "--verbose", "-x=y", "-First"} {
		out, err := jsonRun(t, url, tok, "search", q, "--json")
		if err != nil {
			t.Errorf("search %q: %v", q, err)
			continue
		}
		var hits []map[string]any
		oneJSON(t, "search "+q, out, &hits)
	}
}

// next --label: the labelled issue, or null when none carries the label.
func TestQANextWithLabel(t *testing.T) {
	url, tok, _ := jsonQAServer(t)
	if _, err := jsonRun(t, url, tok, "label", "create", "--project", "DEV", "agent"); err != nil {
		t.Fatal(err)
	}
	if out, err := jsonRun(t, url, tok, "issue", "next", "--project", "DEV", "--label", "agent", "--json"); err != nil || out != "null\n" {
		t.Fatalf("next --label agent with none labelled: %q %v, want null", out, err)
	}
	mustJSONObject(t, url, tok, "issue", "create", "--project", "DEV", "--title", "For the agent", "--label", "agent", "--json")
	v := mustJSONObject(t, url, tok, "issue", "next", "--project", "DEV", "--label", "agent", "--json")
	if v["identifier"] != "DEV-2" {
		t.Errorf("next --label agent: %v", v["identifier"])
	}
}

// create/update/next/claim/check print the same db.Issue fields as
// issue list --json and issue show --json.
func TestQAJSONShapeMatchesIssueList(t *testing.T) {
	url, tok, _ := jsonQAServer(t)
	created := mustJSONObject(t, url, tok, "issue", "create", "--project", "DEV", "--title", "Shape", "--desc", "- [ ] x", "--json")
	out, err := jsonRun(t, url, tok, "issue", "list", "--project", "DEV", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list) == 0 {
		t.Fatalf("issue list --json: %v %s", err, out)
	}
	want := keysOf(list[0])
	if got := keysOf(created); !reflect.DeepEqual(got, want) {
		t.Errorf("create keys %v\nlist keys %v", got, want)
	}
	for _, args := range [][]string{
		{"issue", "update", "DEV-2", "--priority", "1", "--json"},
		{"issue", "check", "DEV-2", "x", "--json"},
		{"issue", "next", "--project", "DEV", "--json"},
		{"issue", "claim", "DEV-2", "--json"},
	} {
		if got := keysOf(mustJSONObject(t, url, tok, args...)); !reflect.DeepEqual(got, want) {
			t.Errorf("%v keys %v\nlist keys %v", args, got, want)
		}
	}
	out, _ = jsonRun(t, url, tok, "search", "Shape", "--json")
	var hits []map[string]any
	if err := json.Unmarshal([]byte(out), &hits); err != nil || len(hits) != 1 {
		t.Fatalf("search: %v %s", err, out)
	}
	if got := keysOf(hits[0]); !reflect.DeepEqual(got, want) {
		t.Errorf("search keys %v\nlist keys %v", got, want)
	}
	// The created issue round-trips into db.Issue.
	b, _ := json.Marshal(created)
	var iss db.Issue
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&iss); err != nil {
		t.Errorf("create --json is not a db.Issue: %v", err)
	}
}

// The comment answer is a db.Comment.
func TestQACommentJSONIsAComment(t *testing.T) {
	url, tok, _ := jsonQAServer(t)
	c := mustJSONObject(t, url, tok, "issue", "comment", "DEV-1", "hello", "--json")
	b, _ := json.Marshal(c)
	var cm db.Comment
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cm); err != nil || cm.Body != "hello" || cm.ID == "" {
		t.Errorf("comment --json: %v %+v", err, cm)
	}
}

// A --json given where the comment body belongs is refused, not posted as
// the comment.
func TestQACommentJSONWhereTheBodyBelongs(t *testing.T) {
	url, tok, _ := jsonQAServer(t)
	out, err := captureStdout(t, func() error {
		return Run([]string{"issue", "comment", "DEV-1", "--json", "--url", url, "--token", tok})
	})
	if err == nil {
		t.Errorf("comment DEV-1 --json: posted a comment whose body is \"--json\" (stdout %q); want it refused like a flag where a reference belongs", out)
	}
}

// A stray argument before --json makes the flag package stop, so --json
// (and any flag after it) is silently ignored and text is printed.
func TestQAJSONAfterAStrayArgumentIsNotIgnored(t *testing.T) {
	url, tok, _ := jsonQAServer(t)
	for _, args := range [][]string{
		{"issue", "claim", "DEV-1", "--url", url, "--token", tok, "extra", "--json"},
		{"issue", "comment", "DEV-1", "hello", "--url", url, "--token", tok, "world", "--json"},
		{"issue", "update", "DEV-1", "--url", url, "--token", tok, "--title", "New", "extra", "--json"},
		{"search", "First", "--url", url, "--token", tok, "extra", "--json"},
	} {
		out, err := captureStdout(t, func() error { return Run(args) })
		if err == nil && !json.Valid([]byte(out)) {
			t.Errorf("%v: no error, and --json ignored: %q", args, out)
		}
	}
}
