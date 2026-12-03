package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/client"
)

// xoResp is a finished response: status, headers and body.
type xoResp struct {
	code int
	hdr  http.Header
	body string
}

// xoSend sends one request. cookie, when set, is the session cookie; auth,
// when set, is the raw Authorization header; hdr adds browser headers.
func xoSend(t *testing.T, method, u, cookie, auth string, hdr map[string]string, payload string) xoResp {
	t.Helper()
	var rd io.Reader
	if payload != "" {
		rd = strings.NewReader(payload)
	}
	req, err := http.NewRequest(method, u, rd)
	if err != nil {
		t.Fatal(err)
	}
	if payload != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookie})
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return xoResp{resp.StatusCode, resp.Header, string(b)}
}

func xoIsRefusal(r xoResp) bool {
	return r.code == http.StatusForbidden && strings.Contains(r.body, `"cross-origin request refused"`)
}

// xoSetup makes an admin (session), an API token, project DEV and issue DEV-1.
func xoSetup(t *testing.T) (ts string, srv *Server, admin, tok string) {
	t.Helper()
	h, s := newTestServer(t)
	_, body := call(t, "POST", h.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin = sessionOf(t, body)
	_, body = call(t, "POST", h.URL+"/api/tokens", admin, `{"name":"cli"}`)
	tok = between(body, `"token":"`, `"`)
	if tok == "" {
		t.Fatalf("no token in %s", body)
	}
	if c, b := call(t, "POST", h.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`); c != http.StatusCreated {
		t.Fatalf("create project: %d %s", c, b)
	}
	if c, b := call(t, "POST", h.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"orig"}`); c != http.StatusCreated {
		t.Fatalf("create issue: %d %s", c, b)
	}
	return h.URL, s, admin, tok
}

// Every unsafe method on several routes is refused from another origin,
// whatever the way the browser says so, and the refusal changes nothing.
// The same requests from the same origin, or with no browser headers, reach
// the handler (they get its answer, not the cross-origin 403).
func TestQACrossOriginUnsafeMethodMatrix(t *testing.T) {
	base, srv, admin, _ := xoSetup(t)
	host := strings.TrimPrefix(base, "http://")
	_, port, _ := strings.Cut(host, ":")
	otherPort := "1"
	if port == "1" {
		otherPort = "2"
	}

	refused := map[string]map[string]string{
		"cross-site":            {"Sec-Fetch-Site": "cross-site"},
		"same-site":             {"Sec-Fetch-Site": "same-site"},
		"sfs odd casing":        {"Sec-Fetch-Site": "Same-Origin"},
		"sfs unknown":           {"Sec-Fetch-Site": "bogus"},
		"origin evil":           {"Origin": "https://evil.example"},
		"origin null":           {"Origin": "null"},
		"origin other port":     {"Origin": "http://127.0.0.1:" + otherPort},
		"origin host subdomain": {"Origin": "http://evil." + host},
		"cross-site + host origin": {
			"Sec-Fetch-Site": "cross-site", "Origin": base,
		},
	}
	allowed := map[string]map[string]string{
		"same-origin":         {"Sec-Fetch-Site": "same-origin", "Origin": base},
		"none":                {"Sec-Fetch-Site": "none"},
		"origin = host":       {"Origin": base},
		"no browser headers":  nil,
		"same-origin no orig": {"Sec-Fetch-Site": "same-origin"},
	}

	// Writes that would change something visible if they got through.
	type route struct{ method, path, body string }
	routes := []route{
		{"POST", "/api/projects", `{"key":"EVIL","name":"Evil"}`},
		{"POST", "/api/issues", `{"project_ref":"DEV","title":"evil"}`},
		{"PATCH", "/api/issues/DEV-1", `{"title":"pwned"}`},
		{"DELETE", "/api/issues/DEV-1", ""},
		{"PATCH", "/api/projects/DEV", `{"name":"pwned"}`},
		{"POST", "/api/issues/DEV-1/comments", `{"body":"evil"}`},
		{"POST", "/api/tokens", `{"name":"evil"}`},
		{"POST", "/api/users", `{"email":"evil@velo.dev","name":"E","password":"password123","role":"admin"}`},
		{"POST", "/api/auth/password", `{"current_password":"password123","new_password":"pwned12345"}`},
		{"DELETE", "/api/projects/DEV", ""},
		{"PUT", "/api/issues/DEV-1", `{"title":"pwned"}`},
		{"POST", "/api/issues/DEV-1/claim", ""},
	}
	for _, rt := range routes {
		for name, hdr := range refused {
			r := xoSend(t, rt.method, base+rt.path, admin, "", hdr, rt.body)
			if !xoIsRefusal(r) {
				t.Errorf("%s %s with %s: %d %s, want 403 cross-origin", rt.method, rt.path, name, r.code, r.body)
			}
		}
	}

	// Nothing changed.
	iss, err := srv.store.GetIssue("DEV-1")
	if err != nil || iss.Title != "orig" || iss.AssigneeID != "" {
		t.Errorf("DEV-1 after refused writes: %+v, %v", iss, err)
	}
	if _, err := srv.store.GetProject("EVIL"); err == nil {
		t.Error("project EVIL created by a refused write")
	}
	if p, err := srv.store.GetProject("DEV"); err != nil || p.Name != "Dev" {
		t.Errorf("DEV after refused writes: %+v, %v", p, err)
	}
	if iss == nil {
		t.Fatal("DEV-1 deleted by a refused write")
	}
	if cms, _ := srv.store.ListComments(iss.ID); len(cms) != 0 {
		t.Errorf("comments after refused writes: %d", len(cms))
	}
	if r := xoSend(t, "GET", base+"/api/tokens", admin, "", nil, ""); strings.Contains(r.body, `"evil"`) {
		t.Errorf("token created by a refused write: %s", r.body)
	}
	if r := xoSend(t, "GET", base+"/api/users", admin, "", nil, ""); strings.Contains(r.body, "evil@velo.dev") {
		t.Errorf("user created by a refused write: %s", r.body)
	}
	if r := xoSend(t, "POST", base+"/api/auth/login", "", "", nil, `{"email":"admin@velo.dev","password":"password123"}`); r.code != http.StatusOK {
		t.Errorf("password changed by a refused write? login: %d %s", r.code, r.body)
	}

	// Allowed ones reach the handler. Targets do not exist, so nothing changes
	// and the handler's own answer (404, 405, 400) shows the check passed.
	safeRoutes := []route{
		{"PATCH", "/api/issues/DEV-999", `{"title":"x"}`},
		{"DELETE", "/api/issues/DEV-999", ""},
		{"POST", "/api/issues/DEV-999/comments", `{"body":"x"}`},
		{"PUT", "/api/issues/DEV-1", `{"title":"x"}`},
		{"DELETE", "/api/labels/nope", ""},
	}
	for _, rt := range safeRoutes {
		for name, hdr := range allowed {
			r := xoSend(t, rt.method, base+rt.path, admin, "", hdr, rt.body)
			if xoIsRefusal(r) || r.code == http.StatusForbidden || r.code/100 == 2 || r.code == http.StatusUnauthorized {
				t.Errorf("%s %s with %s: %d %s, want the handler's 4xx", rt.method, rt.path, name, r.code, r.body)
			}
		}
	}
	// And a real same-origin edit works.
	if r := xoSend(t, "PATCH", base+"/api/issues/DEV-1", admin, "", allowed["same-origin"], `{"title":"edited"}`); r.code != http.StatusOK {
		t.Errorf("same-origin PATCH: %d %s", r.code, r.body)
	}
}

// An Origin that differs only in scheme has the same host, and Go's check
// compares hosts only, so it is let through. A page cannot be served on two
// schemes at one host:port, so this is not an opening; the test records it.
func TestQACrossOriginSchemeOnlyDifference(t *testing.T) {
	base, _, admin, _ := xoSetup(t)
	host := strings.TrimPrefix(base, "http://")
	r := xoSend(t, "PATCH", base+"/api/issues/DEV-1", admin, "", map[string]string{"Origin": "https://" + host}, `{"title":"x"}`)
	t.Logf("Origin https://%s against http Host: %d", host, r.code)
}

// Safe methods are not checked: reads, HEAD and OPTIONS from another site.
func TestQACrossOriginSafeMethodsPass(t *testing.T) {
	base, _, admin, _ := xoSetup(t)
	cross := map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}
	for _, m := range []string{"GET", "HEAD"} {
		if r := xoSend(t, m, base+"/api/issues/DEV-1", admin, "", cross, ""); r.code != http.StatusOK {
			t.Errorf("cross-site %s: %d %s", m, r.code, r.body)
		}
	}
	// A cross-site script that wants to add a Bearer header (to skip the
	// check) needs a CORS preflight; the answer must not allow it.
	pre := map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example",
		"Access-Control-Request-Method": "POST", "Access-Control-Request-Headers": "authorization,content-type"}
	r := xoSend(t, "OPTIONS", base+"/api/projects", admin, "", pre, "")
	if xoIsRefusal(r) {
		t.Errorf("cross-site OPTIONS refused: %d", r.code)
	}
	for k := range r.hdr {
		if strings.HasPrefix(strings.ToLower(k), "access-control-") {
			t.Errorf("preflight answer has %s: %v", k, r.hdr[k])
		}
	}
	if r := xoSend(t, "GET", base+"/", "", "", cross, ""); r.code != http.StatusOK {
		t.Errorf("cross-site GET of the UI: %d", r.code)
	}
}

