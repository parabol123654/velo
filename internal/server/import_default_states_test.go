package server

import (
	"net/http"
	"strings"
	"testing"
)

// Through the HTTP API: an issue in a default state the bundle's states
// omit is a 400 naming it and creates no project.
func TestImportProjectRejectsOmittedDefaultStateHTTP(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	bundle := `{"project":{"key":"BAD","name":"Bad"},"states":[{"name":"Shipped","category":"completed"}],"issues":[{"identifier":"OLD-1","title":"x","state_name":"Done"}]}`
	code, b := call(t, "POST", ts.URL+"/api/projects/import", admin, bundle)
	if code != http.StatusBadRequest || !strings.Contains(b, `OLD-1: \"Done\"`) {
		t.Fatalf("issue in an omitted default: %d %s", code, b)
	}
	if code, _ := call(t, "GET", ts.URL+"/api/projects/BAD", admin, ""); code != http.StatusNotFound {
		t.Fatalf("refused import created the project: %d", code)
	}
}
