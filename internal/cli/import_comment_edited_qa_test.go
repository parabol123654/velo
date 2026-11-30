package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA, end to end through the CLI and a test server, for "an imported
// comment is not shown as edited".

type qaShownComment struct {
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// qaShowComments runs `velo issue show REF --json` and returns its comments
// as the JSON strings a client sees.
func qaShowComments(t *testing.T, url, tok, ref string) []qaShownComment {
	t.Helper()
	out, err := captureStdout(t, func() error {
		return Run([]string{"issue", "show", ref, "--json", "--url", url, "--token", tok})
	})
	if err != nil {
		t.Fatalf("issue show %s: %v", ref, err)
	}
	var d struct {
		Comments []qaShownComment `json:"comments"`
	}
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatalf("issue show --json: %v\n%s", err, out)
	}
	return d.Comments
}

func qaNoneEdited(t *testing.T, what string, cs []qaShownComment) {
	t.Helper()
	for _, c := range cs {
		if c.CreatedAt == "" || c.CreatedAt != c.UpdatedAt {
			t.Errorf("%s: %q looks edited: created %q, updated %q", what, c.Body, c.CreatedAt, c.UpdatedAt)
		}
	}
}

func qaCreatedOf(cs []qaShownComment, bodySuffix string) string {
	for _, c := range cs {
		if strings.HasSuffix(c.Body, bodySuffix) {
			return c.CreatedAt
		}
	}
	return "missing"
}

