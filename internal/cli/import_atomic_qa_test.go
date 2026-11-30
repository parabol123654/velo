package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// velo project import of a bundle that fails after the project is made (a
// parent loop) reports the API 400 naming the issue, prints no success,
// leaves no project, and the fixed bundle then imports under the same key.
func TestQAProjectImportAtomicCLI(t *testing.T) {
	st, url, tok := importServer(t)
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, tc := range []struct{ body, want string }{
		{`{"project":{"key":"IMP","name":"Imp"},"issues":[{"identifier":"OLD-1","title":"a","parent_identifier":"OLD-2"},{"identifier":"OLD-2","title":"b","parent_identifier":"OLD-1"}]}`, "would make a loop"},
		{`{"project":{"key":"IMP","name":"Imp"},"issues":[{"identifier":"OLD-1","title":"a","priority":-2}]}`, "issue OLD-1 has priority -2"},
		{`{"project":{"key":"IMP","name":"Imp"},"issues":[{"identifier":"OLD-1","title":"a","comments":[{"body":""}]}]}`, "a comment on OLD-1 has no text"},
	} {
		out, err := captureStdout(t, func() error {
			return Run([]string{"project", "import", write("bad.json", tc.body), "--url", url, "--token", tok})
		})
		if err == nil || !strings.Contains(err.Error(), "API 400") || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err %v, want API 400 containing %s", tc.body, err, tc.want)
		}
		if strings.Contains(out, "Imported project") {
			t.Fatalf("refused import printed success: %q", out)
		}
		if _, err := st.GetProject("IMP"); err == nil {
			t.Fatalf("%s: the failed import left project IMP", tc.body)
		}
	}
	out, err := captureStdout(t, func() error {
		return Run([]string{"project", "import", write("good.json", `{"project":{"key":"IMP","name":"Imp"},"issues":[{"identifier":"OLD-1","title":"a"},{"identifier":"OLD-2","title":"b","parent_identifier":"OLD-1"}]}`), "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, "Imported project Imp (IMP)") {
		t.Fatalf("fixed bundle: %v %q", err, out)
	}
}
