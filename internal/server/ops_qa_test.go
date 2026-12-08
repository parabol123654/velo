package server

import (
	"bufio"
	"bytes"
	"context"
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

	"github.com/parabol123654/velo/internal/db"
)

// QA for Known gap 29 (operations): logging of refused requests and failed
// logins, the health check, and the status recorder.

// qaRawLogLines fails when the log holds a raw control character or a Unicode
// line separator, any of which a log viewer could show as a new line.
func qaOpsNoRawBreaks(t *testing.T, out string) {
	t.Helper()
	for _, bad := range []string{"\r", "\x1b", "\u2028", "\u2029", "\u0085", "\x00", "\x0b", "\x0c"} {
		if strings.Contains(out, bad) {
			t.Errorf("log holds raw %q: %q", bad, out)
		}
	}
}

// qaLines returns the non-empty log lines.
func qaOpsLines(out string) []string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

func qaOpsSetup(t *testing.T) (*httptest.Server, *Server, string) {
	t.Helper()
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	return ts, srv, sessionOf(t, body)
}

// No secret reaches the log: not the password, not a Bearer token (valid or
// not), not a session cookie, not a query string, on any refused request.
func TestQAOpsSecretsNeverLogged(t *testing.T) {
	ts, srv, admin := qaOpsSetup(t)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	if _, err := srv.store.CreateUserDirect("dev@velo.dev", "Dev", "devpass12", "member"); err != nil {
		t.Fatal(err)
	}
	_, body := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"dev@velo.dev","password":"devpass12"}`)
	member := sessionOf(t, body)
	users, _ := srv.store.ListUsers()
	reader, _, err := srv.store.CreateAPIToken(users[0].ID, "reader", db.TokenScope{Access: "read"})
	if err != nil {
		t.Fatal(err)
	}

	logs := captureLog(t)
	send := func(method, path, bearer, cookie, body string) int {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookie})
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		return resp.StatusCode
	}
	const pw = "Sup3r-Secret-Passw0rd"
	steps := []struct {
		method, path, bearer, cookie, body string
		want                               int
	}{
		{"POST", "/api/auth/login", "", "", `{"email":"admin@velo.dev","password":"` + pw + `"}`, 401},
		{"GET", "/api/issues?q=QUERYSECRET&token=velo_querytoken", "velo_bogus_TOKENSECRET", "", "", 401},
		{"GET", "/api/events?access_token=velo_qs_EVENTSECRET", "", "", "", 401},
		{"POST", "/api/issues?q=WRITESECRET", reader, "", `{"project_ref":"DEV","title":"x"}`, 403},
		{"POST", "/api/users", "", member, `{"email":"x@velo.dev","name":"X","password":"` + pw + `"}`, 403},
		{"GET", "/api/webhooks?secret=HOOKSECRET", "", member, "", 403},
		{"GET", "/api/projects", "", "not-a-session-COOKIESECRET", "", 401},
		{"POST", "/api/auth/password", reader, "", `{"current_password":"` + pw + `","new_password":"` + pw + `"}`, 403},
	}
	for _, s := range steps {
		if c := send(s.method, s.path, s.bearer, s.cookie, s.body); c != s.want {
			t.Errorf("%s %s: %d, want %d", s.method, s.path, c, s.want)
		}
	}
	out := logs.String()
	for _, secret := range []string{pw, "QUERYSECRET", "velo_querytoken", "TOKENSECRET", "EVENTSECRET", "WRITESECRET",
		"HOOKSECRET", "COOKIESECRET", reader, member, admin, "Bearer", "token="} {
		if strings.Contains(out, secret) {
			t.Errorf("log holds secret %q:\n%s", secret, out)
		}
	}
	if n := strings.Count(out, "refused:"); n != len(steps) {
		t.Errorf("%d refused lines, want %d:\n%s", n, len(steps), out)
	}
}

// A path cannot break the log with CR, LF, ESC or a Unicode line separator.
func TestQAOpsPathInjection(t *testing.T) {
	ts, _ := newTestServer(t)
	logs := captureLog(t)
	paths := []string{
		"/api/issues/A%0D%0Arefused:%20403%20GET%20%22%2Fx%22%20from%201.1.1.1",
		"/api/issues/B%0Aforged",
		"/api/issues/C%E2%80%A8forged",   // U+2028
		"/api/issues/D%E2%80%A9forged",   // U+2029
		"/api/issues/E%C2%85forged",      // U+0085 NEL
		"/api/issues/F%1B%5B2Jforged",    // ESC [2J
		"/api/issues/G%00forged",         // NUL
		"/api/issues/H%FF%FEforged",      // invalid UTF-8
		"/api/issues/I%22%20from%20x%22", // a quote inside the path
	}
	for _, p := range paths {
		if c, _ := call(t, "GET", ts.URL+p, "velo_nope", ""); c != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", p, c)
		}
	}
	out := logs.String()
	qaOpsNoRawBreaks(t, out)
	lines := qaOpsLines(out)
	if len(lines) != len(paths) {
		t.Fatalf("%d log lines for %d requests:\n%s", len(lines), len(paths), out)
	}
	for _, l := range lines {
		if !strings.Contains(l, "refused: 401 GET \"/api/issues/") || !strings.HasSuffix(l, " from 127.0.0.1") {
			t.Errorf("unexpected line %q", l)
		}
	}
}

// An email cannot break the log either, and a cut email stays bounded.
func TestQAOpsEmailInjection(t *testing.T) {
	ts, _, _ := qaOpsSetup(t)
	logs := captureLog(t)
	emails := []string{
		`a\r\nlogin failed for \"admin@velo.dev\" from 6.6.6.6`,
		`b\u2028forged`,
		`c\u2029forged`,
		`d\u0085forged`,
		`e\u001b[2Jforged`,
		`f\u0000forged`,
		strings.Repeat("é", 200) + "@x.dev", // cut in the middle of a rune at 254 bytes
	}
	for _, e := range emails {
		if c, b := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"`+e+`","password":"nope-nope"}`); c != http.StatusUnauthorized && c != http.StatusTooManyRequests {
			t.Fatalf("login %q: %d %s", e, c, b)
		}
	}
	out := logs.String()
	qaOpsNoRawBreaks(t, out)
	for _, l := range qaOpsLines(out) {
		if !strings.HasPrefix(qaOpsTrimPrefix(l), "login failed for \"") && !strings.HasPrefix(qaOpsTrimPrefix(l), "refused: ") {
			t.Errorf("unexpected line %q", l)
		}
		if len(l) > 1200 {
			t.Errorf("line of %d bytes", len(l))
		}
	}
}

// qaOpsTrimPrefix drops the standard logger's date and time.
func qaOpsTrimPrefix(l string) string {
	if i := strings.Index(l, "login failed"); i >= 0 {
		return l[i:]
	}
	if i := strings.Index(l, "refused:"); i >= 0 {
		return l[i:]
	}
	return l
}

// With --trust-proxy the client comes from X-Forwarded-For: a header that is
// not an address cannot write into the log.
func TestQAOpsForwardedForInjection(t *testing.T) {
	_, srv, _ := qaOpsSetup(t)
	srv.TrustProxy = true
	logs := captureLog(t)
	for _, xff := range []string{
		"1.2.3.4\nrefused: 401 GET \"/forged\" from 9.9.9.9",
		"1.2.3.4\r\nforged",
		"evil\u2028forged",
		"\x1b[2Jforged",
		"10.0.0.1, evil\nforged",
		strings.Repeat("9", 100000),
	} {
		req := httptest.NewRequest("GET", "/api/projects", nil)
		req.RemoteAddr = "192.0.2.7:5555"
		req.Header.Set("X-Forwarded-For", xff)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status %d, want 401", rec.Code)
		}
		req = httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"email":"admin@velo.dev","password":"wrong-one"}`))
		req.RemoteAddr = "192.0.2.7:5555"
		req.Header.Set("X-Forwarded-For", xff)
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
	}
	out := logs.String()
	qaOpsNoRawBreaks(t, out)
	if strings.Contains(out, "forged") || strings.Contains(out, "9999999999") {
		t.Errorf("X-Forwarded-For reached the log:\n%.2000s", out)
	}
	for _, l := range qaOpsLines(out) {
		if !strings.HasSuffix(l, " from 192.0.2.7") {
			t.Errorf("client is not the peer: %q", l)
		}
	}
	// A real forwarded address is used.
	logs2 := captureLog(t)
	req := httptest.NewRequest("GET", "/api/projects", nil)
	req.RemoteAddr = "192.0.2.7:5555"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")
	srv.ServeHTTP(httptest.NewRecorder(), req)
	if !strings.Contains(logs2.String(), "from 203.0.113.9") {
		t.Errorf("forwarded client not logged: %q", logs2.String())
	}
}

