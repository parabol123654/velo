package server

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

const qaPNG = "\x89PNG\r\n\x1a\n"

type qaRefEnv struct {
	url   string
	srv   *Server
	admin string
}

func qaRefSetup(t *testing.T, keys ...string) qaRefEnv {
	t.Helper()
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	for _, k := range keys {
		if code, b := call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"`+k+`","name":"`+k+`"}`); code != http.StatusCreated && code != http.StatusOK {
			t.Fatalf("create project %s: %d %s", k, code, b)
		}
	}
	return qaRefEnv{url: ts.URL, srv: srv, admin: admin}
}

func (e qaRefEnv) issue(t *testing.T, key, title string) (id, identifier string) {
	t.Helper()
	code, body := call(t, "POST", e.url+"/api/issues", e.admin, `{"project_ref":"`+key+`","title":"`+title+`"}`)
	var iss struct{ ID, Identifier string }
	if err := json.Unmarshal([]byte(body), &iss); err != nil || iss.ID == "" {
		t.Fatalf("create issue in %s: %d %s", key, code, body)
	}
	return iss.ID, iss.Identifier
}

// qaUploadFiles counts the files in uploads/, to check a refused upload
// leaves nothing behind.
func qaUploadFiles(t *testing.T, srv *Server) int {
	t.Helper()
	entries, err := os.ReadDir(srv.uploadsDir)
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func TestQAUploadIdentifierVariants(t *testing.T) {
	e := qaRefSetup(t, "DEV", "DEVOPS", "DEV1")
	devID, devIdent := e.issue(t, "DEV", "dev one")
	opsID, _ := e.issue(t, "DEVOPS", "devops one")
	dev1ID, _ := e.issue(t, "DEV1", "dev1 one")
	if devIdent != "DEV-1" {
		t.Fatalf("identifier %q, want DEV-1", devIdent)
	}

	ok := []struct{ ref, want string }{
		{"  DEV-1  ", devID},
		{"\tdev-1\n", devID},
		{"Dev-1", devID},
		{"dEv-1", devID},
		{" " + devID + " ", devID},
		{"DEVOPS-1", opsID},
		{"devops-1", opsID},
		{"DEV1-1", dev1ID},
	}
	for _, c := range ok {
		att, code := uploadTyped(t, e.url, e.admin, c.ref, "x.png", "image/png", qaPNG)
		if code != http.StatusCreated {
			t.Errorf("issue_id %q: status %d, want 201", c.ref, code)
			continue
		}
		if att.IssueID != c.want {
			t.Errorf("issue_id %q: response issue_id %q, want %q", c.ref, att.IssueID, c.want)
		}
		stored, err := e.srv.store.GetAttachment(att.ID)
		if err != nil {
			t.Fatal(err)
		}
		if stored.IssueID != c.want {
			t.Errorf("issue_id %q: stored issue_id %q, want %q", c.ref, stored.IssueID, c.want)
		}
	}

	before := qaUploadFiles(t, e.srv)
	for _, ref := range []string{"DEV-2", "DEV-0", "DEV-01", "DEV-", "DEV", "NOPE-1", "DEVOP-1", "DEV-1-1", "DEV 1", "1", "-1", "deadbeef", "DEV-99999999999999999999"} {
		if _, code := uploadTyped(t, e.url, e.admin, ref, "x.png", "image/png", qaPNG); code != http.StatusNotFound {
			t.Errorf("issue_id %q: status %d, want 404", ref, code)
		}
	}
	if after := qaUploadFiles(t, e.srv); after != before {
		t.Errorf("refused uploads left %d files in uploads/", after-before)
	}
	var rows int
	_ = e.srv.store.DB().QueryRow(`SELECT COUNT(*) FROM attachments`).Scan(&rows)
	if rows != len(ok) {
		t.Errorf("attachments rows %d, want %d", rows, len(ok))
	}
}

func TestQAUploadToDeletedIssue(t *testing.T) {
	e := qaRefSetup(t, "DEV")
	id, ident := e.issue(t, "DEV", "doomed")
	e.issue(t, "DEV", "keeper")
	if code, b := call(t, "DELETE", e.url+"/api/issues/"+ident, e.admin, ""); code/100 != 2 {
		t.Fatalf("delete: %d %s", code, b)
	}
	before := qaUploadFiles(t, e.srv)
	for _, ref := range []string{id, ident, "dev-1"} {
		if _, code := uploadTyped(t, e.url, e.admin, ref, "x.png", "image/png", qaPNG); code != http.StatusNotFound {
			t.Errorf("upload to deleted issue %q: status %d, want 404", ref, code)
		}
	}
	if after := qaUploadFiles(t, e.srv); after != before {
		t.Errorf("refused uploads left %d files", after-before)
	}
}

func TestQAUploadByIdentifierTokenScope(t *testing.T) {
	e := qaRefSetup(t, "DEV", "OPS")
	devID, _ := e.issue(t, "DEV", "dev")
	opsID, _ := e.issue(t, "OPS", "ops")
	users, _ := e.srv.store.ListUsers()
	devTok, _, err := e.srv.store.CreateAPIToken(users[0].ID, "dev only", db.TokenScope{Projects: []string{"DEV"}})
	if err != nil {
		t.Fatal(err)
	}
	before := qaUploadFiles(t, e.srv)
	for _, ref := range []string{"OPS-1", "ops-1", " OPS-1 ", opsID} {
		if _, code := uploadTyped(t, e.url, devTok, ref, "x.png", "image/png", qaPNG); code != http.StatusForbidden {
			t.Errorf("DEV token, issue_id %q: status %d, want 403", ref, code)
		}
	}
	if after := qaUploadFiles(t, e.srv); after != before {
		t.Errorf("forbidden uploads left %d files", after-before)
	}
	for _, ref := range []string{"DEV-1", "dev-1", " Dev-1 "} {
		att, code := uploadTyped(t, e.url, devTok, ref, "x.png", "image/png", qaPNG)
		if code != http.StatusCreated {
			t.Errorf("DEV token, issue_id %q: status %d, want 201", ref, code)
			continue
		}
		if att.IssueID != devID {
			t.Errorf("DEV token, issue_id %q: issue_id %q, want %q", ref, att.IssueID, devID)
		}
		// The token that made it can read it back: it belongs to DEV now.
		if code, _ := call(t, "GET", e.url+att.URL, devTok, ""); code != http.StatusOK {
			t.Errorf("DEV token reading its upload via %q: status %d, want 200", ref, code)
		}
	}
}

func TestQAUploadByIdentifierFollowsIssue(t *testing.T) {
	e := qaRefSetup(t, "DEV", "OPS")
	_, ident := e.issue(t, "DEV", "with upload")
	if _, err := e.srv.store.CreateUserDirect("mem@velo.dev", "Mem", "mempass12", "member"); err != nil {
		t.Fatal(err)
	}
	_, body := call(t, "POST", e.url+"/api/auth/login", "", `{"email":"mem@velo.dev","password":"mempass12"}`)
	mem := sessionOf(t, body)
	users, _ := e.srv.store.ListUsers()
	var memID string
	for _, u := range users {
		if u.Email == "mem@velo.dev" {
			memID = u.ID
		}
	}
	memDev, _, err := e.srv.store.CreateAPIToken(memID, "mem dev", db.TokenScope{Projects: []string{"DEV"}})
	if err != nil {
		t.Fatal(err)
	}
	memOps, _, err := e.srv.store.CreateAPIToken(memID, "mem ops", db.TokenScope{Projects: []string{"OPS"}})
	if err != nil {
		t.Fatal(err)
	}

	att, code := uploadTyped(t, e.url, e.admin, "dev-1", "x.png", "image/png", qaPNG)
	if code != http.StatusCreated {
		t.Fatalf("upload: %d", code)
	}
	// Another member (not the uploader) sees it, as does a DEV token of theirs;
	// an OPS-only token does not.
	if code, _ := call(t, "GET", e.url+att.URL, mem, ""); code != http.StatusOK {
		t.Errorf("member session: status %d, want 200", code)
	}
	if code, _ := call(t, "GET", e.url+att.URL, memDev, ""); code != http.StatusOK {
		t.Errorf("member DEV token: status %d, want 200", code)
	}
	if code, _ := call(t, "GET", e.url+att.URL, memOps, ""); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Errorf("member OPS token: status %d, want 403 or 404", code)
	}

	// Deleting the issue deletes the upload and its file.
	if code, b := call(t, "DELETE", e.url+"/api/issues/"+ident, e.admin, ""); code/100 != 2 {
		t.Fatalf("delete issue: %d %s", code, b)
	}
	if _, err := e.srv.store.GetAttachment(att.ID); err == nil {
		t.Errorf("attachment row survives its issue's deletion")
	}
	if n := qaUploadFiles(t, e.srv); n != 0 {
		t.Errorf("%d files left in uploads/ after the issue was deleted", n)
	}
	if code, _ := call(t, "GET", e.url+att.URL, e.admin, ""); code != http.StatusNotFound {
		t.Errorf("GET after delete: %d, want 404", code)
	}
}

func TestQAUploadByIdentifierDeletedWithProject(t *testing.T) {
	e := qaRefSetup(t, "DEV")
	e.issue(t, "DEV", "one")
	att, code := uploadTyped(t, e.url, e.admin, "DEV-1", "x.png", "image/png", qaPNG)
	if code != http.StatusCreated {
		t.Fatalf("upload: %d", code)
	}
	if code, b := call(t, "DELETE", e.url+"/api/projects/DEV", e.admin, ""); code/100 != 2 {
		t.Fatalf("delete project: %d %s", code, b)
	}
	if _, err := e.srv.store.GetAttachment(att.ID); err == nil {
		t.Errorf("attachment row survives its project's deletion")
	}
	if n := qaUploadFiles(t, e.srv); n != 0 {
		t.Errorf("%d files left in uploads/", n)
	}
}

// An old upload linked by identifier, mentioned in no text, is owned: prune
// keeps it. An unlinked one of the same age is listed, which shows the check
// can see it.
func TestQAUploadByIdentifierSurvivesPrune(t *testing.T) {
	e := qaRefSetup(t, "DEV")
	e.issue(t, "DEV", "one")
	owned, code := uploadTyped(t, e.url, e.admin, " dev-1 ", "owned.png", "image/png", qaPNG)
	if code != http.StatusCreated {
		t.Fatalf("upload: %d", code)
	}
	loose, code := uploadTyped(t, e.url, e.admin, "", "loose.png", "image/png", qaPNG)
	if code != http.StatusCreated {
		t.Fatalf("upload: %d", code)
	}
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := e.srv.store.DB().Exec(`UPDATE attachments SET created_at = ?`, old); err != nil {
		t.Fatal(err)
	}
	for _, a := range []db.Attachment{owned, loose} {
		stored, err := e.srv.store.GetAttachment(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(e.srv.uploadsDir+"/"+stored.StorageName, old, old)
	}

	rep, err := e.srv.store.PruneUploads(e.srv.uploadsDir, true)
	if err != nil {
		t.Fatal(err)
	}
	ownedStored, err := e.srv.store.GetAttachment(owned.ID)
	if err != nil {
		t.Fatalf("prune removed the upload linked by identifier: %v", err)
	}
	var sawLoose bool
	for _, f := range rep.Files {
		if f.Name == ownedStored.StorageName {
			t.Errorf("prune removed %s, owned by DEV-1", f.Name)
		}
		if f.Reason == "unused" {
			sawLoose = true
		}
	}
	if !sawLoose {
		t.Errorf("prune did not list the unlinked upload; report %+v", rep.Files)
	}
	if _, err := os.Stat(e.srv.uploadsDir + "/" + ownedStored.StorageName); err != nil {
		t.Errorf("owned file gone: %v", err)
	}
}
