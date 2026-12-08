package server

import (
	"net/http"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// importBundleVia is a project bundle with a comment, a parent and a link, so
// each kind of activity an import writes is there.
func importBundleVia(key string) string {
	return `{"project":{"key":"` + key + `","name":"New"},"issues":[` +
		`{"identifier":"O-1","title":"First","comments":[{"author":"admin@velo.dev","body":"hello"}]},` +
		`{"identifier":"O-2","title":"Second","parent_identifier":"O-1"}],` +
		`"links":[{"source":"O-1","kind":"blocks","target":"O-2"}]}`
}

// checkVia fails unless every comment and activity on key's issues 1 and 2
// carries via.
func checkVia(t *testing.T, srv *Server, key, via string) {
	t.Helper()
	acts := 0
	for _, ref := range []string{key + "-1", key + "-2"} {
		iss := mustIssue(t, srv, ref)
		comments, _ := srv.store.ListComments(iss.ID)
		for _, c := range comments {
			if c.Via != via {
				t.Errorf("%s comment via %q, want %q", ref, c.Via, via)
			}
		}
		list, _ := srv.store.ListActivities(iss.ID)
		for _, a := range list {
			acts++
			if a.Via != via {
				t.Errorf("%s activity %q via %q, want %q", ref, a.Action, a.Via, via)
			}
		}
	}
	if acts < 3 { // created twice, plus the parent and the link
		t.Errorf("%s: only %d activities", key, acts)
	}
}

// A project import made with an API token records the token on what it
// writes, as the batch import does (Known gap 28); one made in the browser
// records nothing.
func TestImportProjectWithTokenRecordsVia(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	users, _ := srv.store.ListUsers()
	tok, _, err := srv.store.CreateAPIToken(users[0].ID, "migrator", db.TokenScope{})
	if err != nil {
		t.Fatal(err)
	}
	if c, out := call(t, "POST", ts.URL+"/api/projects/import", tok, importBundleVia("NEW")); c != http.StatusCreated {
		t.Fatalf("import with token: %d %.300s", c, out)
	}
	checkVia(t, srv, "NEW", "migrator")

	if c, out := call(t, "POST", ts.URL+"/api/projects/import", admin, importBundleVia("WEB")); c != http.StatusCreated {
		t.Fatalf("import in the browser: %d %.300s", c, out)
	}
	checkVia(t, srv, "WEB", "")
}
