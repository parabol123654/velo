package server

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/mcp"
)

// These tests swap the global logger, so none of them may run in parallel.

const qaGeneric500 = `{"error":"internal server error"}`

// qaCaptureLog sends the global logger to a buffer for the rest of the test.
func qaCaptureLog(t *testing.T) *qaLogBuf {
	t.Helper()
	b := &qaLogBuf{}
	prev := log.Writer()
	log.SetOutput(b)
	t.Cleanup(func() { log.SetOutput(prev) })
	return b
}

type qaLogBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *qaLogBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *qaLogBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// qaCheck500 fails unless the response is exactly the generic 500 body.
func qaCheck500(t *testing.T, what string, code int, body string, leaks ...string) {
	t.Helper()
	if code != http.StatusInternalServerError {
		t.Errorf("%s: status %d (%s), want 500", what, code, body)
		return
	}
	if strings.TrimSpace(body) != qaGeneric500 {
		t.Errorf("%s: 500 body = %s, want %s", what, body, qaGeneric500)
	}
	for _, l := range leaks {
		if strings.Contains(strings.ToLower(body), strings.ToLower(l)) {
			t.Errorf("%s: body leaks %q: %s", what, l, body)
		}
	}
}

// qaSetup makes an admin, a full write token and project DEV with issue DEV-1.
func qaSetup(t *testing.T) (*httptest.Server, *Server, string, string) {
	t.Helper()
	ts, srv := newTestServer(t)
	c, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	if c != http.StatusCreated {
		t.Fatalf("setup: %d %s", c, body)
	}
	session := sessionOf(t, body)
	c, body = call(t, "POST", ts.URL+"/api/tokens", session, `{"name":"qa"}`)
	if c != http.StatusCreated {
		t.Fatalf("token: %d %s", c, body)
	}
	var tok struct{ Token string }
	_ = json.Unmarshal([]byte(body), &tok)
	if c, b := call(t, "POST", ts.URL+"/api/projects", tok.Token, `{"key":"DEV","name":"Dev"}`); c != http.StatusCreated {
		t.Fatalf("project: %d %s", c, b)
	}
	if c, b := call(t, "POST", ts.URL+"/api/issues", tok.Token, `{"project_ref":"DEV","title":"one"}`); c != http.StatusCreated {
		t.Fatalf("issue: %d %s", c, b)
	}
	return ts, srv, session, tok.Token
}

// A closed store makes an unauthenticated endpoint fail inside database/sql.
func TestQAInternalErrorClosedStore(t *testing.T) {
	logged := qaCaptureLog(t)
	ts, srv := newTestServer(t)
	if err := srv.store.Close(); err != nil {
		t.Fatal(err)
	}
	c, b := call(t, "GET", ts.URL+"/api/auth/status", "", "")
	qaCheck500(t, "auth/status on closed store", c, b, "sql", "closed")
	c, b = call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"a@velo.dev","name":"A","password":"password123"}`)
	qaCheck500(t, "setup on closed store", c, b, "sql", "closed")
	if !strings.Contains(logged.String(), "database is closed") {
		t.Errorf("detail not logged: %q", logged.String())
	}
	// A login against a closed store must not leak either, whatever its status.
	c, b = call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"a@velo.dev","password":"password123"}`)
	if strings.Contains(b, "sql") || strings.Contains(b, "closed") {
		t.Errorf("login on closed store leaks: %d %s", c, b)
	}
}

// A table that is gone makes many authenticated endpoints fail with a SQLite
// message ("no such table: issues"); none of it may reach the client.
func TestQAInternalErrorBrokenTableSweep(t *testing.T) {
	logged := qaCaptureLog(t)
	ts, srv, _, tok := qaSetup(t)
	if _, err := srv.store.DB().Exec(`ALTER TABLE issues RENAME TO qa_gone_issues`); err != nil {
		t.Fatal(err)
	}
	reqs := []struct{ method, path, body string }{
		{"GET", "/api/issues", ""},
		{"GET", "/api/issues?project=DEV", ""},
		{"GET", "/api/issues/DEV-1", ""},
		{"GET", "/api/issues/DEV-1/comments", ""},
		{"GET", "/api/issues/next", ""},
		{"GET", "/api/search?q=one", ""},
		{"GET", "/api/projects", ""},
		{"GET", "/api/projects/DEV", ""},
		{"GET", "/api/projects/DEV/export", ""},
		{"GET", "/api/projects/DEV/export?format=markdown", ""},
		{"POST", "/api/issues", `{"project_ref":"DEV","title":"two"}`},
		{"PATCH", "/api/issues/DEV-1", `{"title":"x"}`},
		{"POST", "/api/issues/DEV-1/comments", `{"body":"hi"}`},
		{"POST", "/api/issues/DEV-1/claim", ``},
		{"DELETE", "/api/issues/DEV-1", ""},
	}
	saw500 := 0
	for _, r := range reqs {
		c, b := call(t, r.method, ts.URL+r.path, tok, r.body)
		for _, leak := range []string{"no such table", "qa_gone", "sqlite", "SQL logic"} {
			if strings.Contains(b, leak) {
				t.Errorf("%s %s: %d body leaks %q: %s", r.method, r.path, c, leak, b)
			}
		}
		if c == http.StatusInternalServerError {
			saw500++
			qaCheck500(t, r.method+" "+r.path, c, b)
		}
	}
	if saw500 == 0 {
		t.Fatal("no request produced a 500; the sweep tested nothing")
	}
	if !strings.Contains(logged.String(), "no such table") {
		t.Errorf("detail not logged: %q", logged.String())
	}
}

