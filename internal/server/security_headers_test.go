package server

import (
	"net/http"
	"testing"
)

// Every response, the SPA and errors included, carries the common security
// headers.
func TestSecurityHeadersOnEveryResponse(t *testing.T) {
	ts, _ := newTestServer(t)
	want := map[string]string{
		"X-Frame-Options":        "DENY",
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "same-origin",
	}
	for _, p := range []string{"/", "/some/spa/route", "/api/health", "/api/me", "/api/nosuch"} {
		resp, err := http.Get(ts.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		for h, v := range want {
			if got := resp.Header.Get(h); got != v {
				t.Errorf("GET %s (%d): %s = %q, want %q", p, resp.StatusCode, h, got, v)
			}
		}
	}
}
