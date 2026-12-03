package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// QA: POST /api/projects/import with assignees.

// An assignee of the wrong type is a 400 and creates nothing; null is no
// assignee; a very long unknown email is listed as sent (trimmed).
func TestQAImportAssigneeHTTPTypes(t *testing.T) {
	url, srv, admin := importQASetup(t)
	for _, bad := range []string{`1`, `true`, `["admin@velo.dev"]`, `{"email":"admin@velo.dev"}`} {
		body := `{"project":{"key":"BAD","name":"Bad"},"issues":[{"identifier":"O-1","title":"t","assignee":` + bad + `}]}`
		if c, out := call(t, "POST", url+"/api/projects/import", admin, body); c != http.StatusBadRequest {
			t.Errorf("assignee %s: %d %s, want 400", bad, c, out)
		}
	}
	if _, err := srv.store.GetProject("BAD"); err == nil {
		t.Fatal("a refused import created project BAD")
	}

	long := strings.Repeat("x", 100_000) + "@gone.dev"
	body := `{"project":{"key":"NUL","name":"Nul"},"issues":[` +
		`{"identifier":"O-1","title":"t","assignee":null},` +
		`{"identifier":"O-2","title":"t","assignee":"  ` + long + `  "}]}`
	c, out := call(t, "POST", url+"/api/projects/import", admin, body)
	if c != http.StatusCreated {
		t.Fatalf("import: %d %.300s", c, out)
	}
	var res struct {
		ID, Key, Name string
		IssueSeq      int `json:"issue_seq"`
		Unassigned    []string
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.ID == "" || res.Key != "NUL" || res.Name != "Nul" || res.IssueSeq != 2 {
		t.Errorf("answer lacks project fields: %.300s", out)
	}
	if len(res.Unassigned) != 1 || res.Unassigned[0] != "NUL-2: "+long {
		t.Errorf("unassigned %d entries: %.120q", len(res.Unassigned), res.Unassigned)
	}
}

// Who may import is unchanged by assignees; the project.created event carries
// the project without "unassigned", and a token restricted to another project
// does not see it.
func TestQAImportAssigneeHTTPAccessAndSSE(t *testing.T) {
	url, srv, admin := importQASetup(t)
	users, _ := srv.store.ListUsers()
	readOnly, _, _ := srv.store.CreateAPIToken(users[0].ID, "r", db.TokenScope{Access: "read"})
	ops, _, _ := srv.store.CreateAPIToken(users[0].ID, "ops", db.TokenScope{Projects: []string{"OPS"}})
	opsNext := sseTypes(t, url, ops)
	adminNext := sseTypes(t, url, admin)

	body := `{"project":{"key":"ASG","name":"Asg"},"issues":[{"identifier":"O-1","title":"t","assignee":"nobody@gone.dev"}]}`
	for _, tc := range []struct {
		name, tok string
		want      int
	}{
		{"no login", "", http.StatusUnauthorized},
		{"read-only token", readOnly, http.StatusForbidden},
		{"project token", ops, http.StatusForbidden},
	} {
		if c, b := call(t, "POST", url+"/api/projects/import", tc.tok, body); c != tc.want {
			t.Fatalf("%s: %d %s, want %d", tc.name, c, b, tc.want)
		}
	}
	c, out := call(t, "POST", url+"/api/projects/import", admin, body)
	if c != http.StatusCreated || !strings.Contains(out, `"unassigned":["ASG-1: nobody@gone.dev"]`) {
		t.Fatalf("import: %d %s", c, out)
	}
	if c, b := call(t, "POST", url+"/api/issues", admin, `{"project_ref":"OPS","title":"marker"}`); c != http.StatusCreated {
		t.Fatalf("marker: %d %s", c, b)
	}
	ev := adminNext()
	if !strings.Contains(ev, `"type":"project.created"`) || !strings.Contains(ev, `"key":"ASG"`) {
		t.Fatalf("admin's first event: %s", ev)
	}
	if strings.Contains(ev, "unassigned") || strings.Contains(ev, "nobody@gone.dev") {
		t.Errorf("project.created carries the import report: %s", ev)
	}
	if ev := opsNext(); strings.Contains(ev, "project.created") || !strings.Contains(ev, "marker") {
		t.Errorf("OPS token's first event: %s", ev)
	}
}

// A member (not admin) importing a bundle that names them gets the issue.
func TestQAImportAssigneeHTTPMemberImportsOwnEmail(t *testing.T) {
	url, srv, admin := importQASetup(t)
	if _, err := srv.store.CreateUserDirect("mem@velo.dev", "Mem", "password123", "member"); err != nil {
		t.Fatal(err)
	}
	_, login := call(t, "POST", url+"/api/auth/login", "", `{"email":"mem@velo.dev","password":"password123"}`)
	mem := sessionOf(t, login)
	body := `{"project":{"key":"MEM","name":"Mem"},"issues":[{"identifier":"O-1","title":"t","assignee":"Mem@Velo.dev"},{"identifier":"O-2","title":"t","assignee":"admin@velo.dev"}]}`
	c, out := call(t, "POST", url+"/api/projects/import", mem, body)
	if c == http.StatusForbidden {
		t.Fatalf("members cannot import: %s", out)
	}
	if c != http.StatusCreated || strings.Contains(out, "unassigned") {
		t.Fatalf("import: %d %s", c, out)
	}
	for ident, name := range map[string]string{"MEM-1": "Mem", "MEM-2": "Admin"} {
		_, got := call(t, "GET", url+"/api/issues/"+ident, admin, "")
		if !strings.Contains(got, `"assignee_name":"`+name+`"`) {
			t.Errorf("%s: %s", ident, got)
		}
	}
}
