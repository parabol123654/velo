package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

type tokenQAEnv struct {
	t     *testing.T
	url   string
	srv   *Server
	admin string // admin session
	adID  string
}

func newTokenQAEnv(t *testing.T) *tokenQAEnv {
	t.Helper()
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	e := &tokenQAEnv{t: t, url: ts.URL, srv: srv, admin: sessionOf(t, body)}
	users, _ := srv.store.ListUsers()
	e.adID = users[0].ID
	for _, b := range []string{`{"key":"WEB","name":"Web"}`, `{"key":"OPS","name":"Ops"}`} {
		if code, out := call(t, "POST", ts.URL+"/api/projects", e.admin, b); code != http.StatusCreated {
			t.Fatalf("project %s: %d %s", b, code, out)
		}
	}
	call(t, "POST", ts.URL+"/api/issues", e.admin, `{"project_ref":"WEB","title":"web issue"}`)
	call(t, "POST", ts.URL+"/api/issues", e.admin, `{"project_ref":"OPS","title":"ops issue"}`)
	return e
}

func (e *tokenQAEnv) tokenCount() int {
	e.t.Helper()
	toks, err := e.srv.store.ListAPITokens(e.adID)
	if err != nil {
		e.t.Fatal(err)
	}
	return len(toks)
}

func (e *tokenQAEnv) inviteCount() int {
	e.t.Helper()
	invs, err := e.srv.store.ListInvites()
	if err != nil {
		e.t.Fatal(err)
	}
	return len(invs)
}

// Every body that does not decode into the token request is a 400 with a JSON
// error, and no token is created.
func TestQATokenBodyRefusedShapes(t *testing.T) {
	e := newTokenQAEnv(t)
	bodies := []string{
		// wrong types for access
		`{"name":"x","access":5}`, `{"name":"x","access":true}`, `{"name":"x","access":["read"]}`,
		`{"name":"x","access":{"v":"read"}}`,
		// wrong types for projects
		`{"name":"x","projects":"WEB"}`, `{"name":"x","projects":7}`, `{"name":"x","projects":{"0":"WEB"}}`,
		`{"name":"x","projects":[1]}`, `{"name":"x","projects":[["WEB"]]}`, `{"name":"x","projects":true}`,
		// wrong type for name
		`{"name":5}`, `{"name":["x"]}`,
		// misspelled / unknown keys
		`{"name":"x","project":["WEB"]}`, `{"name":"x","acess":"read"}`, `{"name":"x","scope":"read"}`,
		`{"name":"x","access":"read","projects":["WEB"],"expires":"1d"}`, `{"name":"x","TokenScope":{"access":"read"}}`,
		`{"name":"x","project_ids":["WEB"]}`,
		// not an object / broken JSON
		``, ` `, `not json`, `[]`, `"x"`, `42`, `{`, `{"name":"x",}`, `{"name":"x"`,
		`{"name":"x","projects":["WEB"]`,
		// unknown project / invalid access value
		`{"name":"x","projects":["NOPE"]}`, `{"name":"x","projects":["WEB","NOPE"]}`, `{"name":"x","access":"admin"}`,
		`{"name":"x","access":"READ "}`,
	}
	for _, b := range bodies {
		code, out := call(t, "POST", e.url+"/api/tokens", e.admin, b)
		if code != http.StatusBadRequest {
			t.Errorf("token body %q: %d %s, want 400", b, code, out)
			continue
		}
		var v map[string]string
		if err := json.Unmarshal([]byte(out), &v); err != nil || v["error"] == "" || strings.Contains(out, "velo_") {
			t.Errorf("token body %q: bad error body %s", b, out)
		}
	}
	if n := e.tokenCount(); n != 0 {
		t.Fatalf("refused bodies created %d tokens", n)
	}
}

