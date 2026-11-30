package server

import (
	"strings"
	"testing"
)

// QA, found while testing imported comment dates; the bug is older than
// that change (reproduced on origin/main). A JSON batch accepts any
// RFC 3339 date with a four-digit year, but one that is year 10000 in UTC
// is stored as text the database driver cannot read back as a time, so what
// holds it fails to load with a 500. The import must refuse such a date
// (400) or store something that still loads.

func TestQAImportCommentDateYear10000UTC(t *testing.T) {
	url, _, admin := importQASetup(t)
	batch := `{"source":"qa","issues":[{"external_id":"1","title":"t","comments":[
		{"external_id":"c","author":"@a","body":"x","created_at":"9999-12-31T23:00:00-05:00"}]}]}`
	code, b := call(t, "POST", url+"/api/projects/DEV/import", admin, batch)
	if code == 400 {
		return
	}
	if code != 200 {
		t.Fatalf("import: %d %s", code, b)
	}
	if code, b := call(t, "GET", url+"/api/issues/DEV-1?detail=1", admin, ""); code != 200 {
		t.Fatalf("the issue with that comment no longer loads: %d %s", code, b)
	}
}

func TestQAImportIssueDateYear10000UTC(t *testing.T) {
	url, _, admin := importQASetup(t)
	if code, b := call(t, "POST", url+"/api/issues", admin, `{"project_ref":"DEV","title":"normal"}`); code != 201 {
		t.Fatalf("create: %d %s", code, b)
	}
	batch := `{"source":"qa","issues":[{"external_id":"1","title":"t","created_at":"9999-12-31T23:00:00-05:00"}]}`
	code, b := call(t, "POST", url+"/api/projects/DEV/import", admin, batch)
	if code == 400 {
		return
	}
	if code != 200 || !strings.Contains(b, `"created":1`) {
		t.Fatalf("import: %d %s", code, b)
	}
	if code, b := call(t, "GET", url+"/api/issues?project=DEV", admin, ""); code != 200 {
		t.Fatalf("the project's issue list no longer loads: %d %s", code, b)
	}
}
