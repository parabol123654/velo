package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA over HTTP for "a JSON import keeps issue dates, comment authors and
// edits" (commits 7b58548, 7121f39, ca8219b).

// A member comments and edits; the admin exports and imports: the copy's
// issue has the source's created_at string, the member's comment starts
// with her name, the edited one keeps both date strings (so the drawer
// still shows "(edited)"), the admin's own comment is unchanged and not
// edited. A member token can import the admin's copy back, and the admin's
// comment then names the admin, without stacking on the member's.
func TestQAImportJSONAuthorsHTTPRoundTrip(t *testing.T) {
	url, srv, admin := importQASetup(t)
	member, err := srv.store.CreateUserDirect("linh@velo.dev", "Linh 🌸", "password123", "member")
	if err != nil {
		t.Fatal(err)
	}
	mtok, _, err := srv.store.CreateAPIToken(member.ID, "m", db.TokenScope{})
	if err != nil {
		t.Fatal(err)
	}
	if c, b := call(t, "POST", url+"/api/issues", admin, `{"project_ref":"DEV","title":"one"}`); c != http.StatusCreated {
		t.Fatalf("issue: %d %s", c, b)
	}
	if c, b := call(t, "POST", url+"/api/issues/DEV-1/comments", mtok, `{"body":"first draft"}`); c != http.StatusCreated {
		t.Fatalf("member comment: %d %s", c, b)
	}
	if c, b := call(t, "POST", url+"/api/issues/DEV-1/comments", admin, `{"body":"admin says"}`); c != http.StatusCreated {
		t.Fatalf("admin comment: %d %s", c, b)
	}
	src := qaDetailComments(t, url, admin, "DEV-1")
	if c, b := call(t, "PATCH", url+"/api/comments/"+src[0].ID, mtok, `{"body":"final text"}`); c != http.StatusOK {
		t.Fatalf("edit: %d %s", c, b)
	}
	src = qaDetailComments(t, url, admin, "DEV-1")
	if src[0].UpdatedAt == src[0].CreatedAt {
		t.Fatalf("setup: the edit did not mark the comment edited: %+v", src[0])
	}
	issueAt := qaIssueCreatedAt(t, url, admin, "DEV-1")

	reimport := func(tok, from, to string) {
		t.Helper()
		code, exp := call(t, "GET", url+"/api/projects/"+from+"/export?format=json", tok, "")
		if code != 200 {
			t.Fatalf("export %s: %d %s", from, code, exp)
		}
		var bundle map[string]any
		if err := json.Unmarshal([]byte(exp), &bundle); err != nil {
			t.Fatal(err)
		}
		cs := bundle["issues"].([]any)[0].(map[string]any)["comments"].([]any)
		if _, ok := cs[0].(map[string]any)["updated_at"]; !ok {
			t.Fatalf("export of %s has no comment updated_at: %v", from, cs[0])
		}
		bundle["project"].(map[string]any)["key"] = to
		raw, _ := json.Marshal(bundle)
		if code, b := call(t, "POST", url+"/api/projects/import", tok, string(raw)); code != http.StatusCreated {
			t.Fatalf("import %s: %d %s", to, code, b)
		}
	}
	reimport(admin, "DEV", "CPY")
	if got := qaIssueCreatedAt(t, url, admin, "CPY-1"); got != issueAt {
		t.Errorf("CPY-1 created_at %s, want %s", got, issueAt)
	}
	cpy := qaDetailComments(t, url, admin, "CPY-1")
	day := src[0].CreatedAt[:10]
	if len(cpy) != 2 || cpy[0].Body != "**Linh 🌸** · "+day+"\n\nfinal text" || cpy[0].CreatedAt != src[0].CreatedAt || cpy[0].UpdatedAt != src[0].UpdatedAt {
		t.Fatalf("CPY-1 member comment: %+v, source %+v", cpy, src[0])
	}
	if cpy[1].Body != "admin says" || cpy[1].CreatedAt != src[1].CreatedAt || cpy[1].UpdatedAt != cpy[1].CreatedAt {
		t.Fatalf("CPY-1 admin comment: %+v, source %+v", cpy[1], src[1])
	}

	reimport(mtok, "CPY", "BACK")
	back := qaDetailComments(t, url, admin, "BACK-1")
	// The copy's comments are stored as Admin's, and a line naming Linh is
	// not trusted for an Admin comment, so Admin is named above it.
	if len(back) != 2 || back[0].Body != "**Admin** · "+day+"\n\n"+cpy[0].Body || back[0].UpdatedAt != src[0].UpdatedAt ||
		back[1].Body != "**Admin** · "+day+"\n\nadmin says" || back[1].UpdatedAt != back[1].CreatedAt {
		t.Fatalf("BACK-1: %+v", back)
	}
	if got := qaIssueCreatedAt(t, url, admin, "BACK-1"); got != issueAt {
		t.Errorf("BACK-1 created_at %s, want %s", got, issueAt)
	}
}

