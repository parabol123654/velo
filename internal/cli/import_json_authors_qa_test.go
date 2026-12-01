package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// QA for "a JSON import keeps issue dates, comment authors and edits"
// through velo project import: a good bundle gives the author line, the
// issue date and the edit; a bad issue or comment updated_at is an error
// carrying the API 400 that names it, with no success line and no project.
func TestQAProjectImportAuthorsCLI(t *testing.T) {
	st, url, tok := importServer(t)
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := write("good.json", `{"project":{"key":"CPY","name":"Copy"},"issues":[{"identifier":"O-1","title":"t","created_at":"2019-05-06T07:08:09+02:00",
		"comments":[{"author":"Bob [ext]","body":"hi","created_at":"2020-01-01T23:00:00-03:00","updated_at":"2020-01-03T00:00:00Z"}]}]}`)
	out, err := captureStdout(t, func() error {
		return Run([]string{"project", "import", good, "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, "(CPY)") {
		t.Fatalf("import: %q %v", out, err)
	}
	iss, err := st.GetIssue("CPY-1")
	if err != nil {
		t.Fatal(err)
	}
	if !iss.CreatedAt.Equal(time.Date(2019, 5, 6, 5, 8, 9, 0, time.UTC)) {
		t.Errorf("CPY-1 created_at %v", iss.CreatedAt)
	}
	cs, _ := st.ListComments(iss.ID)
	if len(cs) != 1 || cs[0].Body != "**Bob (ext)** · 2020-01-01\n\nhi" ||
		!cs[0].CreatedAt.Equal(time.Date(2020, 1, 2, 2, 0, 0, 0, time.UTC)) || !cs[0].UpdatedAt.Equal(time.Date(2020, 1, 3, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("CPY-1 comments %+v", cs)
	}

	for _, tc := range []struct{ body, want string }{
		{`{"project":{"key":"BAD","name":"Bad"},"issues":[{"identifier":"O-1","title":"x","created_at":"9999-12-31T23:00:00-02:00"}]}`, "issue O-1 has created_at"},
		{`{"project":{"key":"BAD","name":"Bad"},"issues":[{"identifier":"O-1","title":"x","comments":[{"body":"a"},{"body":"b","updated_at":"0000-01-01T00:00:00+05:00"}]}]}`, "comment 2 on O-1 has updated_at"},
	} {
		out, err := captureStdout(t, func() error {
			return Run([]string{"project", "import", write("bad.json", tc.body), "--url", url, "--token", tok})
		})
		if err == nil || !strings.Contains(err.Error(), "API 400") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("bad bundle: err %v, want API 400 naming %q", err, tc.want)
		}
		if strings.Contains(out, "Imported project") {
			t.Errorf("refused import printed success: %q", out)
		}
		if _, err := st.GetProject("BAD"); err == nil {
			t.Fatal("refused CLI import created the project")
		}
	}
}
