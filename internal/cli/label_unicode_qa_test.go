package cli

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/web"
)

// QA: velo label create surfaces the Unicode-case 409 as an error (non-zero
// exit) naming the existing label, and prints nothing on stdout.
func TestQACLILabelCreateUnicodeCase(t *testing.T) {
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	admin, _ := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	tok, _, _ := st.CreateAPIToken(admin.ID, "cli", db.TokenScope{})
	ro, _, _ := st.CreateAPIToken(admin.ID, "ro", db.TokenScope{Access: "read"})
	st.CreateProject("DEV", "Dev", "")
	st.CreateProject("OPS", "Ops", "")
	distFS, _ := web.DistFS()
	srv, _ := server.New(st, dir, distFS)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	run := func(tok string, args ...string) (string, error) {
		return captureStdout(t, func() error {
			return Run(append([]string{"label", "create", "--url", ts.URL, "--token", tok}, args...))
		})
	}

	out, err := run(tok, "--project", "DEV", "lỗi")
	if err != nil || !strings.Contains(out, "Created label lỗi") {
		t.Fatalf("create lỗi: %v %q", err, out)
	}
	out, err = run(tok, "--project", "DEV", "LỖI")
	if err == nil || !strings.Contains(err.Error(), "lỗi") || out != "" {
		t.Errorf("create LỖI: err %v, out %q; want an error naming lỗi and no output", err, out)
	}
	out, err = run(tok, "--project", "DEV", "--color", "#ff0000", "  Lỗi  ")
	if err == nil {
		t.Errorf("create '  Lỗi  ': want an error, got %q", out)
	}
	if out, err = run(tok, "--project", "OPS", "LỖI"); err != nil {
		t.Errorf("create LỖI in OPS: %v %q", err, out)
	}
	if out, err = run(ro, "--project", "OPS", "ОШИБКА"); err == nil {
		t.Errorf("read-only token created a label: %q", out)
	}
	if _, err = run(tok, "--project", "DEV"); err == nil {
		t.Errorf("no name: want a usage error")
	}
}
