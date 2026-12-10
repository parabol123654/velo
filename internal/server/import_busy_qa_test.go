package server

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
)

// qaBusyEnv is a server with an admin, a member, a project DEV (DEV-1 with
// a checklist, DEV-2 unassigned), an API token, an invite and a second
// session of the admin, made before any import.
type qaBusyEnv struct {
	ts       *httptest.Server
	srv      *Server
	dbPath   string
	session  string // the admin's session, used by every probe
	session2 string // another session of the admin, logged out during the import
	token    string // a write API token of the admin
	invite   string // an unused invite code
}

func qaBusySetup(t *testing.T) *qaBusyEnv {
	t.Helper()
	ts, srv := newTestServer(t)
	e := &qaBusyEnv{ts: ts, srv: srv, dbPath: filepath.Join(filepath.Dir(srv.uploadsDir), "velo.db")}
	c, b, err := qaTxCall("POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	if err != nil || c != http.StatusCreated {
		t.Fatalf("setup: %d %s %v", c, b, err)
	}
	var s struct {
		SessionToken string `json:"session_token"`
	}
	_ = json.Unmarshal([]byte(b), &s)
	e.session = s.SessionToken
	c, b, _ = qaTxCall("POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"password123"}`)
	_ = json.Unmarshal([]byte(b), &s)
	if c != http.StatusOK || s.SessionToken == e.session {
		t.Fatalf("second login: %d %s", c, b)
	}
	e.session2 = s.SessionToken
	for _, step := range []struct{ method, path, body string }{
		{"POST", "/api/projects", `{"key":"DEV","name":"Dev"}`},
		{"POST", "/api/issues", `{"project_ref":"DEV","title":"alpha one","description":"- [ ] first item"}`},
		{"POST", "/api/issues", `{"project_ref":"DEV","title":"alpha two"}`},
	} {
		if c, b, err := qaTxCall(step.method, ts.URL+step.path, e.session, step.body); err != nil || c != http.StatusCreated {
			t.Fatalf("%s %s: %d %s %v", step.method, step.path, c, b, err)
		}
	}
	c, b, _ = qaTxCall("POST", ts.URL+"/api/tokens", e.session, `{"name":"agent"}`)
	var tok struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal([]byte(b), &tok)
	if c != http.StatusCreated || tok.Token == "" {
		t.Fatalf("token: %d %s", c, b)
	}
	e.token = tok.Token
	c, b, _ = qaTxCall("POST", ts.URL+"/api/invites", e.session, `{"role":"member"}`)
	var inv db.Invite
	_ = json.Unmarshal([]byte(b), &inv)
	if c != http.StatusCreated || inv.Code == "" {
		t.Fatalf("invite: %d %s", c, b)
	}
	e.invite = inv.Code
	return e
}

func (e *qaBusyEnv) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.srv.store.DB().QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (e *qaBusyEnv) busyTimeout(t *testing.T) int {
	t.Helper()
	return e.count(t, `PRAGMA busy_timeout`)
}

// qaBusyStartImport posts a project file with n issues and returns a
// channel that gets the answer's status once the import ends. It returns
// after the import holds the write lock, seen from a separate connection, or
// fails the test if the import ended first.
func (e *qaBusyEnv) startImport(t *testing.T, key string, n int) <-chan string {
	t.Helper()
	bundle := qaTxBundleJSON(key, n, "admin@velo.dev")
	done := make(chan string, 1)
	go func() {
		c, b, err := qaTxCall("POST", e.ts.URL+"/api/projects/import", e.session, bundle)
		if len(b) > 200 {
			b = b[:200]
		}
		done <- fmt.Sprintf("%d %v %s", c, err, b)
	}()
	probe, err := sql.Open("sqlite", "file:"+e.dbPath+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	probe.SetMaxOpenConns(1)
	for {
		select {
		case r := <-done:
			t.Fatalf("the import ended before it was seen holding the database: %s", r)
		default:
		}
		// The import holds the write lock when another connection cannot
		// take it; the gate is on when the server's busy_timeout is 0.
		_, err := probe.Exec(`BEGIN IMMEDIATE`)
		if err == nil {
			_, _ = probe.Exec(`ROLLBACK`)
			continue
		}
		if db.IsBusy(err) && e.busyTimeout(t) == 0 {
			return done
		}
	}
}

// qaBusyDo sends a request and returns status, Retry-After, body and how long it took.
func qaBusyDo(req *http.Request) (int, string, string, time.Duration, error) {
	start := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", "", time.Since(start), err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Retry-After"), string(b), time.Since(start), nil
}

func qaBusyReq(method, url, bearer, cookie, body string) *http.Request {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, url, rd)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookie})
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

