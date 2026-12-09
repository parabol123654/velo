package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type qaScaleEnv struct {
	ts, admin, devTok string
	devID, opsID      string
}

func qaScaleServer(t *testing.T) qaScaleEnv {
	t.Helper()
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	e := qaScaleEnv{ts: ts.URL, admin: sessionOf(t, body)}
	_, b := call(t, "POST", e.ts+"/api/projects", e.admin, `{"key":"DEV","name":"Dev"}`)
	e.devID = idOf(b)
	_, b = call(t, "POST", e.ts+"/api/projects", e.admin, `{"key":"OPS","name":"Ops"}`)
	e.opsID = idOf(b)
	if e.devID == "" || e.opsID == "" {
		t.Fatalf("projects not created: %s", b)
	}
	code, b := call(t, "POST", e.ts+"/api/tokens", e.admin, `{"name":"dev agent","projects":["dev"]}`)
	if code != http.StatusCreated {
		t.Fatalf("token with lowercase key: %d %s", code, b)
	}
	var v struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal([]byte(b), &v)
	e.devTok = v.Token
	return e
}

func (e qaScaleEnv) expect(t *testing.T, method, path, tok, body string, want int) string {
	t.Helper()
	code, b := call(t, method, e.ts+path, tok, body)
	if code != want {
		t.Fatalf("%s %s = %d, want %d (%s)", method, path, code, want, b)
	}
	return b
}

func qaIdent(t *testing.T, body string) string {
	t.Helper()
	if strings.TrimSpace(body) == "null" {
		return ""
	}
	var v struct {
		Identifier string `json:"identifier"`
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("bad issue %s", body)
	}
	return v.Identifier
}

// Unknown refs keep their status codes; a restricted token cannot create in
// or read another project by key in any case, by ID, or with spaces.
func TestQAResolveProjectHTTPErrorsAndScope(t *testing.T) {
	e := qaScaleServer(t)
	e.expect(t, "POST", "/api/issues", e.admin, `{"project_ref":"OPS","title":"ops"}`, 201)

	// Unknown project.
	e.expect(t, "POST", "/api/issues", e.admin, `{"project_ref":"NOPE","title":"x"}`, 400)
	e.expect(t, "POST", "/api/issues", e.devTok, `{"project_ref":"NOPE","title":"x"}`, 400)
	e.expect(t, "POST", "/api/issues", e.admin, `{"project_ref":"","title":"x"}`, 400)
	for _, p := range []string{"/api/projects/NOPE", "/api/projects/NOPE/states", "/api/projects/NOPE/labels", "/api/projects/NOPE/cycles"} {
		e.expect(t, "GET", p, e.admin, "", 404)
		e.expect(t, "GET", p, e.devTok, "", 404)
	}
	e.expect(t, "POST", "/api/projects/NOPE/labels", e.admin, `{"name":"x"}`, 404)
	e.expect(t, "POST", "/api/projects/NOPE/cycles", e.admin, `{"name":"x"}`, 404)
	e.expect(t, "GET", "/api/issues?project=NOPE", e.admin, "", 404)
	e.expect(t, "GET", "/api/issues/next?project=NOPE", e.admin, "", 404)
	e.expect(t, "POST", "/api/tokens", e.admin, `{"name":"x","projects":["nope"]}`, 400)

	// Restricted to DEV: OPS in every form is refused.
	for _, ref := range []string{"OPS", "ops", " Ops ", e.opsID, " " + e.opsID} {
		body, _ := json.Marshal(map[string]string{"project_ref": ref, "title": "x"})
		e.expect(t, "POST", "/api/issues", e.devTok, string(body), 403)
		pe := url.PathEscape(ref)
		for _, p := range []string{"/api/projects/" + pe, "/api/projects/" + pe + "/states", "/api/projects/" + pe + "/labels", "/api/projects/" + pe + "/cycles", "/api/projects/" + pe + "/export"} {
			e.expect(t, "GET", p, e.devTok, "", 403)
		}
		e.expect(t, "POST", "/api/projects/"+pe+"/labels", e.devTok, `{"name":"x"}`, 403)
		e.expect(t, "POST", "/api/projects/"+pe+"/cycles", e.devTok, `{"name":"x"}`, 403)
		if b := e.expect(t, "GET", "/api/issues/next?project="+url.QueryEscape(ref), e.devTok, "", 200); qaIdent(t, b) != "" {
			t.Fatalf("next with OPS ref %q through DEV token = %s", ref, b)
		}
	}
	// And DEV in every form works.
	for _, ref := range []string{"DEV", "dev", " dEv ", e.devID} {
		body, _ := json.Marshal(map[string]string{"project_ref": ref, "title": "x"})
		if b := e.expect(t, "POST", "/api/issues", e.devTok, string(body), 201); !strings.HasPrefix(qaIdent(t, b), "DEV-") {
			t.Fatalf("created %s", b)
		}
		pe := url.PathEscape(ref)
		e.expect(t, "GET", "/api/projects/"+pe+"/states", e.devTok, "", 200)
		e.expect(t, "GET", "/api/projects/"+pe+"/labels", e.devTok, "", 200)
		e.expect(t, "GET", "/api/projects/"+pe+"/cycles", e.devTok, "", 200)
	}
	e.expect(t, "POST", "/api/projects/dev/labels", e.devTok, `{"name":"lower"}`, 201)
	e.expect(t, "POST", "/api/projects/"+e.devID+"/cycles", e.devTok, `{"name":"by id"}`, 201)
	if b := e.expect(t, "GET", "/api/issues", e.devTok, "", 200); strings.Contains(b, "OPS-1") {
		t.Fatalf("restricted list leaked OPS: %s", b)
	}
}

