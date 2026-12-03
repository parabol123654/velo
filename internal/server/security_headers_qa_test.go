package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/web"
)

var qaSecHeaders = map[string]string{
	"X-Frame-Options":        "DENY",
	"X-Content-Type-Options": "nosniff",
	"Referrer-Policy":        "same-origin",
}

const qaAttachmentCSP = "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; sandbox"

// qaNoRedirect does not follow redirects, so the 3xx response itself is checked.
var qaNoRedirect = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// qaCheckSec asserts each security header is present exactly once with the
// expected value.
func qaCheckSec(t *testing.T, label string, h http.Header) {
	t.Helper()
	for k, v := range qaSecHeaders {
		got := h.Values(k)
		if len(got) != 1 || got[0] != v {
			t.Errorf("%s: %s = %q, want exactly [%q]", label, k, got, v)
		}
	}
}

// qaDo sends a request without following redirects and returns the response
// with its body read and closed.
func qaDo(t *testing.T, method, url, bearer string, hdr map[string]string, body string) (*http.Response, string) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := qaNoRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

// Static assets keep a type that nosniff accepts (a script or style served
// with a wrong type would be blocked by the browser), and carry the headers
// on GET, HEAD, an unsatisfiable range, redirects and the directory listing.
func TestQASecurityHeadersStaticAssets(t *testing.T) {
	ts, _ := newTestServer(t)
	dist, err := web.DistFS()
	if err != nil {
		t.Fatal(err)
	}
	js, _ := fs.Glob(dist, "assets/*.js")
	css, _ := fs.Glob(dist, "assets/*.css")
	if len(js) == 0 || len(css) == 0 {
		t.Skip("web/dist has no built assets; run make build first")
	}
	check := func(files []string, wantType string) {
		for _, f := range files {
			for _, m := range []string{"GET", "HEAD"} {
				resp, _ := qaDo(t, m, ts.URL+"/"+f, "", nil, "")
				label := m + " /" + f
				if resp.StatusCode != http.StatusOK {
					t.Errorf("%s: status %d", label, resp.StatusCode)
				}
				ct := resp.Header.Get("Content-Type")
				if !strings.HasPrefix(ct, wantType) {
					t.Errorf("%s: Content-Type %q, want %s (nosniff would block it)", label, ct, wantType)
				}
				qaCheckSec(t, label, resp.Header)
			}
			resp, _ := qaDo(t, "GET", ts.URL+"/"+f, "", map[string]string{"Range": "bytes=999999999-"}, "")
			if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
				t.Errorf("range on /%s: status %d, want 416", f, resp.StatusCode)
			}
			qaCheckSec(t, "416 /"+f, resp.Header)
		}
	}
	check(js, "text/javascript")
	check(css, "text/css")

	// FileServer redirects: /index.html -> ./ and /assets -> /assets/.
	for _, p := range []string{"/index.html", "/assets"} {
		resp, _ := qaDo(t, "GET", ts.URL+p, "", nil, "")
		if resp.StatusCode < 300 || resp.StatusCode > 399 {
			t.Errorf("GET %s: status %d, want a redirect", p, resp.StatusCode)
		}
		qaCheckSec(t, "redirect "+p, resp.Header)
	}
	resp, _ := qaDo(t, "GET", ts.URL+"/assets/", "", nil, "")
	qaCheckSec(t, "GET /assets/", resp.Header)
}