// Over real HTTP with a 5,000-issue project file: while the import runs,
// every read (health, the web session, lists, search, an issue, SSE) answers
// within a second, and every kind of write is a 503 with Retry-After that
// writes nothing. Afterwards the import is complete and busy_timeout is 5000.
func TestQAImportBusyHTTPReadsAndWrites(t *testing.T) {
	if testing.Short() {
		t.Skip("imports 5,000 issues")
	}
	e := qaBusySetup(t)
	u := e.ts.URL
	uploadsBefore, _ := os.ReadDir(e.srv.uploadsDir)
	sessionsBefore := e.count(t, `SELECT COUNT(*) FROM sessions`)
	tokenUsedBefore := e.count(t, `SELECT COUNT(*) FROM api_tokens WHERE last_used_at IS NOT NULL`)

	done := e.startImport(t, "BIG", qaBusyIssues(5000))

	slow := func(what string, d time.Duration) {
		if d > time.Second {
			t.Errorf("%s took %v during the import, want under 1s", what, d)
		}
	}
	// Reads.
	for _, r := range []struct {
		what string
		req  *http.Request
	}{
		{"health", qaBusyReq("GET", u+"/api/health", "", "", "")},
		{"auth status, web session cookie", qaBusyReq("GET", u+"/api/auth/status", "", e.session, "")},
		{"projects, API token", qaBusyReq("GET", u+"/api/projects", e.token, "", "")},
		{"issues, session", qaBusyReq("GET", u+"/api/issues?project=DEV", e.session, "", "")},
		{"issue detail", qaBusyReq("GET", u+"/api/issues/DEV-1?detail=1", e.session, "", "")},
		{"search", qaBusyReq("GET", u+"/api/search?q=alpha", e.token, "", "")},
		{"notifications", qaBusyReq("GET", u+"/api/notifications", e.session, "", "")},
		{"tokens", qaBusyReq("GET", u+"/api/tokens", e.session, "", "")},
	} {
		c, _, b, d, err := qaBusyDo(r.req)
		if err != nil || c != http.StatusOK {
			t.Errorf("%s during the import: %d %v %.200s", r.what, c, err, b)
		}
		slow(r.what, d)
	}
	// SSE: the stream opens (headers come) within a second.
	{
		req := qaBusyReq("GET", u+"/api/events", e.token, "", "")
		start := time.Now()
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Errorf("SSE during the import: %v %v", resp, err)
		} else {
			resp.Body.Close()
		}
		slow("SSE connect", time.Since(start))
	}

	// Writes: each a 503 with Retry-After.
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("issue_id", "DEV-1")
	fw, _ := mw.CreateFormFile("file", "note.txt")
	_, _ = fw.Write([]byte("hello"))
	_ = mw.Close()
	upload := qaBusyReq("POST", u+"/api/attachments", e.session, "", "")
	upload.Body = io.NopCloser(bytes.NewReader(mp.Bytes()))
	upload.ContentLength = int64(mp.Len())
	upload.Header.Set("Content-Type", mw.FormDataContentType())
	for _, r := range []struct {
		what string
		req  *http.Request
	}{
		{"comment", qaBusyReq("POST", u+"/api/issues/DEV-1/comments", e.session, "", `{"body":"during"}`)},
		{"link", qaBusyReq("POST", u+"/api/issues/DEV-1/links", e.session, "", `{"kind":"blocks","target":"DEV-2"}`)},
		{"attachment", upload},
		{"checklist", qaBusyReq("POST", u+"/api/issues/DEV-1/checklist", e.session, "", `{"index":0,"checked":true}`)},
		{"claim", qaBusyReq("POST", u+"/api/issues/DEV-2/claim", e.token, "", "")},
		{"edit", qaBusyReq("PATCH", u+"/api/issues/DEV-1", e.token, "", `{"title":"changed"}`)},
		{"new issue", qaBusyReq("POST", u+"/api/issues", e.token, "", `{"project_ref":"DEV","title":"during"}`)},
		{"filter", qaBusyReq("POST", u+"/api/filters", e.session, "", `{"name":"mine","query":"assignee:me"}`)},
		{"token create", qaBusyReq("POST", u+"/api/tokens", e.session, "", `{"name":"during"}`)},
		{"login", qaBusyReq("POST", u+"/api/auth/login", "", "", `{"email":"admin@velo.dev","password":"password123"}`)},
		{"invite accept", qaBusyReq("POST", u+"/api/auth/accept-invite", "", "", fmt.Sprintf(`{"code":%q,"email":"new@velo.dev","name":"New","password":"password123"}`, e.invite))},
	} {
		c, ra, b, d, err := qaBusyDo(r.req)
		if err != nil || c != http.StatusServiceUnavailable || ra == "" || !strings.Contains(b, "import") {
			t.Errorf("%s during the import: %d Retry-After=%q %v %.200s, want a 503 with Retry-After", r.what, c, ra, err, b)
		}
		slow(r.what, d)
	}
	// Logout: either refused, so the client knows, or done.
	logoutStatus, _, logoutBody, _, _ := qaBusyDo(qaBusyReq("POST", u+"/api/auth/logout", "", e.session2, ""))

	select {
	case r := <-done:
		t.Fatalf("the import ended before the probes did, so they prove nothing: %s", r)
	default:
	}
	if r := <-done; !strings.HasPrefix(r, "201 ") {
		t.Fatalf("import: %s", r)
	}
	if got := e.busyTimeout(t); got != 5000 {
		t.Errorf("busy_timeout after the import = %d, want 5000", got)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM issues i JOIN projects p ON p.id = i.project_id WHERE p.key = 'BIG'`); n != qaBusyIssues(5000) {
		t.Errorf("BIG has %d issues, want %d", n, qaBusyIssues(5000))
	}

	// Nothing the refused writes asked for was written.
	for _, c := range []struct {
		what  string
		query string
		want  int
	}{
		{"comments on DEV", `SELECT COUNT(*) FROM comments c JOIN issues i ON i.id = c.issue_id WHERE i.identifier LIKE 'DEV-%'`, 0},
		{"links in DEV", `SELECT COUNT(*) FROM issue_links l JOIN issues i ON i.id = l.source_id WHERE i.identifier LIKE 'DEV-%'`, 0},
		{"attachments", `SELECT COUNT(*) FROM attachments`, 0},
		{"checked items", `SELECT COUNT(*) FROM issues WHERE identifier = 'DEV-1' AND description LIKE '%[x]%'`, 0},
		{"DEV-2 assigned", `SELECT COUNT(*) FROM issues WHERE identifier = 'DEV-2' AND assignee_id IS NOT NULL`, 0},
		{"DEV-1 renamed", `SELECT COUNT(*) FROM issues WHERE identifier = 'DEV-1' AND title = 'changed'`, 0},
		{"issues in DEV", `SELECT COUNT(*) FROM issues WHERE identifier LIKE 'DEV-%'`, 2},
		{"filters", `SELECT COUNT(*) FROM saved_filters`, 0},
		{"tokens", `SELECT COUNT(*) FROM api_tokens`, 1},
		{"users", `SELECT COUNT(*) FROM users`, 1},
		{"used invites", `SELECT COUNT(*) FROM invites WHERE used_by IS NOT NULL`, 0},
		{"tokens touched", `SELECT COUNT(*) FROM api_tokens WHERE last_used_at IS NOT NULL`, tokenUsedBefore},
	} {
		if got := e.count(t, c.query); got != c.want {
			t.Errorf("%s after refused writes = %d, want %d", c.what, got, c.want)
		}
	}
	if after, _ := os.ReadDir(e.srv.uploadsDir); len(after) != len(uploadsBefore) {
		t.Errorf("uploads dir has %d entries after a refused upload, had %d", len(after), len(uploadsBefore))
	}
	// The logout during the import either said it failed, or the session
	// is gone: a 200 that leaves the session valid is a silent failure.
	sessionLive := e.count(t, `SELECT COUNT(*) FROM sessions`) == sessionsBefore
	if logoutStatus == http.StatusOK && sessionLive {
		c, _, _ := qaTxCall("GET", u+"/api/projects", e.session2, "")
		t.Errorf("logout during the import answered 200 %s, but the session still works afterwards (GET /api/projects with it: %d)", logoutBody, c)
	}

	// After the import, writes work again.
	if c, b, _ := qaTxCall("POST", u+"/api/issues/DEV-1/comments", e.session, `{"body":"after"}`); c != http.StatusCreated {
		t.Errorf("comment after the import: %d %s", c, b)
	}
}

// Sixteen clients writing during an import (agents, say, each sending its
// write again on a 503) share the server's only main connection with the
// reads; a refused write must not hold it, so the health check and reads
// still answer within a second (gap 34's "Done when").
func TestQAImportBusyReadsBehindWrites(t *testing.T) {
	if testing.Short() {
		t.Skip("imports 5,000 issues")
	}
	e := qaBusySetup(t)
	done := e.startImport(t, "BIG", qaBusyIssues(5000))

	const writers = 16
	stop := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[int]int{}
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				c, _, _ := qaTxCall("POST", e.ts.URL+"/api/issues/DEV-1/comments", e.session, fmt.Sprintf(`{"body":"w%d"}`, i))
				mu.Lock()
				codes[c]++
				mu.Unlock()
			}
		}()
	}
	var worst time.Duration
	var took []time.Duration
	finished := ""
	for range 10 {
		_, _, _, d, err := qaBusyDo(qaBusyReq("GET", e.ts.URL+"/api/health", "", "", ""))
		if err != nil {
			t.Fatal(err)
		}
		select {
		case finished = <-done:
		default:
		}
		if finished != "" {
			break // this read may have waited for the end of the import
		}
		took = append(took, d)
		worst = max(worst, d)
	}
	close(stop)
	wg.Wait()
	if finished == "" {
		finished = <-done
	}
	if len(took) == 0 {
		t.Fatalf("the import ended before a read did, so it proves nothing: %s", finished)
	}
	t.Logf("reads that ended during the import: %v", took)
	t.Logf("slowest read beside %d writers: %v; write answers %v", writers, worst, codes)
	for c, n := range codes {
		if c != http.StatusServiceUnavailable {
			t.Errorf("%d writes during the import answered %d, want 503", n, c)
		}
	}
	if worst > time.Second {
		t.Errorf("a read took %v beside %d writers during the import, want under 1s", worst, writers)
	}
}

// The CLI / MCP client against a real server: a write sent during an import
// gets a 503, is sent again, and succeeds once the import ends; it is
// written once.
func TestQAImportBusyClientRetriesAgainstServer(t *testing.T) {
	if testing.Short() {
		t.Skip("imports 3,000 issues and waits for the client's retry")
	}
	e := qaBusySetup(t)
	done := e.startImport(t, "BIG", qaBusyIssues(3000))
	cl := client.New(e.ts.URL, e.token)
	iss, err := cl.CreateIssue(db.CreateIssueInput{ProjectRef: "DEV", Title: "from the cli"})
	select {
	case r := <-done:
		if !strings.HasPrefix(r, "201 ") {
			t.Errorf("import: %s", r)
		}
	default:
		// The import outlasted four tries (three waits of 5 s), as a slow
		// build (-race) makes it: the documented answer is the 503, and
		// nothing written.
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusServiceUnavailable {
			t.Errorf("client create that outlasted the retries: %v, want the 503", err)
		}
		<-done
		if n := e.count(t, `SELECT COUNT(*) FROM issues WHERE title = 'from the cli'`); n != 0 {
			t.Errorf("a create refused four times wrote %d issues", n)
		}
		t.Skip("the import outlasted the client's retries; the 503 was checked")
	}
	if err != nil {
		t.Fatalf("client create during the import: %v", err)
	}
	if iss.Identifier != "DEV-3" {
		t.Errorf("created %s, want DEV-3", iss.Identifier)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM issues WHERE title = 'from the cli'`); n != 1 {
		t.Errorf("the retried create wrote %d issues, want 1", n)
	}
}

// qaBusyIssues sizes an import so it runs for seconds: under -race, a
// tenth, or three such imports would take most of make race's 30 minutes.
func qaBusyIssues(n int) int {
	if raceEnabled {
		return n / 10
	}
	return n
}
