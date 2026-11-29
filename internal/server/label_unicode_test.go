package server

import (
	"net/http"
	"strings"
	"testing"
)

// Through the HTTP API: a label differing from an existing one only in
// Unicode case is a 409 naming the existing label.
func TestCreateLabelUnicodeCaseConflictHTTP(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	if code, b := call(t, "POST", ts.URL+"/api/projects/DEV/labels", admin, `{"name":"lỗi"}`); code != http.StatusCreated {
		t.Fatalf("create lỗi: %d %s", code, b)
	}
	code, b := call(t, "POST", ts.URL+"/api/projects/DEV/labels", admin, `{"name":"LỖI"}`)
	if code != http.StatusConflict || !strings.Contains(b, "lỗi") {
		t.Fatalf("create LỖI: %d %s, want 409 naming lỗi", code, b)
	}
}