// Bodies that do decode: defaults, the web UI's shape, IDs, case, unicode.
func TestQATokenBodyAcceptedShapes(t *testing.T) {
	e := newTokenQAEnv(t)
	web, _ := e.srv.store.GetProject("WEB")
	cases := []struct {
		body, access, name string
		keys               []string
	}{
		{`{}`, "write", "CLI / MCP Token", nil},
		{`{"name":"ui","access":"read","projects":["WEB"]}`, "read", "ui", []string{"WEB"}}, // api.ts createToken
		{`{"name":"ui all","access":"write","projects":[]}`, "write", "ui all", nil},
		{`{"name":"lower","projects":["web"]}`, "write", "lower", []string{"WEB"}},
		{`{"name":"by id","projects":["` + web.ID + `"]}`, "write", "by id", []string{"WEB"}},
		{`{"name":"Tác tử 🤖 日本","access":"read"}`, "read", "Tác tử 🤖 日本", nil},
		{`{"name":"  pad  "}`, "write", "pad", nil},
		{"\n {\"name\":\"ws\"} \n", "write", "ws", nil},
	}
	for _, c := range cases {
		code, out := call(t, "POST", e.url+"/api/tokens", e.admin, c.body)
		if code != http.StatusCreated {
			t.Errorf("body %q: %d %s, want 201", c.body, code, out)
			continue
		}
		var v struct {
			Token string `json:"token"`
			Meta  struct {
				Name        string   `json:"name"`
				Access      string   `json:"access"`
				ProjectKeys []string `json:"project_keys"`
			} `json:"token_meta"`
		}
		if err := json.Unmarshal([]byte(out), &v); err != nil || !strings.HasPrefix(v.Token, "velo_") {
			t.Fatalf("body %q: bad response %s", c.body, out)
		}
		if v.Meta.Name != c.name || v.Meta.Access != c.access || strings.Join(v.Meta.ProjectKeys, ",") != strings.Join(c.keys, ",") {
			t.Errorf("body %q: meta %+v, want name %q access %q keys %v", c.body, v.Meta, c.name, c.access, c.keys)
		}
	}
}

// A body that holds more than one JSON value, or JSON followed by other data,
// does not decode as one token request. It must not create a token from the
// first value alone (that token would ignore the scope in the rest).
func TestQATokenBodyTrailingData(t *testing.T) {
	e := newTokenQAEnv(t)
	for _, b := range []string{
		`{"name":"x"} {"access":"read","projects":["WEB"]}`,
		`{"name":"x"}{"projects":["WEB"]}`,
		`{"name":"x","access":"read"} garbage`,
		`{"name":"x"}]`,
	} {
		if code, out := call(t, "POST", e.url+"/api/tokens", e.admin, b); code != http.StatusBadRequest {
			t.Errorf("token body %q: %d %s, want 400", b, code, out)
		}
	}
	if n := e.tokenCount(); n != 0 {
		t.Errorf("bodies with trailing data created %d tokens", n)
	}
}

// A projects list whose entries are all empty or null asks for a restricted
// token but names no project; it must not yield a token for every project.
func TestQATokenBodyEmptyProjectEntries(t *testing.T) {
	e := newTokenQAEnv(t)
	for _, b := range []string{`{"name":"x","projects":[null]}`, `{"name":"x","projects":[""]}`, `{"name":"x","projects":["  "]}`} {
		if code, out := call(t, "POST", e.url+"/api/tokens", e.admin, b); code != http.StatusBadRequest {
			t.Errorf("token body %q: %d %s, want 400", b, code, out)
		}
	}
	if n := e.tokenCount(); n != 0 {
		t.Errorf("bodies with empty project entries created %d tokens", n)
	}
}

