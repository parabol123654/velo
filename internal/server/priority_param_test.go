package server

import (
	"strings"
	"testing"
)

// A priority filter that is not 0–4 is a 400, not silently dropped: a script
// asking for ?priority=urgent must not get every issue back and act on them.
func TestListIssuesRejectsBadPriority(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"urgent one","priority":4}`)
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"low one","priority":1}`)

	for _, bad := range []string{"urgent", "4x", "-1", "5"} {
		if code, b := call(t, "GET", ts.URL+"/api/issues?project=DEV&priority="+bad, admin, ""); code != 400 || !strings.Contains(b, "priority") {
			t.Fatalf("priority=%s: %d %s, want a 400 about priority", bad, code, b)
		}
	}
	code, b := call(t, "GET", ts.URL+"/api/issues?project=DEV&priority=4", admin, "")
	if code != 200 || !strings.Contains(b, "urgent one") || strings.Contains(b, "low one") {
		t.Fatalf("priority=4: %d %s", code, b)
	}
}
