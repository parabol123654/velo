package server

import (
	"net/http"
	"strings"
	"testing"
)

// Through the HTTP API: an issue naming a default label the bundle's labels
// omit is a 400 naming it and creates no project.
func TestImportProjectRejectsOmittedDefaultLabelHTTP(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	bundle := `{"project":{"key":"BAD","name":"Bad"},"labels":[{"name":"infra"}],"issues":[{"identifier":"OLD-1","title":"x","labels":["bug"]}]}`
	code, b := call(t, "POST", ts.URL+"/api/projects/import", admin, bundle)
	if code != http.StatusBadRequest || !strings.Contains(b, `OLD-1: \"bug\"`) {
		t.Fatalf("issue with an omitted default label: %d %s", code, b)
	}
	if code, _ := call(t, "GET", ts.URL+"/api/projects/BAD", admin, ""); code != http.StatusNotFound {
		t.Fatalf("refused import created the project: %d", code)
	}
}
