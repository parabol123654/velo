package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA over HTTP for "a JSON import keeps each comment's created_at".

// GET export (JSON) -> POST import under a new key: every comment of the
// copy has the source's created_at string, equal to its updated_at string
// (the drawer's "(edited)" test), in the source's order.
func TestQAImportJSONCommentDatesHTTPRoundTrip(t *testing.T) {
	url, _, admin := importQASetup(t)
	// Dated comments made through the tracker batch import, which stores
	// created_at = updated_at as given.
	dates := []string{
		"2024-03-02T10:00:00.123456789Z",
		"2019-01-01T00:00:00Z", // older than the one before
		"0000-01-01T00:00:00Z",
		"9999-12-31T23:59:59.999999999Z",
		"2024-03-02T10:00:00.5Z",
	}
	var issues []string
	for _, title := range []string{"one", "two"} {
		var cs []string
		for i, at := range dates {
			cs = append(cs, `{"external_id":"`+title+string(rune('a'+i))+`","body":"`+title+` c`+string(rune('a'+i))+`","created_at":"`+at+`"}`)
		}
		issues = append(issues, `{"external_id":"`+title+`","title":"`+title+`","comments":[`+strings.Join(cs, ",")+`]}`)
	}
	if code, b := call(t, "POST", url+"/api/projects/DEV/import", admin, `{"source":"qa","issues":[`+strings.Join(issues, ",")+`]}`); code != 200 {
		t.Fatalf("setup batch: %d %s", code, b)
	}
	code, exp := call(t, "GET", url+"/api/projects/DEV/export?format=json", admin, "")
	if code != 200 {
		t.Fatalf("export: %d %s", code, exp)
	}
	var bundle map[string]any
	if err := json.Unmarshal([]byte(exp), &bundle); err != nil {
		t.Fatal(err)
	}
	bundle["project"].(map[string]any)["key"] = "CPY"
	raw, _ := json.Marshal(bundle)
	if code, b := call(t, "POST", url+"/api/projects/import", admin, string(raw)); code != http.StatusCreated {
		t.Fatalf("import: %d %s", code, b)
	}
	for _, n := range []string{"1", "2"} {
		src := qaDetailComments(t, url, admin, "DEV-"+n)
		cpy := qaDetailComments(t, url, admin, "CPY-"+n)
		list := qaListComments(t, url, admin, "CPY-"+n)
		if len(src) != len(dates) || len(cpy) != len(src) || len(list) != len(src) {
			t.Fatalf("CPY-%s: %d/%d comments, source %d", n, len(cpy), len(list), len(src))
		}
		for i := range src {
			if cpy[i].Body != src[i].Body || cpy[i].CreatedAt != src[i].CreatedAt || cpy[i].UpdatedAt != cpy[i].CreatedAt {
				t.Errorf("CPY-%s comment %d: %+v, source %+v", n, i+1, cpy[i], src[i])
			}
			if list[i] != cpy[i] {
				t.Errorf("CPY-%s comment %d: list %+v, detail %+v", n, i+1, list[i], cpy[i])
			}
		}
	}
}