// Bodies at and over the 4 MB limit.
func TestQATokenBodySize(t *testing.T) {
	e := newTokenQAEnv(t)
	huge := `{"name":"` + strings.Repeat("a", 5<<20) + `"}`
	if code, out := call(t, "POST", e.url+"/api/tokens", e.admin, huge); code != http.StatusBadRequest {
		t.Errorf("5 MB token body: %d %.200s, want 400", code, out)
	}
	hugeKey := `{"` + strings.Repeat("k", 5<<20) + `":1}`
	code, out := call(t, "POST", e.url+"/api/tokens", e.admin, hugeKey)
	if code != http.StatusBadRequest {
		t.Errorf("5 MB unknown key: %d, want 400", code)
	}
	if len(out) > 4096 {
		t.Errorf("error for a huge unknown key echoes %d bytes", len(out))
	}
	// Valid JSON padded past the limit with whitespace after the value.
	padded := `{"name":"pad","projects":["WEB"]}` + strings.Repeat(" ", 5<<20)
	call(t, "POST", e.url+"/api/tokens", e.admin, padded)
	if code, out := call(t, "POST", e.url+"/api/invites", e.admin, `{"role":"`+strings.Repeat("a", 5<<20)+`"}`); code != http.StatusBadRequest {
		t.Errorf("5 MB invite body: %d %.200s, want 400", code, out)
	}
	if e.inviteCount() != 0 {
		t.Errorf("huge invite body created an invite")
	}
	for _, tk := range mustTokens(t, e) {
		if tk.Name != "pad" || len(tk.ProjectIDs) != 1 {
			t.Errorf("unexpected token from size tests: %+v", tk)
		}
	}
}

type qaTok struct {
	Name       string
	ProjectIDs []string
}

func mustTokens(t *testing.T, e *tokenQAEnv) []qaTok {
	t.Helper()
	toks, err := e.srv.store.ListAPITokens(e.adID)
	if err != nil {
		t.Fatal(err)
	}
	out := []qaTok{}
	for _, tk := range toks {
		out = append(out, qaTok{tk.Name, tk.ProjectIDs})
	}
	return out
}

// Who may create tokens and invites.
func TestQATokenInvitePermissions(t *testing.T) {
	e := newTokenQAEnv(t)
	if _, err := e.srv.store.CreateUserDirect("dev@velo.dev", "Dev", "devpass1", "member"); err != nil {
		t.Fatal(err)
	}
	_, body := call(t, "POST", e.url+"/api/auth/login", "", `{"email":"dev@velo.dev","password":"devpass1"}`)
	member := sessionOf(t, body)

	_, out := call(t, "POST", e.url+"/api/tokens", e.admin, `{"name":"full"}`)
	var v struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal([]byte(out), &v)
	full := v.Token
	_, out = call(t, "POST", e.url+"/api/tokens", e.admin, `{"name":"ro","access":"read"}`)
	_ = json.Unmarshal([]byte(out), &v)
	ro := v.Token
	before := e.tokenCount()

	check := func(name, path, bearer, b string, want int) {
		t.Helper()
		if code, out := call(t, "POST", e.url+path, bearer, b); code != want {
			t.Errorf("%s: %d %s, want %d", name, code, out, want)
		}
	}
	// No login: 401 whatever the body.
	check("anon token good", "/api/tokens", "", `{"name":"x"}`, 401)
	check("anon token bad", "/api/tokens", "", `not json`, 401)
	check("anon invite", "/api/invites", "", `{"role":"admin"}`, 401)
	check("bogus bearer", "/api/tokens", "velo_nope", `{}`, 401)
	// API tokens cannot mint tokens or invites, good or bad body.
	check("full token mints", "/api/tokens", full, `{"name":"x"}`, 403)
	check("full token bad body", "/api/tokens", full, `{"projects":"WEB"}`, 403)
	check("ro token mints", "/api/tokens", ro, `{"name":"x"}`, 403)
	check("full token invite", "/api/invites", full, `{"role":"member"}`, 403)
	check("full token bad invite", "/api/invites", full, `not json`, 403)
	if e.tokenCount() != before {
		t.Fatalf("token count changed by refused requests")
	}
	// Member: may create own tokens (strict too), not invites.
	check("member bad body", "/api/tokens", member, `{"name":"x","project":["WEB"]}`, 400)
	check("member good", "/api/tokens", member, `{"name":"mine","access":"read","projects":["OPS"]}`, 201)
	check("member invite", "/api/invites", member, `{"role":"member"}`, 403)
	check("member bad invite", "/api/invites", member, `not json`, 403)
	if e.inviteCount() != 0 {
		t.Fatalf("invites created by refused requests")
	}
}

