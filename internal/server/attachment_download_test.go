package server

import (
	"net/http"
	"strings"
	"testing"
)

// An attachment that is not shown inline is a plain download: served as
// application/octet-stream whatever its name, with a sandboxing CSP.
func TestAttachmentDownloadIsOctetStream(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	for _, tc := range []struct{ name, partType string }{
		{"x.html", "text/html"},
		{"x.svg", "image/svg+xml"},
		{"notes.txt", "text/plain"},
	} {
		att, code := uploadTyped(t, ts.URL, admin, "", tc.name, tc.partType, "<script>alert(1)</script>")
		if code != http.StatusCreated {
			t.Fatalf("%s: upload %d", tc.name, code)
		}
		resp, _ := fetchAtt(t, "GET", ts.URL+att.URL, admin, "")
		if ct := resp.Header.Get("Content-Type"); ct != "application/octet-stream" {
			t.Errorf("%s: Content-Type %q, want application/octet-stream", tc.name, ct)
		}
		if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") {
			t.Errorf("%s: Content-Disposition %q", tc.name, cd)
		}
		if csp := resp.Header.Get("Content-Security-Policy"); !strings.HasSuffix(csp, "; sandbox") {
			t.Errorf("%s: CSP %q, want it to end with sandbox", tc.name, csp)
		}
	}
	// A real image is still shown inline, with its checked type.
	att, _ := uploadTyped(t, ts.URL, admin, "", "a.png", "image/png", "\x89PNG\r\n\x1a\n")
	resp, _ := fetchAtt(t, "GET", ts.URL+att.URL, admin, "")
	if resp.Header.Get("Content-Type") != "image/png" || resp.Header.Get("Content-Disposition") != "" {
		t.Errorf("png: %q %q", resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition"))
	}
}