// The refusal carries the security headers and a JSON body.
func TestQACrossOriginRefusalHeaders(t *testing.T) {
	base, _, admin, _ := xoSetup(t)
	r := xoSend(t, "POST", base+"/api/projects", admin, "", map[string]string{"Sec-Fetch-Site": "cross-site"}, `{"key":"EVIL","name":"E"}`)
	if !xoIsRefusal(r) {
		t.Fatalf("%d %s", r.code, r.body)
	}
	for k, v := range map[string]string{"X-Frame-Options": "DENY", "X-Content-Type-Options": "nosniff", "Referrer-Policy": "same-origin"} {
		if got := r.hdr.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if ct := r.hdr.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	if sc := r.hdr.Values("Set-Cookie"); len(sc) != 0 {
		t.Errorf("refusal sets a cookie: %v", sc)
	}
}

// Only a Bearer header skips the check, and then only the bearer token
// counts: a bad bearer with a valid cookie is a 401, not a cookie login.
// Every other Authorization value is checked like no header at all.
func TestQACrossOriginAuthorizationVariants(t *testing.T) {
	base, srv, admin, tok := xoSetup(t)
	cross := map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"}
	n := 0
	create := func(auth string) xoResp {
		n++
		key := "K" + string(rune('A'+n/26)) + string(rune('A'+n%26))
		return xoSend(t, "POST", base+"/api/projects", admin, auth, cross, `{"key":"`+key+`","name":"n"}`)
	}

	// A Bearer, any casing or extra spaces, skips the check and authenticates.
	for _, auth := range []string{"Bearer " + tok, "bearer " + tok, "BEARER  " + tok, "BeArEr " + tok + "  ", "Bearer " + admin} {
		if r := create(auth); r.code != http.StatusCreated {
			t.Errorf("Authorization %q cross-site: %d %s, want 201", auth, r.code, r.body)
		}
	}
	// A bad Bearer next to a valid cookie: no cookie fallback.
	before, _ := srv.store.ListProjects()
	for _, auth := range []string{"Bearer garbage", "Bearer vs_garbage", "Bearer velo_garbage", "bearer x"} {
		if r := create(auth); r.code != http.StatusUnauthorized {
			t.Errorf("Authorization %q + cookie cross-site: %d %s, want 401", auth, r.code, r.body)
		}
	}
	// Not a Bearer: checked, so refused cross-site even with a valid cookie.
	for _, auth := range []string{"Basic dXNlcjpwYXNz", "Digest username=\"a\"", "Bearer", "Bearer\t" + tok, "Bearer-" + tok, "Token " + tok, "Bearer" + tok, "Negotiate abc"} {
		if r := create(auth); !xoIsRefusal(r) {
			t.Errorf("Authorization %q + cookie cross-site: %d %s, want 403 cross-origin", auth, r.code, r.body)
		}
	}
	after, _ := srv.store.ListProjects()
	if len(after) != len(before) {
		t.Errorf("projects %d -> %d after refused or unauthorized writes", len(before), len(after))
	}
	// A Bearer whose token is a revoked session does not fall back to the cookie.
	_, body := call(t, "POST", base+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"password123"}`)
	other := sessionOf(t, body)
	if r := xoSend(t, "POST", base+"/api/auth/logout", other, "", nil, ""); r.code != http.StatusOK {
		t.Fatal("logout")
	}
	if r := create("Bearer " + other); r.code != http.StatusUnauthorized {
		t.Errorf("revoked session as bearer + valid cookie: %d %s, want 401", r.code, r.body)
	}
}

// The GitHub webhook has no browser headers, with or without GitHub's own.
func TestQACrossOriginGitHubWebhook(t *testing.T) {
	ts, srv := newTestServer(t)
	srv.GitHubWebhookSecret = "s3cret"
	body := `{"zen":"hi","hook_id":1}`
	mac := hmac.New(sha256.New, []byte("s3cret"))
	mac.Write([]byte(body))
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	base := map[string]string{"X-GitHub-Event": "ping", "X-Hub-Signature-256": sig}
	github := map[string]string{
		"X-GitHub-Event": "ping", "X-Hub-Signature-256": sig,
		"User-Agent": "GitHub-Hookshot/abc123", "X-GitHub-Delivery": "72d3162e-cc78-11e3-81ab-4c9367dc0958",
		"X-GitHub-Hook-ID": "292430182", "X-GitHub-Hook-Installation-Target-ID": "79929171",
		"X-GitHub-Hook-Installation-Target-Type": "repository", "Accept": "*/*",
		"X-Hub-Signature": "sha1=ignored",
	}
	for name, hdr := range map[string]map[string]string{"bare": base, "github headers": github} {
		r := xoSend(t, "POST", ts.URL+"/api/webhooks/github", "", "", hdr, body)
		if r.code != http.StatusOK {
			t.Errorf("webhook %s: %d %s, want 200", name, r.code, r.body)
		}
	}
	// Unsigned: still the handler's 401, not the cross-origin 403.
	if r := xoSend(t, "POST", ts.URL+"/api/webhooks/github", "", "", map[string]string{"X-GitHub-Event": "ping"}, body); r.code != http.StatusUnauthorized {
		t.Errorf("unsigned webhook: %d %s", r.code, r.body)
	}
}

// The event stream is a GET, so a cross-site EventSource still connects
// (cookie) and a Bearer client still connects.
func TestQACrossOriginSSE(t *testing.T) {
	base, _, admin, tok := xoSetup(t)
	open := func(cookie, auth string, hdr map[string]string) (int, string) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, "GET", base+"/api/events", nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: cookie})
		}
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("Content-Type")
	}
	cross := map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example", "Accept": "text/event-stream"}
	if code, ct := open(admin, "", cross); code != http.StatusOK || !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("cross-site SSE with cookie: %d %q", code, ct)
	}
	if code, ct := open("", "Bearer "+tok, cross); code != http.StatusOK || !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("cross-site SSE with bearer: %d %q", code, ct)
	}
}

// Setup, login, logout and accept-invite are refused cross-site and change
// nothing; the same calls from the same origin work.
func TestQACrossOriginAuthEndpoints(t *testing.T) {
	ts, srv := newTestServer(t)
	base := ts.URL
	cross := map[string]string{"Sec-Fetch-Site": "cross-site"}
	evil := map[string]string{"Origin": "https://evil.example"}
	same := map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": base}

	setup := `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`
	for _, hdr := range []map[string]string{cross, evil} {
		r := xoSend(t, "POST", base+"/api/auth/setup", "", "", hdr, setup)
		if !xoIsRefusal(r) || len(r.hdr.Values("Set-Cookie")) != 0 {
			t.Errorf("setup with %v: %d %s cookies %v", hdr, r.code, r.body, r.hdr.Values("Set-Cookie"))
		}
	}
	if r := xoSend(t, "GET", base+"/api/auth/status", "", "", nil, ""); !strings.Contains(r.body, `"has_users":false`) {
		t.Errorf("status after refused setup: %s", r.body)
	}
	r := xoSend(t, "POST", base+"/api/auth/setup", "", "", same, setup)
	if r.code != http.StatusCreated {
		t.Fatalf("same-origin setup: %d %s", r.code, r.body)
	}
	admin := sessionOf(t, r.body)

	// Refused logins, even with a wrong password, are not counted: the
	// handler never ran.
	for i := 0; i < 8; i++ {
		r := xoSend(t, "POST", base+"/api/auth/login", "", "", cross, `{"email":"admin@velo.dev","password":"wrong-pass"}`)
		if !xoIsRefusal(r) || len(r.hdr.Values("Set-Cookie")) != 0 {
			t.Errorf("cross-site login: %d %s", r.code, r.body)
		}
	}
	r = xoSend(t, "POST", base+"/api/auth/login", "", "", cross, `{"email":"admin@velo.dev","password":"password123"}`)
	if !xoIsRefusal(r) || len(r.hdr.Values("Set-Cookie")) != 0 || strings.Contains(r.body, "session_token") {
		t.Errorf("cross-site good login: %d %s", r.code, r.body)
	}
	r = xoSend(t, "POST", base+"/api/auth/login", "", "", same, `{"email":"admin@velo.dev","password":"password123"}`)
	if r.code != http.StatusOK || len(r.hdr.Values("Set-Cookie")) == 0 {
		t.Fatalf("same-origin login after refused ones: %d %s", r.code, r.body)
	}
	sess := sessionOf(t, r.body)

	// Logout cross-site leaves the session alive.
	r = xoSend(t, "POST", base+"/api/auth/logout", sess, "", cross, "")
	if !xoIsRefusal(r) || len(r.hdr.Values("Set-Cookie")) != 0 {
		t.Errorf("cross-site logout: %d %s %v", r.code, r.body, r.hdr.Values("Set-Cookie"))
	}
	if r := xoSend(t, "GET", base+"/api/projects", sess, "", nil, ""); r.code != http.StatusOK {
		t.Errorf("session after refused logout: %d", r.code)
	}
	r = xoSend(t, "POST", base+"/api/auth/logout", sess, "", same, "")
	if r.code != http.StatusOK {
		t.Errorf("same-origin logout: %d %s", r.code, r.body)
	}
	if r := xoSend(t, "GET", base+"/api/projects", sess, "", nil, ""); r.code != http.StatusUnauthorized {
		t.Errorf("session after same-origin logout: %d", r.code)
	}

	// Accept-invite.
	adminUser, err := srv.store.GetUserBySession(admin)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := srv.store.CreateInvite(adminUser.ID, "member", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	accept := `{"code":"` + inv.Code + `","email":"invited@velo.dev","name":"Invited","password":"password123"}`
	for _, hdr := range []map[string]string{cross, evil, {"Sec-Fetch-Site": "same-site"}} {
		r := xoSend(t, "POST", base+"/api/auth/accept-invite", "", "", hdr, accept)
		if !xoIsRefusal(r) || len(r.hdr.Values("Set-Cookie")) != 0 {
			t.Errorf("accept-invite with %v: %d %s", hdr, r.code, r.body)
		}
	}
	if r := xoSend(t, "GET", base+"/api/users", admin, "", nil, ""); strings.Contains(r.body, "invited@velo.dev") {
		t.Errorf("user created by a refused accept-invite")
	}
	r = xoSend(t, "POST", base+"/api/auth/accept-invite", "", "", same, accept)
	if r.code != http.StatusCreated {
		t.Errorf("same-origin accept-invite after refused ones: %d %s", r.code, r.body)
	}
}

// The CLI and MCP client sets a Bearer header and no browser headers, so its
// writes go through; a token-less client (curl-like) also works with a cookie
// path absent, getting the handler's 401 rather than a 403.
func TestQACrossOriginClientUnaffected(t *testing.T) {
	base, _, _, tok := xoSetup(t)
	c := client.New(base, tok)
	if _, err := c.CreateProject("CLI", "From the client", ""); err != nil {
		t.Fatalf("client CreateProject: %v", err)
	}
	if _, err := c.AddComment("DEV-1", "from the client"); err != nil {
		t.Fatalf("client AddComment: %v", err)
	}
	if _, err := c.ClaimIssue("DEV-1"); err != nil {
		t.Fatalf("client ClaimIssue: %v", err)
	}
	if err := c.DeleteIssue("DEV-1"); err != nil {
		t.Fatalf("client DeleteIssue: %v", err)
	}
	anon := client.New(base, "")
	_, err := anon.CreateProject("ANON", "x", "")
	if err == nil || strings.Contains(err.Error(), "cross-origin") {
		t.Errorf("token-less client: %v, want the 401", err)
	}
	// Host override (a proxy that rewrites Host) with an Origin naming the
	// public host is the false 403 the SPEC warns about; a client never sends
	// Origin, so it is unaffected even then.
	u, _ := url.Parse(base)
	req, _ := http.NewRequest("POST", base+"/api/projects", strings.NewReader(`{"key":"PRX","name":"p"}`))
	req.Host = "internal:8080"
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Origin", "https://"+u.Host)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Errorf("bearer behind a Host-rewriting proxy: %d", resp.StatusCode)
	}
}