// A path cannot make one request write a megabyte to the log; the email is
// capped at 254 bytes for the same reason.
func TestQAOpsRefusedPathLogIsBounded(t *testing.T) {
	ts, _ := newTestServer(t)
	logs := captureLog(t)
	if c, _ := call(t, "GET", ts.URL+"/api/issues/"+strings.Repeat("a", 500_000), "velo_nope", ""); c != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", c)
	}
	out := logs.String()
	if !strings.Contains(out, "refused: 401") {
		t.Fatalf("not logged: %.200q", out)
	}
	if len(out) > 4096 {
		t.Errorf("one refused request wrote %d bytes to the log", len(out))
	}
}

// The login throttle's 429 is logged as refused.
func TestQAOps429IsLogged(t *testing.T) {
	ts, _, _ := qaOpsSetup(t)
	logs := captureLog(t)
	got429 := false
	for i := 0; i < 8; i++ {
		c, _ := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"wrong-pass"}`)
		if c == http.StatusTooManyRequests {
			got429 = true
			break
		}
	}
	if !got429 {
		t.Fatal("never throttled")
	}
	out := logs.String()
	if !strings.Contains(out, `refused: 429 POST "/api/auth/login" from 127.0.0.1`) {
		t.Errorf("429 not logged:\n%s", out)
	}
	if n := strings.Count(out, "login failed"); n != 5 {
		t.Errorf("%d failed logins logged, want 5 (the throttled one checks no password):\n%s", n, out)
	}
	// Setup and invite are throttled through throttledByIP: logged too.
	logs = captureLog(t)
	if c, _ := call(t, "POST", ts.URL+"/api/auth/accept-invite", "", `{"code":"nope","name":"X","password":"password123"}`); c != http.StatusTooManyRequests {
		t.Fatalf("accept-invite while locked out: %d", c)
	}
	if !strings.Contains(logs.String(), `refused: 429 POST "/api/auth/accept-invite"`) {
		t.Errorf("throttled invite not logged: %q", logs.String())
	}
}

// The cross-origin 403 is logged.
func TestQAOpsCrossOrigin403IsLogged(t *testing.T) {
	ts, _, admin := qaOpsSetup(t)
	logs := captureLog(t)
	req, _ := http.NewRequest("POST", ts.URL+"/api/projects?q=XOSECRET", strings.NewReader(`{"key":"EVIL","name":"Evil"}`))
	req.Header.Set("Origin", "https://evil.example")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: admin})
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin: %d", resp.StatusCode)
	}
	out := logs.String()
	if !strings.Contains(out, `refused: 403 POST "/api/projects" from 127.0.0.1`) {
		t.Errorf("cross-origin 403 not logged: %q", out)
	}
	if strings.Contains(out, admin) || strings.Contains(out, "XOSECRET") || strings.Contains(out, "evil.example") {
		t.Errorf("log holds request details: %q", out)
	}
}

// Statuses other than 401, 403 and 429 are not logged as refused, and a body
// written without WriteHeader counts as 200.
func TestQAOpsStatusRecorder(t *testing.T) {
	inner := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: inner, status: http.StatusOK}
	rec.Write([]byte("hello"))
	rec.WriteHeader(http.StatusUnauthorized) // superfluous: the client got 200
	if rec.status != http.StatusOK {
		t.Errorf("status %d after a body without WriteHeader, want 200", rec.status)
	}
	rec2 := &statusRecorder{ResponseWriter: httptest.NewRecorder(), status: http.StatusOK}
	rec2.WriteHeader(http.StatusForbidden)
	rec2.WriteHeader(http.StatusOK)
	if rec2.status != http.StatusForbidden {
		t.Errorf("status %d, want the first one, 403", rec2.status)
	}
	var _ http.Flusher = rec
	if http.NewResponseController(rec).Flush() != nil {
		t.Error("ResponseController cannot flush through the recorder")
	}

	ts, _, admin := qaOpsSetup(t)
	logs := captureLog(t)
	call(t, "GET", ts.URL+"/api/health", "", "")                 // 200
	call(t, "GET", ts.URL+"/", "", "")                           // SPA, body without WriteHeader
	call(t, "GET", ts.URL+"/api/issues/NOPE-1", admin, "")       // 404
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":""}`) // 400
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"A","name":"A"}`)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"A","name":"A"}`) // 409
	if out := logs.String(); strings.Contains(out, "refused") {
		t.Errorf("a request that was not refused was logged:\n%s", out)
	}
}