// An attachment download keeps its CSP and gets the common headers once each,
// on GET, HEAD, 304, 416, a forced download, 401 and 404.
func TestQASecurityHeadersAttachment(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	_, body = call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"t"}`)
	issueID := idOf(body)
	_, pngURL, _ := upload(t, ts.URL, srv, admin, issueID)
	svg, code := uploadTyped(t, ts.URL, admin, issueID, "x.svg", "image/svg+xml", qaSVG)
	if code != http.StatusCreated {
		t.Fatalf("upload svg: %d", code)
	}

	checkAtt := func(label string, resp *http.Response) {
		t.Helper()
		qaCheckSec(t, label, resp.Header)
		if got := resp.Header.Values("Content-Security-Policy"); len(got) != 1 || got[0] != qaAttachmentCSP {
			t.Errorf("%s: CSP = %q, want [%q]", label, got, qaAttachmentCSP)
		}
	}

	for _, m := range []string{"GET", "HEAD"} {
		resp, _ := qaDo(t, m, ts.URL+pngURL, admin, nil, "")
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s png: %d", m, resp.StatusCode)
		}
		checkAtt(m+" png", resp)
		if ct := resp.Header.Get("Content-Type"); ct != "image/png" {
			t.Errorf("%s png: Content-Type %q", m, ct)
		}
	}
	resp, _ := qaDo(t, "GET", ts.URL+pngURL, admin, nil, "")
	lm := resp.Header.Get("Last-Modified")
	if lm == "" {
		t.Fatal("attachment has no Last-Modified; cannot test 304")
	}
	resp, _ = qaDo(t, "GET", ts.URL+pngURL, admin, map[string]string{"If-Modified-Since": lm}, "")
	if resp.StatusCode != http.StatusNotModified {
		t.Errorf("conditional GET: %d, want 304", resp.StatusCode)
	}
	checkAtt("304 png", resp)
	resp, _ = qaDo(t, "GET", ts.URL+pngURL, admin, map[string]string{"Range": "bytes=999999-"}, "")
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("range: %d, want 416", resp.StatusCode)
	}
	checkAtt("416 png", resp)

	resp, _ = qaDo(t, "GET", ts.URL+svg.URL, admin, nil, "")
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Errorf("svg: %d disposition %q", resp.StatusCode, resp.Header.Get("Content-Disposition"))
	}
	checkAtt("GET svg", resp)

	resp, _ = qaDo(t, "GET", ts.URL+pngURL, "", nil, "")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no auth: %d, want 401", resp.StatusCode)
	}
	qaCheckSec(t, "401 attachment", resp.Header)
	resp, _ = qaDo(t, "GET", ts.URL+"/api/attachments/nope/x.png", admin, nil, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown attachment: %d, want 404", resp.StatusCode)
	}
	qaCheckSec(t, "404 attachment", resp.Header)
}

// The SSE stream sends the headers with its first flush; a refused stream too.
func TestQASecurityHeadersSSE(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Errorf("SSE: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	qaCheckSec(t, "SSE stream", resp.Header)
	cancel()
	resp.Body.Close()

	r2, _ := qaDo(t, "GET", ts.URL+"/api/events", "", nil, "")
	if r2.StatusCode != http.StatusUnauthorized {
		t.Errorf("SSE without auth: %d, want 401", r2.StatusCode)
	}
	qaCheckSec(t, "SSE 401", r2.Header)
}

// HEAD, OPTIONS and other methods on SPA and API paths, and every error
// status the API can give: 400, 401, 403 (member on an admin endpoint and a
// read-only token writing), 404, 409, 429.
func TestQASecurityHeadersMethodsAndErrors(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/users", admin, `{"email":"member@velo.dev","name":"Member","password":"password123"}`)
	_, body = call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"member@velo.dev","password":"password123"}`)
	member := sessionOf(t, body)
	_, body = call(t, "POST", ts.URL+"/api/tokens", admin, `{"name":"reader","access":"read"}`)
	var tok struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal([]byte(body), &tok)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)

	type tc struct {
		method, path, bearer, body string
		want                       int // 0: any status
	}
	cases := []tc{
		{"HEAD", "/", "", "", http.StatusOK},
		{"HEAD", "/some/spa/route", "", "", http.StatusOK},
		{"HEAD", "/api/health", "", "", 0},
		{"OPTIONS", "/", "", "", 0},
		{"OPTIONS", "/api/issues", "", "", 0},
		{"OPTIONS", "/api/health", "", "", 0},
		{"POST", "/api/health", "", "", 0},
		{"DELETE", "/", "", "", 0},
		{"PUT", "/api/projects", admin, "{}", 0},
		{"POST", "/api/projects", admin, "not json", http.StatusBadRequest},
		{"POST", "/api/projects", admin, `{"key":"DEV","name":"Again"}`, 0},
		{"GET", "/api/projects", "", "", http.StatusUnauthorized},
		{"GET", "/api/projects", "garbage", "", http.StatusUnauthorized},
		{"POST", "/api/users", member, `{"email":"x@velo.dev","name":"X","password":"password123"}`, http.StatusForbidden},
		{"POST", "/api/projects", tok.Token, `{"key":"RO","name":"Ro"}`, http.StatusForbidden},
		{"GET", "/api/tokens", tok.Token, "", http.StatusForbidden},
		{"GET", "/api/issues/DEV-999", admin, "", http.StatusNotFound},
		{"GET", "/api/nosuch", "", "", http.StatusNotFound},
		{"POST", "/api/webhooks/github", "", "{}", http.StatusNotFound}, // webhook disabled
	}
	for _, c := range cases {
		resp, _ := qaDo(t, c.method, ts.URL+c.path, c.bearer, map[string]string{"Content-Type": "application/json"}, c.body)
		label := c.method + " " + c.path
		if c.want != 0 && resp.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", label, resp.StatusCode, c.want)
		}
		qaCheckSec(t, label+" ("+http.StatusText(resp.StatusCode)+")", resp.Header)
	}

	// 429 from login throttling, on a fixed clock.
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	srv.logins.now = func() time.Time { return now }
	var resp *http.Response
	for i := 0; i < 6; i++ {
		resp, _ = qaDo(t, "POST", ts.URL+"/api/auth/login", "", nil, `{"email":"admin@velo.dev","password":"wrong"}`)
		qaCheckSec(t, "login attempt", resp.Header)
	}
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("6th failed login: %d Retry-After %q, want 429", resp.StatusCode, resp.Header.Get("Retry-After"))
	}
	qaCheckSec(t, "429 login", resp.Header)

	// Session cookie responses (setup is done; logout sets a cookie).
	resp, _ = qaDo(t, "POST", ts.URL+"/api/auth/logout", member, nil, "")
	qaCheckSec(t, "logout", resp.Header)
}