// Bad created_at values: refused with a 400 and no project; an
// out-of-range date names the comment; null and missing import.
func TestQAImportJSONCommentDatesHTTPBadValues(t *testing.T) {
	url, _, admin := importQASetup(t)
	bundle := func(second string) string {
		return `{"project":{"key":"IMP","name":"Imp"},"issues":[
			{"identifier":"OLD-1","title":"a","comments":[{"body":"x","created_at":"2024-01-01T00:00:00Z"}]},
			{"identifier":"OLD-2","title":"b","parent_identifier":"OLD-1","comments":[{"body":"y","created_at":"2024-01-01T00:00:00Z"},{"body":"z"` + second + `}]}]}`
	}
	for _, tc := range []struct{ field, want string }{
		{`,"created_at":"0000-01-01T00:00:00+00:01"`, "comment 2 on OLD-2"},
		{`,"created_at":"9999-12-31T23:59:59-00:01"`, "comment 2 on OLD-2"},
		{`,"created_at":"+10000-01-01T00:00:00Z"`, ""},
		{`,"created_at":"yesterday"`, ""},
		{`,"created_at":""`, ""},
		{`,"created_at":17}`, ""},
		{`,"created_at":"2024-02-30T00:00:00Z"`, ""},
		{`,"created_at":"2024-01-01"`, ""},
	} {
		code, b := call(t, "POST", url+"/api/projects/import", admin, bundle(tc.field))
		if code != http.StatusBadRequest || !strings.Contains(b, tc.want) {
			t.Errorf("created_at %s: %d %s, want 400 containing %q", tc.field, code, b, tc.want)
		}
		if c, b := call(t, "GET", url+"/api/projects/IMP", admin, ""); c != http.StatusNotFound {
			t.Fatalf("created_at %s left IMP: %d %s", tc.field, c, b)
		}
	}
	if code, b := call(t, "POST", url+"/api/projects/import", admin, bundle(`,"created_at":null`)); code != http.StatusCreated {
		t.Fatalf("created_at null: %d %s", code, b)
	}
	cs := qaDetailComments(t, url, admin, "IMP-2")
	if len(cs) != 2 || cs[0].CreatedAt != "2024-01-01T00:00:00Z" || cs[1].CreatedAt != cs[1].UpdatedAt || strings.HasPrefix(cs[1].CreatedAt, "0001") {
		t.Fatalf("IMP-2 comments: %+v", cs)
	}
}

// Tokens that may not import are refused whatever the dates; the admin's
// stream sees nothing for refused imports and exactly one project.created
// for the good one; a token restricted to OPS does not see it.
func TestQAImportJSONCommentDatesHTTPAccessAndSSE(t *testing.T) {
	url, srv, admin := importQASetup(t)
	users, _ := srv.store.ListUsers()
	readOnly, _, _ := srv.store.CreateAPIToken(users[0].ID, "r", db.TokenScope{Access: "read"})
	ops, _, _ := srv.store.CreateAPIToken(users[0].ID, "ops", db.TokenScope{Projects: []string{"OPS"}})
	opsNext := sseTypes(t, url, ops)
	adminNext := sseTypes(t, url, admin)
	time.Sleep(100 * time.Millisecond) // let both streams register

	good := `{"project":{"key":"IMP","name":"Imp"},"issues":[{"identifier":"OLD-1","title":"a","comments":[{"body":"x","created_at":"2020-02-02T02:02:02.2+02:00"}]}]}`
	bad := strings.Replace(good, `2020-02-02T02:02:02.2+02:00`, `0000-01-01T00:00:00+01:00`, 1)
	for _, tc := range []struct {
		name, tok, body string
		want            int
	}{
		{"no login", "", good, http.StatusUnauthorized},
		{"read-only token", readOnly, good, http.StatusForbidden},
		{"project token", ops, good, http.StatusForbidden},
		{"bad date", admin, bad, http.StatusBadRequest},
	} {
		if c, b := call(t, "POST", url+"/api/projects/import", tc.tok, tc.body); c != tc.want {
			t.Fatalf("%s: %d %s, want %d", tc.name, c, b, tc.want)
		}
	}
	if c, b := call(t, "POST", url+"/api/projects/import", admin, good); c != http.StatusCreated {
		t.Fatalf("good: %d %s", c, b)
	}
	if c, b := call(t, "POST", url+"/api/issues", admin, `{"project_ref":"OPS","title":"marker"}`); c != http.StatusCreated {
		t.Fatalf("marker: %d %s", c, b)
	}
	if ev := adminNext(); !strings.Contains(ev, `"type":"project.created"`) || !strings.Contains(ev, `"key":"IMP"`) {
		t.Fatalf("admin's first event: %s", ev)
	}
	if ev := adminNext(); !strings.Contains(ev, `"type":"issue.created"`) || !strings.Contains(ev, "marker") {
		t.Fatalf("admin's second event (want the marker, no second project.created): %s", ev)
	}
	if ev := opsNext(); !strings.Contains(ev, "marker") {
		t.Fatalf("OPS token saw another project's event first: %s", ev)
	}
	cs := qaDetailComments(t, url, admin, "IMP-1")
	if len(cs) != 1 || cs[0].CreatedAt != "2020-02-02T00:02:02.2Z" || cs[0].UpdatedAt != cs[0].CreatedAt {
		t.Fatalf("IMP-1 comments: %+v", cs)
	}
}
