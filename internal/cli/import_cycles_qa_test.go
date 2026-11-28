package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// velo project import surfaces the 400 for a bundle naming an undefined
// cycle or with a bad cycle status (error mentions API 400 and the name),
// creates nothing, and still imports a good bundle.
func TestQAProjectImportCyclesCLI(t *testing.T) {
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
		{`{"project":{"key":"BAD","name":"Bad"},"cycles":[{"name":"Đợt 1"}],"issues":[{"identifier":"OLD-1","title":"x","cycle_name":"Đợt 9"}]}`, `OLD-1: "Đợt 9"`},
		{`{"project":{"key":"BAD","name":"Bad"},"cycles":[{"name":"Sprint 1","status":"Active"}]}`, `unknown status "Active"`},
		{`{"project":{"key":"BAD","name":"Bad"},"cycles":[{"name":" "}]}`, `cycle with no name`},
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
	}
	if _, err := st.GetProject("BAD"); err == nil {
		t.Fatal("refused CLI import created the project")
	}
	out, err := captureStdout(t, func() error {
		return Run([]string{"project", "import", write("good.json", `{"project":{"key":"GOOD","name":"Good"},"cycles":[{"name":"Τέλος","status":"completed"}],"issues":[{"identifier":"OLD-1","title":"x","cycle_name":"ΤΈΛΟΣ"}]}`), "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, "Imported project Good (GOOD)") {
		t.Fatalf("good import: %q %v", out, err)
	}
	iss, err := st.GetIssue("GOOD-1")
	if err != nil || iss.CycleName != "Τέλος" {
		t.Fatalf("GOOD-1: %+v %v", iss, err)
	}
}
