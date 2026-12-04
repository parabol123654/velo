package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// velo project import with a JSON file over 4 MB (multibyte text) creates
// the project with the text intact; a file over 32 MB is an error carrying
// the API 400 and the size message, prints no success line and creates
// nothing.
func TestQAProjectImportBigFileCLI(t *testing.T) {
	st, url, tok := importServer(t)
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	desc := strings.Repeat("Đường dài 🚴 ", 400_000) // ~6.4 MB
	big := write("big.json", `{"version":1,"project":{"key":"BIG","name":"Lớn"},"issues":[{"identifier":"OLD-1","number":1,"title":"Một","description":"`+desc+`"}]}`)
	out, err := captureStdout(t, func() error {
		return Run([]string{"project", "import", big, "--url", url, "--token", tok})
	})
	if err != nil || !strings.Contains(out, "Imported project Lớn (BIG)") {
		t.Fatalf("6 MB import: %q %v", out, err)
	}
	is, err := st.GetIssue("BIG-1")
	if err != nil || is.Description != desc {
		t.Fatalf("BIG-1 description not intact: %v", err)
	}

	huge := write("huge.json", `{"version":1,"project":{"key":"HUGE","name":"Huge"},"issues":[{"identifier":"OLD-1","number":1,"title":"x","description":"`+strings.Repeat("y", 33<<20)+`"}]}`)
	out, err = captureStdout(t, func() error {
		return Run([]string{"project", "import", huge, "--url", url, "--token", tok})
	})
	if err == nil || !strings.Contains(err.Error(), "API 400") || !strings.Contains(err.Error(), "larger than 32 MB") {
		t.Fatalf("33 MB import: err %v", err)
	}
	if strings.Contains(out, "Imported project") {
		t.Fatalf("refused import printed success: %q", out)
	}
	if _, err := st.GetProject("HUGE"); err == nil {
		t.Fatal("refused import created the project")
	}
}
