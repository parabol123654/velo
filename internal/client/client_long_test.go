package client

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A large export takes as long as an import: ExportProject must not use the
// short timeout of ordinary calls.
func TestExportProjectUsesLongTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte("# export"))
	}))
	defer ts.Close()
	c := New(ts.URL, "velo_x")
	c.http.Timeout = 50 * time.Millisecond // stands in for the 15-second client
	if out, err := c.ExportProject("VELO", "markdown"); err != nil || string(out) != "# export" {
		t.Fatalf("export: %q %v", out, err)
	}
}

// Importing a bundle takes as long as exporting it.
func TestImportProjectUsesLongTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{"key":"VELO"}`))
	}))
	defer ts.Close()
	c := New(ts.URL, "velo_x")
	c.http.Timeout = 50 * time.Millisecond
	if p, err := c.ImportProject([]byte(`{}`)); err != nil || p.Key != "VELO" {
		t.Fatalf("import: %+v %v", p, err)
	}
}
