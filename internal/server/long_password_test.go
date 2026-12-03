package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// bcrypt reads at most 72 bytes: a longer password is a 400 on every path
// that sets one, not a 500.
func TestPasswordOver72BytesIs400(t *testing.T) {
	long := strings.Repeat("a", 73)
	ok72 := strings.Repeat("b", 72)

	ts, _ := newTestServer(t)
	if code, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"`+long+`"}`); code != http.StatusBadRequest {
		t.Errorf("setup: %d %s, want 400", code, body)
	}
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)

	if code, body := call(t, "POST", ts.URL+"/api/users", admin, `{"email":"u@velo.dev","name":"U","password":"`+long+`"}`); code != http.StatusBadRequest {
		t.Errorf("create user: %d %s, want 400", code, body)
	}
	code, body := call(t, "POST", ts.URL+"/api/invites", admin, `{"role":"member"}`)
	if code != http.StatusCreated {
		t.Fatalf("invite: %d %s", code, body)
	}
	var inv struct{ Code string }
	_ = json.Unmarshal([]byte(body), &inv)
	if code, body := call(t, "POST", ts.URL+"/api/auth/accept-invite", "", `{"code":"`+inv.Code+`","email":"i@velo.dev","name":"I","password":"`+long+`"}`); code != http.StatusBadRequest {
		t.Errorf("accept invite: %d %s, want 400", code, body)
	}
	if code, body := call(t, "POST", ts.URL+"/api/auth/password", admin, `{"current_password":"password123","new_password":"`+long+`"}`); code != http.StatusBadRequest {
		t.Errorf("change password: %d %s, want 400", code, body)
	}

	// 72 bytes is still fine; the user created with it can be reset.
	code, body = call(t, "POST", ts.URL+"/api/users", admin, `{"email":"u@velo.dev","name":"U","password":"`+ok72+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("create user with 72 bytes: %d %s", code, body)
	}
	var u struct{ ID string }
	_ = json.Unmarshal([]byte(body), &u)
	if code, body := call(t, "POST", ts.URL+"/api/users/"+u.ID+"/password", admin, `{"password":"`+long+`"}`); code != http.StatusBadRequest {
		t.Errorf("admin reset: %d %s, want 400", code, body)
	}

	// The limit counts bytes, not characters: 25 "€" are 75 bytes.
	if code, body := call(t, "POST", ts.URL+"/api/users/"+u.ID+"/password", admin, `{"password":"`+strings.Repeat("€", 25)+`"}`); code != http.StatusBadRequest {
		t.Errorf("admin reset with 75 bytes in 25 characters: %d %s, want 400", code, body)
	}
	if code, body := call(t, "POST", ts.URL+"/api/users/"+u.ID+"/password", admin, `{"password":"`+strings.Repeat("é", 36)+`"}`); code != http.StatusOK {
		t.Errorf("admin reset with 72 bytes in 36 characters: %d %s, want 200", code, body)
	}
}
