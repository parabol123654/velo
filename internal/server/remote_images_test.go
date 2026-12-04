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
		if got := resp.Header.Get("Content-Security-Policy"); !strings.Contains(got, "img-src 'self'") {
			t.Errorf("GET %s: Content-Security-Policy = %q, want img-src 'self'", p, got)
		}
	}
}