// A webhook body that is correctly signed but not JSON fails in json.Unmarshal.
func TestQAInternalErrorWebhookNotJSON(t *testing.T) {
	logged := qaCaptureLog(t)
	ts, srv := newTestServer(t)
	const secret = "s3cret"
	srv.GitHubWebhookSecret = secret
	for _, event := range []string{"push", "pull_request"} {
		body := "this is {not json"
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(body))
		req, _ := http.NewRequest("POST", ts.URL+"/api/webhooks/github", strings.NewReader(body))
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if strings.Contains(string(b), "invalid character") {
			t.Errorf("%s: body leaks the JSON decoder error: %s", event, b)
		}
		if res.StatusCode == http.StatusInternalServerError {
			qaCheck500(t, event, res.StatusCode, string(b))
		}
	}
	if !strings.Contains(logged.String(), "invalid character") {
		t.Errorf("detail not logged: %q", logged.String())
	}
}

// A password over 72 bytes is refused by bcrypt (a separate Known gap: it
// should be a 400). Whatever the status, no body may name bcrypt.
func TestQAInternalErrorLongPasswordNoBcryptLeak(t *testing.T) {
	logged := qaCaptureLog(t)
	long := strings.Repeat("p", 73)
	ts, srv := newTestServer(t)

	check := func(what string, c int, b string) {
		t.Helper()
		if strings.Contains(strings.ToLower(b), "bcrypt") || strings.Contains(b, "72 bytes") {
			t.Errorf("%s: %d body leaks bcrypt: %s", what, c, b)
		}
		if c == http.StatusInternalServerError {
			qaCheck500(t, what, c, b)
		}
		if c < 400 {
			t.Errorf("%s: a 73-byte password was accepted: %d %s", what, c, b)
		}
	}
	c, b := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"`+long+`"}`)
	check("setup", c, b)

	c, b = call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	if c != http.StatusCreated {
		t.Fatalf("setup: %d %s", c, b)
	}
	admin := sessionOf(t, b)
	c, b = call(t, "POST", ts.URL+"/api/users", admin, `{"email":"m@velo.dev","name":"M","password":"`+long+`","role":"member"}`)
	check("create user", c, b)
	c, b = call(t, "POST", ts.URL+"/api/auth/password", admin, `{"current_password":"password123","new_password":"`+long+`"}`)
	check("change password", c, b)
	m, err := srv.store.CreateUserDirect("m2@velo.dev", "M2", "password123", "member")
	if err != nil {
		t.Fatal(err)
	}
	c, b = call(t, "POST", ts.URL+"/api/users/"+m.ID+"/password", admin, `{"password":"`+long+`"}`)
	check("admin reset", c, b)
	_ = logged
}

// Wrapped sentinels keep their status and message, however deep the wrap.
func TestQAWriteErrWrappedSentinels(t *testing.T) {
	logged := qaCaptureLog(t)
	cases := []struct {
		sentinel error
		status   int
	}{
		{db.ErrValidation, 400},
		{db.ErrUnauthorized, 401},
		{db.ErrForbidden, 403},
		{db.ErrNotFound, 404},
		{db.ErrConflict, 409},
	}
	for _, tc := range cases {
		inner := fmt.Errorf("%w: thing QA-7 is odd", tc.sentinel)
		for _, err := range []error{
			tc.sentinel,
			inner,
			fmt.Errorf("outer: %w", inner),
			fmt.Errorf("a: %w", fmt.Errorf("b: %w", inner)),
			errors.Join(errors.New("plain"), inner),
		} {
			rec := httptest.NewRecorder()
			writeErr(rec, err)
			if rec.Code != tc.status {
				t.Errorf("%q: status %d, want %d", err, rec.Code, tc.status)
			}
			var v struct{ Error string }
			if e := json.Unmarshal(rec.Body.Bytes(), &v); e != nil || v.Error != err.Error() {
				t.Errorf("%q: body %s, want its message", err, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				t.Errorf("%q: content type %q", err, ct)
			}
		}
	}
	if logged.String() != "" {
		t.Errorf("4xx errors were logged as internal: %q", logged.String())
	}
}

// Errors that only look like sentinels, or wrap them with %v, are internal.
func TestQAWriteErrNonSentinels(t *testing.T) {
	logged := qaCaptureLog(t)
	for _, err := range []error{
		errors.New(db.ErrNotFound.Error()),                                 // same text, other value
		fmt.Errorf("%v: secret-1", db.ErrValidation),                       // %v drops the chain
		errors.Join(errors.New("secret-2"), errors.New("secret-3")),        // no sentinel
		fmt.Errorf("ctx: %w", errors.Join(nil, errors.New("secret-4"))),    // join skipping nil
		fmt.Errorf("x: %w", fmt.Errorf("y: %w", errors.New("secret-5\n"))), // newline in text
	} {
		rec := httptest.NewRecorder()
		writeErr(rec, err)
		qaCheck500(t, fmt.Sprintf("%q", err), rec.Code, rec.Body.String(), "secret", "not found", "invalid input")
	}
	for _, s := range []string{"secret-1", "secret-2", "secret-3", "secret-4", "secret-5"} {
		if !strings.Contains(logged.String(), s) {
			t.Errorf("%s not logged: %q", s, logged.String())
		}
	}
}

// writeErr(nil) is a programming error; it must not panic or leak "<nil>".
// On main it panics in err.Error().
func TestQAWriteErrNil(t *testing.T) {
	qaCaptureLog(t)
	rec := httptest.NewRecorder()
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("writeErr(nil) panicked: %v", r)
			}
		}()
		writeErr(rec, nil)
	}()
	qaCheck500(t, "nil", rec.Code, rec.Body.String(), "nil")
}

// Many concurrent 500s: each body stays generic and every detail is logged.
func TestQAInternalErrorConcurrent(t *testing.T) {
	logged := qaCaptureLog(t)
	ts, srv := newTestServer(t)
	_ = srv.store.Close()
	var wg sync.WaitGroup
	errs := make(chan string, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := http.Get(ts.URL + "/api/auth/status")
			if err != nil {
				errs <- err.Error()
				return
			}
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			if res.StatusCode != 500 || strings.TrimSpace(string(b)) != qaGeneric500 {
				errs <- fmt.Sprintf("%d %s", res.StatusCode, b)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	if n := strings.Count(logged.String(), "database is closed"); n != 32 {
		t.Errorf("logged %d details, want 32", n)
	}
}

// The Go client, used by the CLI and MCP, shows "API 500: internal server error".
func TestQAInternalErrorClientAndMCP(t *testing.T) {
	logged := qaCaptureLog(t)
	ts, srv, _, tok := qaSetup(t)
	if _, err := srv.store.DB().Exec(`ALTER TABLE issues RENAME TO qa_gone_issues`); err != nil {
		t.Fatal(err)
	}
	api := client.New(ts.URL, tok)
	_, err := api.GetIssueDetail("DEV-1")
	if err == nil || err.Error() != "API 500: internal server error" {
		t.Errorf("client error = %v, want API 500: internal server error", err)
	}

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_issue","arguments":{"ref":"DEV-1"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_issues","arguments":{"project":"DEV"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"search_issues","arguments":{"query":"one"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_issue","arguments":{}}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := mcp.ServeStdio(strings.NewReader(in), &out, api); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "no such table") || strings.Contains(out.String(), "qa_gone") {
		t.Errorf("MCP output leaks the database error: %s", out.String())
	}
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	got := map[int]string{}
	for sc.Scan() {
		var r struct {
			ID     int `json:"id"`
			Result struct {
				Content []struct{ Text string }
				IsError bool `json:"isError"`
			}
		}
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatalf("bad line %s", sc.Text())
		}
		if r.Result.IsError && len(r.Result.Content) > 0 {
			got[r.ID] = r.Result.Content[0].Text
		}
	}
	for _, id := range []int{2, 3, 4} {
		if !strings.Contains(got[id], "API 500: internal server error") {
			t.Errorf("tool call %d: %q, want API 500: internal server error", id, got[id])
		}
	}
	if got[5] == "" || strings.Contains(got[5], "internal server error") {
		t.Errorf("invalid input should be a tool error that is not a 500: %q", got[5])
	}
	if !strings.Contains(logged.String(), "no such table") {
		t.Errorf("detail not logged: %q", logged.String())
	}
}

// When a JSON import fails after the project is made and removing the
// half-imported project fails too, the answer is still a 400, and its
// message must not carry the database error from the cleanup.
func TestQAImportCleanupFailureDoesNotLeakIn4xx(t *testing.T) {
	logged := qaCaptureLog(t)
	ts, srv, session, _ := qaSetup(t)
	if _, err := srv.store.DB().Exec(`CREATE TRIGGER qa_no_delete BEFORE DELETE ON projects
		BEGIN SELECT RAISE(ABORT, 'qa-secret-db-detail'); END`); err != nil {
		t.Fatal(err)
	}
	c, b := call(t, "POST", ts.URL+"/api/projects/import", session, `{"project":{"key":"IMP","name":"Imported"},"issues":[
		{"identifier":"OLD-1","title":"a","parent_identifier":"OLD-2"},
		{"identifier":"OLD-2","title":"b","parent_identifier":"OLD-1"}]}`)
	if c < 400 {
		t.Fatalf("parent loop import: %d %s", c, b)
	}
	if strings.Contains(b, "qa-secret-db-detail") {
		t.Errorf("a %d body carries the database error from the cleanup: %s", c, b)
	}
	_ = logged
}