// The endpoints that return a project still carry its counts.
func TestQAProjectCountsHTTP(t *testing.T) {
	e := qaScaleServer(t)
	for i := 0; i < 4; i++ {
		e.expect(t, "POST", "/api/issues", e.admin, `{"project_ref":"dev","title":"x"}`, 201)
	}
	e.expect(t, "POST", "/api/issues", e.admin, `{"project_ref":"DEV","title":"x","state_id":"Done"}`, 201)
	e.expect(t, "POST", "/api/issues", e.admin, `{"project_ref":"`+e.opsID+`","title":"x"}`, 201)

	type proj struct {
		Key   string `json:"key"`
		Count int    `json:"issue_count"`
		Open  int    `json:"open_issue_count"`
	}
	var bundle struct {
		Project proj `json:"project"`
	}
	for _, ref := range []string{"DEV", "dev", e.devID} {
		b := e.expect(t, "GET", "/api/projects/"+ref, e.admin, "", 200)
		if err := json.Unmarshal([]byte(b), &bundle); err != nil || bundle.Project.Count != 5 || bundle.Project.Open != 4 {
			t.Fatalf("GET project %s: %s", ref, b)
		}
	}
	var list []proj
	_ = json.Unmarshal([]byte(e.expect(t, "GET", "/api/projects", e.admin, "", 200)), &list)
	for _, p := range list {
		want := map[string][2]int{"DEV": {5, 4}, "OPS": {1, 1}}[p.Key]
		if p.Count != want[0] || p.Open != want[1] {
			t.Fatalf("list %s = %d/%d, want %v", p.Key, p.Count, p.Open, want)
		}
	}
	b := e.expect(t, "GET", "/api/projects/dev/export?format=json", e.admin, "", 200)
	var exp struct {
		Project proj `json:"project"`
	}
	if err := json.Unmarshal([]byte(b), &exp); err != nil || exp.Project.Key != "DEV" || exp.Project.Count != 5 || exp.Project.Open != 4 {
		t.Fatalf("export project = %+v %v", exp.Project, err)
	}
}

// GET /api/issues/next picks in the documented order, honors label and
// project filters, and a restricted token only sees its projects.
func TestQANextIssueHTTP(t *testing.T) {
	e := qaScaleServer(t)
	mk := func(proj string, prio int, labels string) string {
		t.Helper()
		b := e.expect(t, "POST", "/api/issues", e.admin, `{"project_ref":"`+proj+`","title":"x","priority":`+string(rune('0'+prio))+`,"label_ids":[`+labels+`]}`, 201)
		return qaIdent(t, b)
	}
	mk("DEV", 0, "")              // DEV-1
	mk("DEV", 2, `"bug"`)         // DEV-2
	opsUrgent := mk("OPS", 4, "") // OPS-1
	devHigh := mk("DEV", 3, "")   // DEV-3
	got := func(q, tok string) string {
		t.Helper()
		return qaIdent(t, e.expect(t, "GET", "/api/issues/next"+q, tok, "", 200))
	}
	if g := got("", e.admin); g != opsUrgent {
		t.Fatalf("next = %s, want %s", g, opsUrgent)
	}
	if g := got("", e.devTok); g != devHigh {
		t.Fatalf("restricted next = %s, want %s", g, devHigh)
	}
	if g := got("?project=dev", e.admin); g != devHigh {
		t.Fatalf("next dev = %s", g)
	}
	if g := got("?project="+e.devID+"&label=bug", e.admin); g != "DEV-2" {
		t.Fatalf("next dev bug = %s", g)
	}
	if g := got("?label=feature", e.admin); g != "" {
		t.Fatalf("next feature = %s", g)
	}
	e.expect(t, "POST", "/api/issues/"+devHigh+"/claim", e.devTok, "", 200)
	if g := got("", e.devTok); g != "DEV-2" {
		t.Fatalf("after claim = %s", g)
	}
}
