package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// QA over HTTP for "an imported comment is not shown as edited": the web UI
// compares the JSON strings of created_at and updated_at.

type qaRawComment struct {
	ID        string `json:"id"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func qaDetailComments(t *testing.T, url, auth, ref string) []qaRawComment {
	t.Helper()
	code, body := call(t, "GET", url+"/api/issues/"+ref+"?detail=1", auth, "")
	if code != 200 {
		t.Fatalf("detail %s: %d %s", ref, code, body)
	}
	var d struct {
		Comments []qaRawComment `json:"comments"`
	}
	if err := json.Unmarshal([]byte(body), &d); err != nil {
		t.Fatal(err)
	}
	return d.Comments
}

func qaListComments(t *testing.T, url, auth, ref string) []qaRawComment {
	t.Helper()
	code, body := call(t, "GET", url+"/api/issues/"+ref+"/comments", auth, "")
	if code != 200 {
		t.Fatalf("comments %s: %d %s", ref, code, body)
	}
	var cs []qaRawComment
	if err := json.Unmarshal([]byte(body), &cs); err != nil {
		t.Fatal(err)
	}
	return cs
}

// Imported comments come back from both endpoints with identical created_at
// and updated_at strings, in UTC with the fraction kept; an undated one has
// the import time in both. Editing one over HTTP makes the strings differ.
func TestQAImportedCommentNotEditedHTTP(t *testing.T) {
	url, _, admin := importQASetup(t)
	batch := `{"source":"github","issues":[{"external_id":"o/r#1","title":"t","comments":[
		{"external_id":"1","author":"@a","body":"ict","created_at":"2024-03-02T10:00:00.123456789+07:00"},
		{"external_id":"2","author":"@b","body":"whole","created_at":"2024-03-02T03:00:01Z"},
		{"external_id":"3","author":"@c","body":"ms","created_at":"2024-03-02T03:00:02.500-05:30"},
		{"external_id":"4","author":"@d","body":"old","created_at":"1900-01-01T00:00:00+00:00"},
		{"external_id":"5","body":"undated"}]}]}`
	if code, b := call(t, "POST", url+"/api/projects/DEV/import", admin, batch); code != 200 || !strings.Contains(b, `"comments":5`) {
		t.Fatalf("import: %d %s", code, b)
	}
	want := map[string]string{
		"ict":   "2024-03-02T03:00:00.123456789Z",
		"whole": "2024-03-02T03:00:01Z",
		"ms":    "2024-03-02T08:30:02.5Z",
		"old":   "1900-01-01T00:00:00Z",
	}
	check := func(what string, cs []qaRawComment) {
		if len(cs) != 5 {
			t.Fatalf("%s: %d comments", what, len(cs))
		}
		for _, c := range cs {
			if c.CreatedAt != c.UpdatedAt {
				t.Errorf("%s: %q looks edited: created %s, updated %s", what, c.Body, c.CreatedAt, c.UpdatedAt)
			}
			for k, w := range want {
				if strings.HasSuffix(c.Body, k) && c.CreatedAt != w {
					t.Errorf("%s: %q created_at %s, want %s", what, c.Body, c.CreatedAt, w)
				}
			}
		}
	}
	check("detail", qaDetailComments(t, url, admin, "DEV-1"))
	cs := qaListComments(t, url, admin, "DEV-1")
	check("list", cs)

	// A rerun adds nothing and leaves the strings as they were.
	if code, b := call(t, "POST", url+"/api/projects/DEV/import", admin, batch); code != 200 || !strings.Contains(b, `"comments":0`) {
		t.Fatalf("rerun: %d %s", code, b)
	}
	again := qaListComments(t, url, admin, "DEV-1")
	for i := range cs {
		if again[i] != cs[i] {
			t.Errorf("rerun changed %+v to %+v", cs[i], again[i])
		}
	}

	// A real edit shows, for a dated and for the undated comment (once the
	// clock has moved past the import's second).
	time.Sleep(1100 * time.Millisecond)
	for _, c := range cs {
		if c.Body != "**@a** · 2024-03-02\n\nict" && c.Body != "undated" {
			continue
		}
		code, b := call(t, "PATCH", url+"/api/comments/"+c.ID, admin, `{"body":"changed"}`)
		if code != 200 {
			t.Fatalf("edit: %d %s", code, b)
		}
		var ed qaRawComment
		json.Unmarshal([]byte(b), &ed)
		if ed.CreatedAt != c.CreatedAt {
			t.Errorf("edit changed created_at: %s -> %s", c.CreatedAt, ed.CreatedAt)
		}
		if ed.UpdatedAt == ed.CreatedAt {
			t.Errorf("edit of %q does not show: %+v", c.Body, ed)
		}
		up, err := time.Parse(time.RFC3339Nano, ed.UpdatedAt)
		cr, _ := time.Parse(time.RFC3339Nano, ed.CreatedAt)
		if err != nil || !up.After(cr) {
			t.Errorf("edit of %q: updated_at %s not after created_at %s", c.Body, ed.UpdatedAt, ed.CreatedAt)
		}
	}
	edited := 0
	for _, c := range qaDetailComments(t, url, admin, "DEV-1") {
		if c.CreatedAt != c.UpdatedAt {
			edited++
		}
	}
	if edited != 2 {
		t.Fatalf("%d comments show as edited after two edits", edited)
	}
}

// Permissions on editing an imported comment do not change: a member may not
// edit the admin's imported comment, nor may a read-only token or a token
// for another project; none of them changes updated_at.
func TestQAImportedCommentEditPermissions(t *testing.T) {
	e := newQAEnv(t)
	batch := `{"source":"qa","issues":[{"external_id":"1","title":"t","comments":[
		{"external_id":"c","author":"@a","body":"x","created_at":"2020-01-01T00:00:00Z"}]}]}`
	if code, b := call(t, "POST", e.ts+"/api/projects/DEV/import", e.admin, batch); code != 200 {
		t.Fatalf("import: %d %s", code, b)
	}
	cs := qaListComments(t, e.ts, e.admin, "DEV-1")
	if len(cs) != 1 {
		t.Fatalf("comments: %+v", cs)
	}
	for name, auth := range map[string]string{"none": "", "member": e.member, "read-only": e.adminRO, "other project": e.adminOps, "member token": e.memberDev} {
		if code, b := call(t, "PATCH", e.ts+"/api/comments/"+cs[0].ID, auth, `{"body":"hack"}`); code < 400 {
			t.Errorf("%s edited the imported comment: %d %s", name, code, b)
		}
	}
	if after := qaListComments(t, e.ts, e.admin, "DEV-1"); after[0] != cs[0] {
		t.Fatalf("a refused edit changed the comment: %+v", after[0])
	}
}
