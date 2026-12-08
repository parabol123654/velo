package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// An upload names its issue by id or by identifier (KEY-N, any case); either
// way it is stored with the issue's id (Known gap 27).
func TestUploadLinksToIssueGivenByIdentifier(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	_, body = call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"First"}`)
	var iss struct{ ID string }
	if err := json.Unmarshal([]byte(body), &iss); err != nil || iss.ID == "" {
		t.Fatalf("create issue: %s", body)
	}

	for _, ref := range []string{"DEV-1", "dev-1", iss.ID} {
		att, code := uploadTyped(t, ts.URL, admin, ref, "x.png", "image/png", "\x89PNG\r\n\x1a\n")
		if code != http.StatusCreated {
			t.Fatalf("upload with issue_id %q: status %d", ref, code)
		}
		if att.IssueID != iss.ID {
			t.Errorf("upload with issue_id %q: issue_id %q, want %q", ref, att.IssueID, iss.ID)
		}
		stored, err := srv.store.GetAttachment(att.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.IssueID != iss.ID {
			t.Errorf("upload with issue_id %q stored with issue_id %q, want %q", ref, stored.IssueID, iss.ID)
		}
	}
}

// A token limited to one project cannot attach to another project's issue
// by naming it with an identifier.
func TestUploadByIdentifierKeepsTokenScope(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"OPS","name":"Ops"}`)
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"OPS","title":"Pager"}`)
	users, _ := srv.store.ListUsers()
	devTok, _, err := srv.store.CreateAPIToken(users[0].ID, "dev only", db.TokenScope{Projects: []string{"DEV"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, code := uploadTyped(t, ts.URL, devTok, "ops-1", "x.png", "image/png", "\x89PNG\r\n\x1a\n"); code != http.StatusForbidden {
		t.Fatalf("DEV-only token uploading to ops-1: status %d, want 403", code)
	}
}
