package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

const qaImgCSP = "img-src 'self'"

// qaCheckCSP asserts exactly one Content-Security-Policy header with value want.
func qaCheckCSP(t *testing.T, label string, h http.Header, want string) {
	t.Helper()
	if got := h.Values("Content-Security-Policy"); len(got) != 1 || got[0] != want {
		t.Errorf("%s: Content-Security-Policy = %q, want exactly [%q]", label, got, want)
	}
	if got := h.Values("Content-Security-Policy-Report-Only"); len(got) != 0 {
		t.Errorf("%s: unexpected Content-Security-Policy-Report-Only %q", label, got)
	}
}

// Every non-attachment response carries exactly `img-src 'self'`: SPA routes
// and assets, API JSON, every error status, HEAD and OPTIONS, the upload
// reply, cross-origin refusals and export. The policy has no script or
// default directive, so the SPA's inline theme script still runs.
func TestQACSPImgSelfEverywhere(t *testing.T) {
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
	_, body = call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"t"}`)
	issueID := idOf(body)

	type tc struct {
		method, path, bearer, body string
		hdr                        map[string]string
		want                       int // 0: any
	}
	json := map[string]string{"Content-Type": "application/json"}
	cases := []tc{
		{"GET", "/", "", "", nil, http.StatusOK},
		{"GET", "/index.html", "", "", nil, 0},
		{"GET", "/some/spa/route", "", "", nil, http.StatusOK},
		{"GET", "/DEV/issues/DEV-1?x=1#y", "", "", nil, http.StatusOK},
		{"HEAD", "/", "", "", nil, http.StatusOK},
		{"HEAD", "/some/spa/route", "", "", nil, http.StatusOK},
		{"HEAD", "/api/health", "", "", nil, 0},
		{"HEAD", "/api/projects", admin, "", nil, 0},
		{"OPTIONS", "/", "", "", nil, 0},
		{"OPTIONS", "/api/issues", "", "", nil, 0},
		{"GET", "/api/health", "", "", nil, http.StatusOK},
		{"GET", "/api/auth/status", "", "", nil, http.StatusOK},
		{"GET", "/api/projects", admin, "", nil, http.StatusOK},
		{"GET", "/api/issues/DEV-1", admin, "", nil, http.StatusOK},
		{"GET", "/api/projects/DEV/export", admin, "", nil, http.StatusOK},
		{"GET", "/api/projects", "", "", nil, http.StatusUnauthorized},
		{"GET", "/api/projects", "garbage", "", nil, http.StatusUnauthorized},
		{"GET", "/api/issues/DEV-999", admin, "", nil, http.StatusNotFound},
		{"GET", "/api/nosuch", "", "", nil, http.StatusNotFound},
		{"POST", "/api/health", "", "", nil, 0}, // the "/" catch-all answers every method (404), so no 405
		{"PUT", "/api/projects", admin, "{}", json, 0},
		{"POST", "/api/projects", admin, "not json", json, http.StatusBadRequest},
		{"POST", "/api/projects", admin, `{"key":"DEV","name":"Again"}`, json, 0},
		{"POST", "/api/users", member, `{"email":"x@velo.dev","name":"X","password":"password123"}`, json, http.StatusForbidden},
		{"POST", "/api/projects", tok.Token, `{"key":"RO","name":"Ro"}`, json, http.StatusForbidden},
		{"POST", "/api/auth/logout", "", "", map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"GET", "/api/attachments/nope/x.png", admin, "", nil, http.StatusNotFound},
		{"GET", "/api/attachments/nope/x.png", "", "", nil, http.StatusUnauthorized},
	}
	for _, c := range cases {
		resp, b := qaDo(t, c.method, ts.URL+c.path, c.bearer, c.hdr, c.body)
		label := c.method + " " + c.path + " (" + http.StatusText(resp.StatusCode) + ")"
		if c.want != 0 && resp.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d", label, resp.StatusCode, c.want)
		}
		qaCheckCSP(t, label, resp.Header, qaImgCSP)
		qaCheckSec(t, label, resp.Header)
		// The SPA page must not contain a <meta> CSP that would add rules.
		if strings.Contains(strings.ToLower(b), "http-equiv=\"content-security-policy\"") {
			t.Errorf("%s: page carries a meta CSP", label)
		}
	}

	// The reply to an upload is JSON, not the attachment: it has the common policy.
	resp, _ := qaDo(t, "OPTIONS", ts.URL+"/api/attachments", admin, nil, "")
	qaCheckCSP(t, "OPTIONS /api/attachments", resp.Header, qaImgCSP)
	_, url, _ := upload(t, ts.URL, srv, admin, issueID)
	resp, _ = qaDo(t, "POST", ts.URL+"/api/attachments", admin, map[string]string{"Content-Type": "multipart/form-data; boundary=x"}, "--x--\r\n")
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("empty multipart upload: %d, want 400", resp.StatusCode)
	}
	qaCheckCSP(t, "bad upload", resp.Header, qaImgCSP)
	if url == "" {
		t.Fatal("upload returned no URL")
	}
}

// A successful upload's JSON reply carries the common policy, once.
func TestQACSPUploadReply(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	_, body = call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"t"}`)
	issueID := idOf(body)

	rec := httptest.NewRecorder()
	var buf strings.Builder
	buf.WriteString("--b\r\nContent-Disposition: form-data; name=\"issue_id\"\r\n\r\n" + issueID + "\r\n")
	buf.WriteString("--b\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.png\"\r\nContent-Type: image/png\r\n\r\n\x89PNG\r\n\x1a\nfake\r\n--b--\r\n")
	req := httptest.NewRequest("POST", "/api/attachments", strings.NewReader(buf.String()))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=b")
	req.Header.Set("Authorization", "Bearer "+admin)
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", rec.Code, rec.Body.String())
	}
	qaCheckCSP(t, "upload reply", rec.Result().Header, qaImgCSP)
}