// Live updates still stream through the recorder: an event arrives while the
// request is open, and a refused stream is logged.
func TestQAOpsSSEStreamsThroughRecorder(t *testing.T) {
	ts, _, admin := qaOpsSetup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("events: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	wait := func(want string) {
		t.Helper()
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("stream ended before %q", want)
				}
				if strings.Contains(l, want) {
					return
				}
			case <-ctx.Done():
				t.Fatalf("no %q on the stream", want)
			}
		}
	}
	wait("event: connected")
	if c, b := call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"SSE","name":"Live"}`); c != http.StatusCreated {
		t.Fatalf("create project: %d %s", c, b)
	}
	wait(`"SSE"`)

	logs := captureLog(t)
	if c, _ := call(t, "GET", ts.URL+"/api/events", "velo_bad", ""); c != http.StatusUnauthorized {
		t.Fatalf("bad token events: %d", c)
	}
	if !strings.Contains(logs.String(), `refused: 401 GET "/api/events"`) {
		t.Errorf("refused stream not logged: %q", logs.String())
	}
}

// Many refused requests at once each log one line (run with -race).
func TestQAOpsConcurrentRefusals(t *testing.T) {
	ts, _ := newTestServer(t)
	logs := captureLog(t)
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest("GET", ts.URL+"/api/projects", nil)
			req.Header.Set("Authorization", "Bearer velo_x")
			resp, err := http.DefaultClient.Do(req)
			if err == nil {
				resp.Body.Close()
			}
		}()
	}
	wg.Wait()
	if n := strings.Count(logs.String(), `refused: 401 GET "/api/projects"`); n != 40 {
		t.Errorf("%d lines for 40 refused requests", n)
	}
}

// The health check's 503 says only that the database is unavailable, not why.
func TestQAOpsHealthDoesNotLeakTheError(t *testing.T) {
	ts, srv := newTestServer(t)
	logs := captureLog(t)
	_ = srv.store.Close()
	c, b := call(t, "GET", ts.URL+"/api/health", "", "")
	if c != http.StatusServiceUnavailable {
		t.Fatalf("health: %d %s", c, b)
	}
	for _, leak := range []string{"sql", "closed", "velo.db", os.TempDir()} {
		if strings.Contains(strings.ToLower(b), leak) {
			t.Errorf("health body leaks %q: %s", leak, b)
		}
	}
	if !strings.Contains(logs.String(), "health check:") {
		t.Errorf("the cause is not logged for the operator: %q", logs.String())
	}
}

// qaOpsServerAt starts a server on a database in dir.
func qaOpsServerAt(t *testing.T, dir string) (*httptest.Server, *db.Store) {
	t.Helper()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv, err := New(st, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts, st
}

// The brief: health answers 503 when the database file is removed.
func TestQAOpsHealthDatabaseFileRemoved(t *testing.T) {
	dir := t.TempDir()
	ts, _ := qaOpsServerAt(t, dir)
	captureLog(t)
	if c, _ := call(t, "GET", ts.URL+"/api/health", "", ""); c != 200 {
		t.Fatalf("health: %d", c)
	}
	for _, f := range []string{"velo.db", "velo.db-wal", "velo.db-shm"} {
		_ = os.Remove(filepath.Join(dir, f))
	}
	if c, b := call(t, "GET", ts.URL+"/api/health", "", ""); c != http.StatusServiceUnavailable {
		t.Errorf("health with velo.db removed: %d %s, want 503", c, b)
	}
}

// The brief: health answers 503 when the database file is corrupted.
func TestQAOpsHealthDatabaseFileCorrupted(t *testing.T) {
	dir := t.TempDir()
	ts, _ := qaOpsServerAt(t, dir)
	captureLog(t)
	if c, _ := call(t, "GET", ts.URL+"/api/health", "", ""); c != 200 {
		t.Fatalf("health: %d", c)
	}
	path := filepath.Join(dir, "velo.db")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte{0xAB}, int(fi.Size())), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(dir, "velo.db-wal"))
	if c, b := call(t, "GET", ts.URL+"/api/health", "", ""); c != http.StatusServiceUnavailable {
		t.Errorf("health with velo.db overwritten: %d %s, want 503", c, b)
	}
}

// An upload over the limit still gets "Connection: close": the recorder must
// not hide the server's own writer from http.MaxBytesReader.
func TestQAOpsOversizedUploadClosesConnection(t *testing.T) {
	ts, _, admin := qaOpsSetup(t)
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		fw, _ := mw.CreateFormFile("file", "big.bin")
		chunk := make([]byte, 1<<20)
		for i := 0; i < 22; i++ {
			if _, err := fw.Write(chunk); err != nil {
				pw.CloseWithError(err)
				return
			}
		}
		mw.Close()
		pw.Close()
	}()
	req, _ := http.NewRequest("POST", ts.URL+"/api/attachments", pr)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+admin)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Skipf("client error before a reply: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized upload: %d", resp.StatusCode)
	}
	if !resp.Close {
		t.Errorf("oversized upload answered without Connection: close (header %q)", resp.Header.Get("Connection"))
	}
}