// The GitHub webhook, enabled: bad signature (401), valid ping, valid push.
func TestQASecurityHeadersGitHubWebhook(t *testing.T) {
	ts, srv := newTestServer(t)
	const secret = "s3cret"
	srv.GitHubWebhookSecret = secret
	sign := func(b string) string {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(b))
		return "sha256=" + hex.EncodeToString(mac.Sum(nil))
	}
	cases := []struct {
		event, body, sig string
		want             int
	}{
		{"push", `{}`, "sha256=00", http.StatusUnauthorized},
		{"push", `{}`, "", http.StatusUnauthorized},
		{"ping", `{"zen":"x"}`, sign(`{"zen":"x"}`), 0},
		{"push", `{"ref":"refs/heads/main","commits":[]}`, sign(`{"ref":"refs/heads/main","commits":[]}`), 0},
		{"push", `not json`, sign(`not json`), 0},
	}
	for _, c := range cases {
		resp, _ := qaDo(t, "POST", ts.URL+"/api/webhooks/github", "", map[string]string{
			"X-GitHub-Event": c.event, "X-Hub-Signature-256": c.sig,
		}, c.body)
		label := "webhook " + c.event + " " + http.StatusText(resp.StatusCode)
		if c.want != 0 && resp.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", label, resp.StatusCode, c.want)
		}
		qaCheckSec(t, label, resp.Header)
	}
}

// ServeHTTP replaces, not adds to, values already on the writer, so a
// wrapping middleware or a reused writer cannot end up with two values; and
// the attachment handler's own nosniff does not duplicate it.
func TestQASecurityHeadersNotDuplicated(t *testing.T) {
	_, srv := newTestServer(t)
	rec := httptest.NewRecorder()
	rec.Header().Set("X-Frame-Options", "SAMEORIGIN")
	rec.Header().Add("Referrer-Policy", "unsafe-url")
	rec.Header().Add("Referrer-Policy", "no-referrer")
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/api/health", nil))
	qaCheckSec(t, "prefilled writer", rec.Result().Header)

	// The same request served twice into fresh writers gives the same headers.
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		qaCheckSec(t, "direct GET /", rec.Result().Header)
	}

	// Odd paths (traversal, encoded dots) still get them.
	for _, p := range []string{"/../../etc/passwd", "/assets/../../go.mod", "/%2e%2e/x", "/api/../api/nosuch"} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.URL.Path = p
		srv.ServeHTTP(rec, r)
		qaCheckSec(t, "path "+p, rec.Result().Header)
	}
}
