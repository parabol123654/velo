package server

import (
	"net/http"
	"strings"
	"testing"
)

// Known gap 1 through the HTTP API: a bundle whose issue names an undefined
// cycle, or whose cycle has a bad status, is a 400 naming it, and creates
// no project.
func TestImportProjectRejectsBadCyclesHTTP(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	for _, tc := range []struct{ bundle, want string }{
		{`{"project":{"key":"BAD","name":"Bad"},"issues":[{"identifier":"OLD-1","title":"x","cycle_name":"Sprint 9"}]}`, `OLD-1: \"Sprint 9\"`},
		{`{"project":{"key":"BAD","name":"Bad"},"cycles":[{"name":"Sprint 1","status":"done"}]}`, `unknown status \"done\"`},
	} {
		code, b := call(t, "POST", ts.URL+"/api/projects/import", admin, tc.bundle)
		if code != http.StatusBadRequest || !strings.Contains(b, tc.want) {
			t.Fatalf("%s: %d %s, want 400 containing %s", tc.bundle, code, b, tc.want)
		}
	}
	if code, _ := call(t, "GET", ts.URL+"/api/projects/BAD", admin, ""); code != http.StatusNotFound {
		t.Fatalf("refused import created the project: %d", code)
	}
}
