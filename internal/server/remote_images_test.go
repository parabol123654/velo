package server

import (
	"net/http"
	"strings"
	"testing"
)

// Images load only from Velo itself, so a remote image in Markdown cannot work
// as a tracking pixel (Known gap 13).
func TestCSPImagesSelfOnly(t *testing.T) {
	ts, _ := newTestServer(t)
	for _, p := range []string{"/", "/some/spa/route", "/api/health"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		got := resp.Header.Values("Content-Security-Policy")
		if len(got) != 1 || !strings.Contains(got[0], "img-src 'self'") {
			t.Errorf("GET %s: Content-Security-Policy = %q, want one policy with img-src 'self'", p, got)
		}
	}
}
