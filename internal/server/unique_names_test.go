package server

import (
	"net/http"
	"strings"
	"testing"
)

// Known gap 21: a project's cycle and state names are unique ignoring case
// (Unicode too, as labels are), on create and on rename.
func TestCycleAndStateNamesAreUnique(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	if code, b := call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`); code != http.StatusCreated {
		t.Fatalf("project: %d %s", code, b)
	}
	if code, b := call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"OPS","name":"Ops"}`); code != http.StatusCreated {
		t.Fatalf("project: %d %s", code, b)
	}

	// Cycles.
	code, b := call(t, "POST", ts.URL+"/api/projects/DEV/cycles", admin, `{"name":"Sprint Ỹ"}`)
	if code != http.StatusCreated {
		t.Fatalf("cycle: %d %s", code, b)
	}
	if code, b := call(t, "POST", ts.URL+"/api/projects/DEV/cycles", admin, `{"name":" sprint ỹ "}`); code != http.StatusConflict || !strings.Contains(b, "Sprint Ỹ") {
		t.Errorf("same cycle name, other case: %d %s, want 409 naming the cycle", code, b)
	}
	if code, b := call(t, "POST", ts.URL+"/api/projects/OPS/cycles", admin, `{"name":"Sprint Ỹ"}`); code != http.StatusCreated {
		t.Errorf("same name in another project: %d %s, want 201", code, b)
	}
	code, b = call(t, "POST", ts.URL+"/api/projects/DEV/cycles", admin, `{"name":"Sprint 2"}`)
	if code != http.StatusCreated {
		t.Fatalf("cycle 2: %d %s", code, b)
	}
	second := idOf(b)
	if code, b := call(t, "PATCH", ts.URL+"/api/cycles/"+second, admin, `{"name":"SPRINT ỹ"}`); code != http.StatusConflict {
		t.Errorf("rename a cycle to another's name: %d %s, want 409", code, b)
	}
	if code, b := call(t, "PATCH", ts.URL+"/api/cycles/"+second, admin, `{"name":"sprint 2","status":"completed"}`); code != http.StatusOK {
		t.Errorf("rename a cycle to its own name in other case: %d %s, want 200", code, b)
	}

	// States: the defaults include "Todo".
	if code, b := call(t, "POST", ts.URL+"/api/projects/DEV/states", admin, `{"name":"todo","category":"unstarted"}`); code != http.StatusConflict || !strings.Contains(b, "Todo") {
		t.Errorf("same state name, other case: %d %s, want 409 naming the state", code, b)
	}
	code, b = call(t, "POST", ts.URL+"/api/projects/DEV/states", admin, `{"name":"QA","category":"started"}`)
	if code != http.StatusCreated {
		t.Fatalf("state: %d %s", code, b)
	}
	qa := idOf(b)
	if code, b := call(t, "PATCH", ts.URL+"/api/states/"+qa, admin, `{"name":"In progress"}`); code != http.StatusConflict {
		t.Errorf("rename a state to another's name: %d %s, want 409", code, b)
	}
	if code, b := call(t, "PATCH", ts.URL+"/api/states/"+qa, admin, `{"name":"qa","color":"#ff0000"}`); code != http.StatusOK {
		t.Errorf("rename a state to its own name in other case: %d %s, want 200", code, b)
	}
}
