package server

import (
	"net/http"
	"strings"
	"testing"
)

// A JSON export bigger than the 4 MB of ordinary requests imports back, and
// one over the import limit is refused with a message that says so.
func TestImportProjectBodySize(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	bundle := func(key string, size int) string {
		return `{"version":1,"project":{"key":"` + key + `","name":"Big"},"issues":[` +
			`{"identifier":"OLD-1","number":1,"title":"Big","description":"` + strings.Repeat("x", size) + `"}]}`
	}
	if code, out := call(t, "POST", ts.URL+"/api/projects/import", admin, bundle("BIG", 5<<20)); code != http.StatusCreated {
		t.Fatalf("5 MB bundle: %d %.200s", code, out)
	}
	code, out := call(t, "POST", ts.URL+"/api/projects/import", admin, bundle("HUGE", maxImportBody+1))
	if code != http.StatusBadRequest || !strings.Contains(out, "larger than") {
		t.Fatalf("oversized bundle: %d %.200s", code, out)
	}
}