// A restricted token created through the endpoint really restricts.
func TestQATokenScopeEnforcedAfterCreate(t *testing.T) {
	e := newTokenQAEnv(t)
	mk := func(b string) string {
		t.Helper()
		code, out := call(t, "POST", e.url+"/api/tokens", e.admin, b)
		if code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", b, code, out)
		}
		var v struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal([]byte(out), &v)
		return v.Token
	}
	roWeb := mk(`{"name":"ui","access":"read","projects":["WEB"]}`)
	rwWeb := mk(`{"name":"rw","access":"write","projects":["web"]}`)
	expect := func(name, method, path, tok, b string, want int) string {
		t.Helper()
		code, out := call(t, method, e.url+path, tok, b)
		if code != want {
			t.Errorf("%s: %s %s = %d, want %d (%s)", name, method, path, code, want, out)
		}
		return out
	}
	if out := expect("ro list", "GET", "/api/issues", roWeb, "", 200); strings.Contains(out, "OPS-1") || !strings.Contains(out, "WEB-1") {
		t.Errorf("ro token sees: %s", out)
	}
	expect("ro write own project", "PATCH", "/api/issues/WEB-1", roWeb, `{"priority":1}`, 403)
	expect("ro read other", "GET", "/api/issues/OPS-1", roWeb, "", 403)
	expect("rw write own", "PATCH", "/api/issues/WEB-1", rwWeb, `{"priority":1}`, 200)
	expect("rw write other", "PATCH", "/api/issues/OPS-1", rwWeb, `{"priority":1}`, 403)
	expect("rw create in other", "POST", "/api/issues", rwWeb, `{"project_ref":"OPS","title":"x"}`, 403)
	expect("rw create project", "POST", "/api/projects", rwWeb, `{"key":"NEW","name":"New"}`, 403)
}

// Invite bodies: role values, wrong types, broken JSON.
func TestQAInviteBodies(t *testing.T) {
	e := newTokenQAEnv(t)
	bad := []string{
		`{"role":5}`, `{"role":true}`, `{"role":["admin"]}`, `{"role":{"x":1}}`,
		`{"role":"owner"}`, `{"role":"Admin"}`, `{"role":" member"}`, `{"role":"ADMIN"}`,
		``, `not json`, `{`, `[]`, `"admin"`, `{"role":"member",}`,
	}
	for _, b := range bad {
		if code, out := call(t, "POST", e.url+"/api/invites", e.admin, b); code != http.StatusBadRequest {
			t.Errorf("invite body %q: %d %s, want 400", b, code, out)
		}
	}
	if n := e.inviteCount(); n != 0 {
		t.Fatalf("refused invite bodies created %d invites", n)
	}
	good := []struct{ body, role string }{
		{`{"role":"member"}`, "member"}, // api.ts createInvite
		{`{"role":"admin"}`, "admin"},
		{`{}`, "member"},
		{`{"role":""}`, "member"},
		{`{"role":null}`, "member"},
	}
	for _, g := range good {
		code, out := call(t, "POST", e.url+"/api/invites", e.admin, g.body)
		var v struct {
			Role string `json:"role"`
			Code string `json:"code"`
		}
		_ = json.Unmarshal([]byte(out), &v)
		if code != http.StatusCreated || v.Role != g.role || v.Code == "" {
			t.Errorf("invite body %q: %d %s, want 201 role %s", g.body, code, out, g.role)
		}
	}
}