func qaIssueCreatedAt(t *testing.T, url, auth, ref string) string {
	t.Helper()
	code, body := call(t, "GET", url+"/api/issues/"+ref, auth, "")
	if code != 200 {
		t.Fatalf("issue %s: %d %s", ref, code, body)
	}
	var d struct {
		CreatedAt string `json:"created_at"`
		Issue     *struct {
			CreatedAt string `json:"created_at"`
		} `json:"issue"`
	}
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	if d.Issue != nil {
		return d.Issue.CreatedAt
	}
	return d.CreatedAt
}

// Bad issue and comment dates are a 400 naming them, with no project left;
// an old bundle (no updated_at key, nulls) imports; the issue list of a
// project with dates at the ends of the range still loads.
func TestQAImportJSONAuthorsHTTPBadAndOld(t *testing.T) {
	url, _, admin := importQASetup(t)
	for _, tc := range []struct{ issue, comment, want string }{
		{`,"created_at":"0000-01-01T00:00:00+00:01"`, ``, "issue OLD-2 has created_at"},
		{`,"created_at":"9999-12-31T23:59:59-00:01"`, ``, "issue OLD-2 has created_at"},
		{``, `,"created_at":"2024-01-01T00:00:00Z","updated_at":"9999-12-31T23:59:59-00:01"`, "comment 1 on OLD-2 has updated_at"},
		{``, `,"updated_at":"0000-01-01T00:00:00+01:00"`, "comment 1 on OLD-2 has updated_at"},
		{``, `,"updated_at":"soon"`, ""},
		{``, `,"updated_at":""`, ""},
		{``, `,"updated_at":5`, ""},
		{`,"created_at":"2024-13-01T00:00:00Z"`, ``, ""},
	} {
		body := `{"project":{"key":"IMP","name":"Imp"},"issues":[{"identifier":"OLD-1","title":"a"},
			{"identifier":"OLD-2","title":"b"` + tc.issue + `,"comments":[{"author":"Bob","body":"x"` + tc.comment + `}]}]}`
		code, b := call(t, "POST", url+"/api/projects/import", admin, body)
		if code != http.StatusBadRequest || !strings.Contains(b, tc.want) {
			t.Errorf("issue %s comment %s: %d %s, want 400 containing %q", tc.issue, tc.comment, code, b, tc.want)
		}
		if c, b := call(t, "GET", url+"/api/projects/IMP", admin, ""); c != http.StatusNotFound {
			t.Fatalf("refused import left IMP: %d %s", c, b)
		}
	}
	old := `{"version":1,"project":{"key":"IMP","name":"Imp"},"issues":[
		{"identifier":"OLD-1","title":"far","created_at":"9999-12-31T23:59:59.999999999Z","comments":[{"author":"Bob","body":"no key","created_at":"2024-01-01T00:00:00Z"}]},
		{"identifier":"OLD-2","title":"zero","created_at":"0000-01-01T00:00:00Z","comments":[{"author":null,"body":"null author","created_at":null,"updated_at":null}]}]}`
	if code, b := call(t, "POST", url+"/api/projects/import", admin, old); code != http.StatusCreated {
		t.Fatalf("old bundle: %d %s", code, b)
	}
	if got := qaIssueCreatedAt(t, url, admin, "IMP-1"); got != "9999-12-31T23:59:59.999999999Z" {
		t.Errorf("IMP-1 created_at %s", got)
	}
	if got := qaIssueCreatedAt(t, url, admin, "IMP-2"); got != "0000-01-01T00:00:00Z" {
		t.Errorf("IMP-2 created_at %s", got)
	}
	c1 := qaDetailComments(t, url, admin, "IMP-1")
	if len(c1) != 1 || c1[0].Body != "**Bob** · 2024-01-01\n\nno key" || c1[0].UpdatedAt != c1[0].CreatedAt {
		t.Errorf("IMP-1 comments %+v", c1)
	}
	c2 := qaDetailComments(t, url, admin, "IMP-2")
	if len(c2) != 1 || c2[0].Body != "null author" || c2[0].UpdatedAt != c2[0].CreatedAt {
		t.Errorf("IMP-2 comments %+v", c2)
	}
	for _, path := range []string{"/api/issues?project=IMP", "/api/issues/next?project=IMP", "/api/projects/IMP/export?format=json", "/api/projects/IMP/export?format=markdown", "/api/search?q=far"} {
		if code, b := call(t, "GET", url+path, admin, ""); code != 200 {
			t.Errorf("GET %s: %d %.200s", path, code, b)
		}
	}
}