func TestQAImportGitHubCommentsNotEdited(t *testing.T) {
	_, velo, tok := importServer(t)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/issues":
			w.Write([]byte(`[{"number":1,"title":"One","body":"","html_url":"https://github.com/o/r/issues/1","state":"open","user":{"login":"a"},"created_at":"2024-01-01T00:00:00Z"},
				{"number":2,"title":"PR","html_url":"https://github.com/o/r/pull/2","state":"open","user":{"login":"a"},"pull_request":{},"created_at":"2024-01-01T00:00:00Z"}]`))
		case "/repos/o/r/issues/comments":
			w.Write([]byte(`[{"id":11,"issue_url":"https://api.github.com/repos/o/r/issues/1","user":{"login":"bob"},"body":"first","created_at":"2024-03-02T10:00:00Z"},
				{"id":12,"issue_url":"https://api.github.com/repos/o/r/issues/1","user":{"login":"eve"},"body":"second","created_at":"2024-03-02T17:30:00.25+07:00"},
				{"id":13,"issue_url":"https://api.github.com/repos/o/r/issues/2","user":{"login":"eve"},"body":"on a PR","created_at":"2024-03-02T10:00:00Z"}]`))
		case "/repos/o/r/milestones":
			w.Write([]byte(`[]`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer gh.Close()
	run := func() (string, error) {
		return captureStdout(t, func() error {
			return Run([]string{"import", "github", "o/r", "--project", "DEV", "--github-api", gh.URL, "--url", velo, "--token", tok})
		})
	}
	out, err := run()
	if err != nil || !strings.Contains(out, "Imported 1 issues") || !strings.Contains(out, "2 comments") {
		t.Fatalf("import: %q %v", out, err)
	}
	cs := qaShowComments(t, velo, tok, "DEV-1")
	if len(cs) != 2 {
		t.Fatalf("comments: %+v", cs)
	}
	qaNoneEdited(t, "github", cs)
	if got := qaCreatedOf(cs, "first"); got != "2024-03-02T10:00:00Z" {
		t.Errorf("first: created_at %s", got)
	}
	if got := qaCreatedOf(cs, "second"); got != "2024-03-02T10:30:00.25Z" {
		t.Errorf("second: created_at %s", got)
	}
	if out, err := run(); err != nil || !strings.Contains(out, "0 comments") {
		t.Fatalf("rerun: %q %v", out, err)
	}
	if again := qaShowComments(t, velo, tok, "DEV-1"); len(again) != 2 || again[0] != cs[0] || again[1] != cs[1] {
		t.Fatalf("rerun changed the comments: %+v -> %+v", cs, again)
	}
}

func TestQAImportJiraCommentsNotEdited(t *testing.T) {
	_, url, tok := importServer(t)
	csv := "Summary,Issue key,Issue id,Status,Created,Comment,Comment,Comment\n" +
		"One,WEB-1,1,To Do,02/Mar/24 10:00 AM,\"02/Mar/24 11:00 AM;alice;dated\",\"not a date;bob;unreadable\",no separators at all\n" +
		"Two,WEB-2,2,To Do,02/Mar/24 10:00 AM,\"Sat Mar 02 2024 17:00:00 GMT+0700 (Indochina Time);carol;js date\",,\n"
	path := filepath.Join(t.TempDir(), "export.csv")
	if err := os.WriteFile(path, []byte(csv), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error {
		return Run([]string{"import", "jira", path, "--project", "DEV", "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, "Imported 2 issues") || !strings.Contains(out, "4 comments") {
		t.Fatalf("import: %q %v", out, err)
	}
	one := qaShowComments(t, url, tok, "DEV-1")
	if len(one) != 3 {
		t.Fatalf("DEV-1 comments: %+v", one)
	}
	qaNoneEdited(t, "jira DEV-1", one)
	if got := qaCreatedOf(one, "dated"); got != "2024-03-02T11:00:00Z" {
		t.Errorf("dated: created_at %s", got)
	}
	// Unreadable or missing dates get the import time, in both fields.
	for _, suffix := range []string{"unreadable", "no separators at all"} {
		got, err := time.Parse(time.RFC3339Nano, qaCreatedOf(one, suffix))
		if err != nil || time.Since(got) > time.Minute {
			t.Errorf("%s: created_at %v %v, want the import time", suffix, got, err)
		}
	}
	two := qaShowComments(t, url, tok, "DEV-2")
	qaNoneEdited(t, "jira DEV-2", two)
	if got := qaCreatedOf(two, "js date"); got != "2024-03-02T10:00:00Z" {
		t.Errorf("js date: created_at %s", got)
	}
}

// Linear's CSV has no comments: an import adds none.
func TestQAImportLinearHasNoComments(t *testing.T) {
	_, url, tok := importServer(t)
	csv := "ID,Title,Description,Status,Priority,Created\nENG-1,One,,Todo,Low,2024-03-02T10:00:00.000Z\n"
	path := filepath.Join(t.TempDir(), "export.csv")
	if err := os.WriteFile(path, []byte(csv), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := captureStdout(t, func() error {
		return Run([]string{"import", "linear", path, "--project", "DEV", "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, "Imported 1 issues") || !strings.Contains(out, "0 comments") {
		t.Fatalf("import: %q %v", out, err)
	}
	if cs := qaShowComments(t, url, tok, "DEV-1"); len(cs) != 0 {
		t.Fatalf("comments: %+v", cs)
	}
}

// velo import file, with a batch of more issues than one request takes, so
// it is sent in two: every comment keeps its date and is not edited.
func TestQAImportFileCommentsNotEdited(t *testing.T) {
	_, url, tok := importServer(t)
	at := time.Date(2023, 10, 29, 1, 30, 0, 987_654_321, time.FixedZone("BST", 3600))
	b := &db.ImportBatch{Source: "file", Issues: []db.ImportIssue{
		{ExternalID: "A-1", Title: "one", Comments: []db.ImportComment{
			{ExternalID: "A-1#1", Author: "x", Body: "dated", CreatedAt: at},
			{ExternalID: "A-1#2", Body: "undated"},
			{ExternalID: "A-1#3", Body: "epoch", CreatedAt: time.Unix(0, 0)},
		}},
	}}
	// More issues than one request takes (5000), so the CLI splits the batch.
	for i := 2; i <= 5001; i++ {
		it := db.ImportIssue{ExternalID: fmt.Sprintf("B-%d", i), Title: "b"}
		if i%1000 == 0 || i == 5001 {
			it.Comments = []db.ImportComment{{ExternalID: fmt.Sprintf("B-%d#1", i), Author: "y", Body: "late", CreatedAt: at.Add(time.Duration(i) * time.Millisecond)}}
		}
		b.Issues = append(b.Issues, it)
	}
	path := writeBatch(t, b)
	out, err := captureStdout(t, func() error {
		return Run([]string{"import", "file", path, "--project", "DEV", "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, "Imported 5001 issues") {
		t.Fatalf("import: %q %v", out, err)
	}
	cs := qaShowComments(t, url, tok, "DEV-1")
	if len(cs) != 3 {
		t.Fatalf("comments: %+v", cs)
	}
	qaNoneEdited(t, "file", cs)
	if got := qaCreatedOf(cs, "dated"); got != "2023-10-29T00:30:00.987654321Z" {
		t.Errorf("dated: %s", got)
	}
	if got := qaCreatedOf(cs, "epoch"); got != "1970-01-01T00:00:00Z" {
		t.Errorf("epoch: %s", got)
	}
	for _, ref := range []string{"DEV-1000", "DEV-5000", "DEV-5001"} {
		cs := qaShowComments(t, url, tok, ref)
		if len(cs) != 1 {
			t.Fatalf("%s comments: %+v", ref, cs)
		}
		qaNoneEdited(t, ref, cs)
	}
}
