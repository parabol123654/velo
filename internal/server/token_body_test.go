package server

import (
	"net/http"
	"testing"
)

// A token or invite request whose body does not decode is refused, and
// nothing is created: a scope that does not parse must not fall back to an
// unrestricted write token.
func TestTokenAndInviteRefuseBadBodies(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	users, _ := srv.store.ListUsers()
	for _, b := range []string{`{"name":"x","projects":"WEB"}`, `{"name":"x","access":5}`, `{"name":"x","project":["WEB"]}`, `{"name":"x","scope":"read"}`, `not json`, ``} {
		if code, out := call(t, "POST", ts.URL+"/api/tokens", admin, b); code != http.StatusBadRequest {
			t.Errorf("token body %q: %d %s, want 400", b, code, out)
		}
	}
	if toks, _ := srv.store.ListAPITokens(users[0].ID); len(toks) != 0 {
		t.Fatalf("refused requests created %d tokens", len(toks))
	}
	for _, b := range []string{`{"role":5}`, `not json`, ``, `{"role":"member"} {"role":"admin"}`} {
		if code, out := call(t, "POST", ts.URL+"/api/invites", admin, b); code != http.StatusBadRequest {
			t.Errorf("invite body %q: %d %s, want 400", b, code, out)
		}
	}
	if invs, _ := srv.store.ListInvites(); len(invs) != 0 {
		t.Fatalf("refused requests created %d invites", len(invs))
	}
	// Good bodies still work.
	if code, out := call(t, "POST", ts.URL+"/api/tokens", admin, `{"name":"ok","projects":[],"access":"read"}`); code != http.StatusCreated {
		t.Fatalf("good token: %d %s", code, out)
	}
	if code, out := call(t, "POST", ts.URL+"/api/invites", admin, `{"role":"member"}`); code != http.StatusCreated {
		t.Fatalf("good invite: %d %s", code, out)
	}
}