// Who may import a bundle with other people's comments: no login, a
// read-only token, a project-restricted token and a disabled user are
// refused; a member's session token may. The admin's stream sees one
// project.created per import and nothing for refused ones; the OPS token
// sees neither.
func TestQAImportJSONAuthorsHTTPAccessAndSSE(t *testing.T) {
	url, srv, admin := importQASetup(t)
	users, _ := srv.store.ListUsers()
	readOnly, _, _ := srv.store.CreateAPIToken(users[0].ID, "r", db.TokenScope{Access: "read"})
	ops, _, _ := srv.store.CreateAPIToken(users[0].ID, "ops", db.TokenScope{Projects: []string{"OPS"}})
	gone, err := srv.store.CreateUserDirect("gone@velo.dev", "Gone", "password123", "member")
	if err != nil {
		t.Fatal(err)
	}
	goneTok, _, _ := srv.store.CreateAPIToken(gone.ID, "g", db.TokenScope{})
	disabled := true
	if _, err := srv.store.UpdateUser(users[0].ID, gone.ID, db.UpdateUserInput{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	member, _ := srv.store.CreateUserDirect("m@velo.dev", "Mem", "password123", "member")
	memTok, _, _ := srv.store.CreateAPIToken(member.ID, "m", db.TokenScope{})
	opsNext := sseTypes(t, url, ops)
	adminNext := sseTypes(t, url, admin)
	time.Sleep(100 * time.Millisecond)

	bundle := func(key string) string {
		return `{"project":{"key":"` + key + `","name":"N"},"issues":[{"identifier":"O-1","title":"a","created_at":"2001-01-01T00:00:00Z",
			"comments":[{"author":"Bob","body":"x","created_at":"2001-01-01T00:00:00Z","updated_at":"2001-01-02T00:00:00Z"}]}]}`
	}
	for _, tc := range []struct {
		name, tok string
		want      int
	}{
		{"no login", "", http.StatusUnauthorized},
		{"read-only", readOnly, http.StatusForbidden},
		{"project token", ops, http.StatusForbidden},
		{"disabled user", goneTok, http.StatusUnauthorized},
	} {
		if c, b := call(t, "POST", url+"/api/projects/import", tc.tok, bundle("NO")); c != tc.want {
			t.Errorf("%s: %d %s, want %d", tc.name, c, b, tc.want)
		}
	}
	if c, b := call(t, "POST", url+"/api/projects/import", memTok, bundle("MEM")); c != http.StatusCreated {
		t.Fatalf("member import: %d %s", c, b)
	}
	if c, b := call(t, "POST", url+"/api/issues", admin, `{"project_ref":"OPS","title":"marker"}`); c != http.StatusCreated {
		t.Fatalf("marker: %d %s", c, b)
	}
	if ev := adminNext(); !strings.Contains(ev, `"type":"project.created"`) || !strings.Contains(ev, `"key":"MEM"`) {
		t.Fatalf("admin's first event: %s", ev)
	}
	if ev := adminNext(); !strings.Contains(ev, "marker") {
		t.Fatalf("admin's second event (want the marker): %s", ev)
	}
	if ev := opsNext(); !strings.Contains(ev, "marker") {
		t.Fatalf("OPS token saw another project's event first: %s", ev)
	}
	cs := qaDetailComments(t, url, admin, "MEM-1")
	if len(cs) != 1 || cs[0].Body != "**Bob** · 2001-01-01\n\nx" || cs[0].CreatedAt != "2001-01-01T00:00:00Z" || cs[0].UpdatedAt != "2001-01-02T00:00:00Z" {
		t.Fatalf("MEM-1 comments %+v", cs)
	}
}
