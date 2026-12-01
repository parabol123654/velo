package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// velo project export --format json, then velo project import under another
// key: comment dates come through; a bundle with an out-of-range comment
// date is an error carrying the API 400 that names the comment, prints no
// success line and creates nothing.
func TestQAProjectImportCommentDatesCLI(t *testing.T) {
	st, url, tok := importServer(t)
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	dates := []time.Time{
		time.Date(2021, 7, 8, 9, 10, 11, 987654321, time.UTC),
		time.Date(1999, 12, 31, 23, 59, 59, 0, time.UTC),
	}
	b := &db.ImportBatch{Source: "qa", Issues: []db.ImportIssue{{ExternalID: "1", Title: "dated"}}}
	for i, at := range dates {
		b.Issues[0].Comments = append(b.Issues[0].Comments, db.ImportComment{ExternalID: string(rune('a' + i)), Body: "c" + string(rune('a'+i)), CreatedAt: at})
	}
	if _, err := st.ImportIssues(mustAdminID(t, st), "DEV", b, false); err != nil {
		t.Fatalf("setup: %v", err)
	}

	exported, err := captureStdout(t, func() error {
		return Run([]string{"project", "export", "DEV", "--format", "json", "--url", url, "--token", tok})
	})
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	var bundle map[string]any
	if err := json.Unmarshal([]byte(exported), &bundle); err != nil {
		t.Fatalf("export is not JSON: %v", err)
	}
	bundle["project"].(map[string]any)["key"] = "CPY"
	raw, _ := json.Marshal(bundle)
	out, err := captureStdout(t, func() error {
		return Run([]string{"project", "import", write("cpy.json", string(raw)), "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, "(CPY)") {
		t.Fatalf("import: %q %v", out, err)
	}
	iss, err := st.GetIssue("CPY-1")
	if err != nil {
		t.Fatal(err)
	}
	cs, _ := st.ListComments(iss.ID)
	if len(cs) != len(dates) {
		t.Fatalf("CPY-1: %d comments", len(cs))
	}
	for i, c := range cs {
		if !c.CreatedAt.Equal(dates[i]) || !c.UpdatedAt.Equal(c.CreatedAt) {
			t.Errorf("CPY-1 comment %d: %v / %v, want %v", i+1, c.CreatedAt, c.UpdatedAt, dates[i])
		}
	}

	bad := write("bad.json", `{"project":{"key":"BAD","name":"Bad"},"issues":[{"identifier":"OLD-1","title":"x"},
		{"identifier":"OLD-2","title":"y","comments":[{"body":"ok"},{"body":"far","created_at":"9999-12-31T23:00:00-02:00"}]}]}`)
	out, err = captureStdout(t, func() error {
		return Run([]string{"project", "import", bad, "--url", url, "--token", tok})
	})
	if err == nil || !strings.Contains(err.Error(), "API 400") || !strings.Contains(err.Error(), "comment 2 on OLD-2") {
		t.Fatalf("bad date: err %v, want API 400 naming comment 2 on OLD-2", err)
	}
	if strings.Contains(out, "Imported project") {
		t.Fatalf("refused import printed success: %q", out)
	}
	if _, err := st.GetProject("BAD"); err == nil {
		t.Fatal("refused CLI import created the project")
	}
}

func mustAdminID(t *testing.T, st *db.Store) string {
	t.Helper()
	users, err := st.ListUsers()
	if err != nil || len(users) == 0 {
		t.Fatalf("users: %v", err)
	}
	return users[0].ID
}
