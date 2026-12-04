package server

import (
	"encoding/json"
	"net/http"
	"testing"
)

// The JSON import answer names the issues it left unassigned.
func TestImportAnswerNamesUnassignedIssues(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	bundle := `{"version":1,"project":{"key":"NEW","name":"New"},"issues":[` +
		`{"identifier":"OLD-1","number":1,"title":"Mine","assignee":"ADMIN@velo.dev"},` +
		`{"identifier":"OLD-2","number":2,"title":"Theirs","assignee":"nobody@velo.dev"}]}`
	code, out := call(t, "POST", ts.URL+"/api/projects/import", admin, bundle)
	if code != http.StatusCreated {
		t.Fatalf("import: %d %s", code, out)
	}
	var res struct {
		Key        string   `json:"key"`
		Unassigned []string `json:"unassigned"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Key != "NEW" || len(res.Unassigned) != 1 || res.Unassigned[0] != "NEW-2: nobody@velo.dev" {
		t.Fatalf("answer %s (%v)", out, err)
	}
	_, out = call(t, "GET", ts.URL+"/api/issues/NEW-1", admin, "")
	var iss struct {
		AssigneeName string `json:"assignee_name"`
	}
	_ = json.Unmarshal([]byte(out), &iss)
	if iss.AssigneeName != "Admin" {
		t.Errorf("NEW-1 assignee %q, want Admin: %s", iss.AssigneeName, out)
	}
}