// Attachments carry only their own, stricter policy: replaced, not added to,
// on GET, HEAD, 304, 416, a forced download, and when the file is gone from
// disk. Everything the policy blocks stays blocked: no scripts, no frames.
func TestQACSPAttachmentKeepsOnlyItsOwnPolicy(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	_, body = call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"t"}`)
	issueID := idOf(body)
	_, pngURL, pngFile := upload(t, ts.URL, srv, admin, issueID)
	svg, code := uploadTyped(t, ts.URL, admin, issueID, "x.svg", "image/svg+xml", qaSVG)
	if code != http.StatusCreated {
		t.Fatalf("upload svg: %d", code)
	}
	html, code := uploadTyped(t, ts.URL, admin, issueID, "index.html", "text/html", "<script>alert(1)</script>")
	if code != http.StatusCreated {
		t.Fatalf("upload html: %d", code)
	}

	for _, m := range []string{"GET", "HEAD"} {
		for _, u := range []string{pngURL, svg.URL, html.URL} {
			resp, _ := qaDo(t, m, ts.URL+u, admin, nil, "")
			if resp.StatusCode != http.StatusOK {
				t.Errorf("%s %s: %d", m, u, resp.StatusCode)
			}
			qaCheckCSP(t, m+" "+u, resp.Header, qaAttachmentCSP)
		}
	}
	resp, _ := qaDo(t, "GET", ts.URL+pngURL, admin, nil, "")
	lm := resp.Header.Get("Last-Modified")
	resp, _ = qaDo(t, "GET", ts.URL+pngURL, admin, map[string]string{"If-Modified-Since": lm}, "")
	if resp.StatusCode != http.StatusNotModified {
		t.Errorf("conditional: %d, want 304", resp.StatusCode)
	}
	qaCheckCSP(t, "304", resp.Header, qaAttachmentCSP)
	resp, _ = qaDo(t, "GET", ts.URL+pngURL, admin, map[string]string{"Range": "bytes=999999-"}, "")
	if resp.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("range: %d, want 416", resp.StatusCode)
	}
	qaCheckCSP(t, "416", resp.Header, qaAttachmentCSP)

	// The attachment policy is stricter than the common one: it must not
	// lose default-src 'none' or sandbox by being merged with it.
	for _, d := range []string{"default-src 'none'", "sandbox", "img-src 'self'"} {
		if !strings.Contains(qaAttachmentCSP, d) {
			t.Fatalf("attachment CSP lacks %s", d)
		}
	}

	// File gone from disk: a JSON 404 with one policy (either value is safe;
	// two would be a sign the attachment policy was added, not set).
	if err := os.Remove(pngFile); err != nil {
		t.Fatal(err)
	}
	resp, _ = qaDo(t, "GET", ts.URL+pngURL, admin, nil, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("missing file: %d, want 404", resp.StatusCode)
	}
	if got := resp.Header.Values("Content-Security-Policy"); len(got) != 1 {
		t.Errorf("missing file: CSP = %q, want exactly one", got)
	}
}

// The SSE stream gets the policy once with its first flush.
func TestQACSPSSE(t *testing.T) {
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
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE: %d", resp.StatusCode)
	}
	qaCheckCSP(t, "SSE", resp.Header, qaImgCSP)
	cancel()

	r2, _ := qaDo(t, "GET", ts.URL+"/api/events", "", nil, "")
	qaCheckCSP(t, "SSE 401", r2.Header, qaImgCSP)
}

// A policy already on the writer (a wrapping middleware, a reused writer) is
// replaced, so there is never a second, possibly looser, policy.
func TestQACSPReplacesPrefilledPolicy(t *testing.T) {
	_, srv := newTestServer(t)
	rec := httptest.NewRecorder()
	rec.Header().Add("Content-Security-Policy", "img-src *")
	rec.Header().Add("Content-Security-Policy", "default-src *")
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	qaCheckCSP(t, "prefilled", rec.Result().Header, qaImgCSP)
}
