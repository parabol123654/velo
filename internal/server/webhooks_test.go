package server

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

// hookReq is one request a test receiver got.
type hookReq struct {
	header http.Header
	body   []byte
}

// receiver records requests and answers with status(n) for the n-th (from 1).
func receiver(t *testing.T, status func(n int) int) (*httptest.Server, chan hookReq) {
	t.Helper()
	got := make(chan hookReq, 100)
	var mu sync.Mutex
	n := 0
	rs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		n++
		code := status(n)
		mu.Unlock()
		got <- hookReq{header: r.Header.Clone(), body: b}
		w.WriteHeader(code)
	}))
	t.Cleanup(rs.Close)
	return rs, got
}

func ok200(int) int { return http.StatusOK }

// webhookServer is a test server with an admin session and fast retries.
func webhookServer(t *testing.T) (*httptest.Server, *Server, string) {
	t.Helper()
	ts, srv := newTestServer(t)
	srv.webhooks.retryDelays = []time.Duration{10 * time.Millisecond, 20 * time.Millisecond, 30 * time.Millisecond}
	srv.webhooks.timeout = 2 * time.Second
	t.Cleanup(srv.Close)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	return ts, srv, sessionOf(t, body)
}

type hookCreated struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

func createHook(t *testing.T, ts *httptest.Server, admin, body string) hookCreated {
	t.Helper()
	code, out := call(t, "POST", ts.URL+"/api/webhooks", admin, body)
	if code != http.StatusCreated {
		t.Fatalf("create webhook: %d %s", code, out)
	}
	var h hookCreated
	if err := json.Unmarshal([]byte(out), &h); err != nil || h.ID == "" || h.Secret == "" {
		t.Fatalf("create webhook reply: %s", out)
	}
	return h
}

func next(t *testing.T, got chan hookReq) hookReq {
	t.Helper()
	select {
	case r := <-got:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no webhook delivery")
		return hookReq{}
	}
}

func none(t *testing.T, got chan hookReq, wait time.Duration) {
	t.Helper()
	select {
	case r := <-got:
		t.Fatalf("unexpected delivery %s: %s", r.header.Get("X-Velo-Event"), r.body)
	case <-time.After(wait):
	}
}

func sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// lastStatus polls GET /api/webhooks until the webhook's last_status is want.
func lastStatus(t *testing.T, ts *httptest.Server, admin, id string, want int) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, out := call(t, "GET", ts.URL+"/api/webhooks", admin, "")
		var list []map[string]any
		_ = json.Unmarshal([]byte(out), &list)
		for _, w := range list {
			if w["id"] == id && w["last_status"] == float64(want) {
				return w
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("last_status never became %d: %s", want, out)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// #8: issue and comment events go to the URL, signed with the secret.
func TestWebhookDelivery(t *testing.T) {
	ts, _, admin := webhookServer(t)
	rs, got := receiver(t, ok200)
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, rs.URL+"/hook"))

	if code, out := call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`); code != http.StatusCreated {
		t.Fatalf("project: %d %s", code, out)
	}
	code, out := call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"Hook me"}`)
	if code != http.StatusCreated {
		t.Fatalf("issue: %d %s", code, out)
	}

	r := next(t, got) // project.created is not sent
	if r.header.Get("X-Velo-Event") != "issue.created" || !strings.HasPrefix(r.header.Get("Content-Type"), "application/json") {
		t.Fatalf("headers: %v", r.header)
	}
	if r.header.Get("X-Velo-Signature") != sign(h.Secret, r.body) {
		t.Fatalf("signature %q does not match the body", r.header.Get("X-Velo-Signature"))
	}
	var ev struct {
		Type    string         `json:"type"`
		Payload map[string]any `json:"payload"`
		SentAt  time.Time      `json:"sent_at"`
	}
	if err := json.Unmarshal(r.body, &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Type != "issue.created" || ev.Payload["identifier"] != "DEV-1" || ev.Payload["title"] != "Hook me" || ev.SentAt.IsZero() {
		t.Fatalf("body: %s", r.body)
	}

	if code, out := call(t, "POST", ts.URL+"/api/issues/DEV-1/comments", admin, `{"body":"hello"}`); code != http.StatusCreated {
		t.Fatalf("comment: %d %s", code, out)
	}
	if r := next(t, got); r.header.Get("X-Velo-Event") != "comment.created" {
		t.Fatalf("want comment.created, got %s", r.header.Get("X-Velo-Event"))
	}
	lastStatus(t, ts, admin, h.ID, 200)

	// Labels, cycles and users are not issue or comment events.
	call(t, "POST", ts.URL+"/api/projects/DEV/labels", admin, `{"name":"bug","color":"#ff0000"}`)
	none(t, got, 200*time.Millisecond)

	// A disabled webhook gets nothing.
	if code, out := call(t, "PATCH", ts.URL+"/api/webhooks/"+h.ID, admin, `{"enabled":false}`); code != http.StatusOK {
		t.Fatalf("disable: %d %s", code, out)
	}
	call(t, "PATCH", ts.URL+"/api/issues/DEV-1", admin, `{"title":"quiet"}`)
	none(t, got, 200*time.Millisecond)
}

// A project webhook only gets that project's events.
func TestWebhookProjectScope(t *testing.T) {
	ts, _, admin := webhookServer(t)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"OPS","name":"Ops"}`)
	rs, got := receiver(t, ok200)
	createHook(t, ts, admin, fmt.Sprintf(`{"url":%q,"project":"DEV"}`, rs.URL))

	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"OPS","title":"elsewhere"}`)
	none(t, got, 200*time.Millisecond)
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"here"}`)
	if r := next(t, got); !strings.Contains(string(r.body), `"here"`) {
		t.Fatalf("body: %s", r.body)
	}
}

// A failed delivery is tried again: the first attempt and up to 3 retries.
func TestWebhookRetries(t *testing.T) {
	ts, _, admin := webhookServer(t)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)

	// Two failures, then success: 3 requests with the same body.
	rs, got := receiver(t, func(n int) int {
		if n <= 2 {
			return http.StatusInternalServerError
		}
		return http.StatusNoContent
	})
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, rs.URL))
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"retry"}`)
	a, b, c := next(t, got), next(t, got), next(t, got)
	if string(a.body) != string(b.body) || string(b.body) != string(c.body) {
		t.Fatal("a retry must resend the same body")
	}
	none(t, got, 200*time.Millisecond)
	if w := lastStatus(t, ts, admin, h.ID, 204); w["last_error"] != "" {
		t.Fatalf("after a success the error is cleared: %v", w)
	}

	// Always failing: 4 requests, then the failure is recorded.
	rs2, got2 := receiver(t, func(int) int { return http.StatusBadGateway })
	h2 := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, rs2.URL))
	call(t, "PATCH", ts.URL+"/api/webhooks/"+h.ID, admin, `{"enabled":false}`)
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"fail"}`)
	for i := 0; i < 4; i++ {
		next(t, got2)
	}
	none(t, got2, 300*time.Millisecond)
	if w := lastStatus(t, ts, admin, h2.ID, 502); !strings.Contains(fmt.Sprint(w["last_error"]), "502") {
		t.Fatalf("last_error: %v", w)
	}
}

// A redirect is a failure, not followed; a slow URL times out.
func TestWebhookRedirectAndTimeout(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	srv.webhooks.retryDelays = nil
	srv.webhooks.timeout = 200 * time.Millisecond
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)

	target, hit := receiver(t, ok200)
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redir.Close()
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, redir.URL))
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"redirect"}`)
	lastStatus(t, ts, admin, h.ID, 302)
	none(t, hit, 100*time.Millisecond)
	call(t, "DELETE", ts.URL+"/api/webhooks/"+h.ID, admin, "")

	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // the server notices a closed connection only after the body
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	defer close(release)
	h2 := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, slow.URL))
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"slow"}`)
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, out := call(t, "GET", ts.URL+"/api/webhooks", admin, "")
		if strings.Contains(out, h2.ID) && strings.Contains(out, "Timeout") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no timeout recorded: %s", out)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Delivery does not hold up the request, and Close ends a delivery in progress.
func TestWebhookCloseDoesNotWait(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	srv.webhooks.timeout = time.Minute
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	started := make(chan struct{}, 1)
	ended := make(chan struct{})
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		started <- struct{}{}
		<-r.Context().Done()
		close(ended)
	}))
	defer hang.Close()
	createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, hang.URL))

	begin := time.Now()
	if code, _ := call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"x"}`); code != http.StatusCreated {
		t.Fatal(code)
	}
	if d := time.Since(begin); d > 2*time.Second {
		t.Fatalf("the request waited %v for the webhook", d)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("delivery never started")
	}
	done := make(chan struct{})
	go func() { srv.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close waited for the delivery")
	}
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not cancel the delivery in progress")
	}
}

// When the queue is full, the event is dropped and the webhook says so.
func TestWebhookQueueFull(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	srv.webhooks.queueSize = 1
	srv.webhooks.retryDelays = nil
	srv.webhooks.timeout = 10 * time.Second // the drop, not the timeout, is the last result
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	release := make(chan struct{})
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // the server notices a closed connection only after the body
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer hang.Close()
	defer close(release)
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, hang.URL))
	for i := 0; i < 5; i++ {
		call(t, "POST", ts.URL+"/api/issues", admin, fmt.Sprintf(`{"project_ref":"DEV","title":"t%d"}`, i))
	}
	var out string
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, out = call(t, "GET", ts.URL+"/api/webhooks/"+h.ID, admin, ""); strings.Contains(out, "dropped") {
			return
		}
	}
	t.Fatalf("want a dropped-event error, got %s", out)
}

// Only signed-in admins manage webhooks; the secret is shown once.
func TestWebhookAccess(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	rs, got := receiver(t, ok200)
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, rs.URL))

	if _, err := srv.store.CreateUserDirect("dev@velo.dev", "Dev", "devpass1", "member"); err != nil {
		t.Fatal(err)
	}
	_, body := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"dev@velo.dev","password":"devpass1"}`)
	member := sessionOf(t, body)
	_, tokBody := call(t, "POST", ts.URL+"/api/tokens", admin, `{"name":"agent"}`)
	var tok struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal([]byte(tokBody), &tok)

	for _, who := range []struct {
		name, bearer string
		want         int
	}{
		{"nobody", "", http.StatusUnauthorized},
		{"member", member, http.StatusForbidden},
		{"admin's API token", tok.Token, http.StatusForbidden},
	} {
		for _, rq := range []struct{ method, path, body string }{
			{"GET", "/api/webhooks", ""},
			{"GET", "/api/webhooks/" + h.ID, ""},
			{"POST", "/api/webhooks", `{"url":"https://example.com"}`},
			{"PATCH", "/api/webhooks/" + h.ID, `{"enabled":false}`},
			{"DELETE", "/api/webhooks/" + h.ID, ""},
			{"POST", "/api/webhooks/" + h.ID + "/test", ""},
		} {
			if code, out := call(t, rq.method, ts.URL+rq.path, who.bearer, rq.body); code != who.want {
				t.Errorf("%s %s %s: want %d, got %d %s", who.name, rq.method, rq.path, who.want, code, out)
			}
		}
	}

	for _, path := range []string{"/api/webhooks", "/api/webhooks/" + h.ID} {
		_, out := call(t, "GET", ts.URL+path, admin, "")
		if strings.Contains(out, h.Secret) || strings.Contains(out, `"secret"`) {
			t.Fatalf("GET %s shows the secret: %s", path, out)
		}
	}
	_, out := call(t, "PATCH", ts.URL+"/api/webhooks/"+h.ID, admin, `{"url":"`+rs.URL+`/v2"}`)
	if strings.Contains(out, h.Secret) {
		t.Fatalf("PATCH shows the secret: %s", out)
	}
	if code, out := call(t, "POST", ts.URL+"/api/webhooks", admin, `{"url":"ftp://example.com"}`); code != http.StatusBadRequest {
		t.Fatalf("bad url: %d %s", code, out)
	}

	// Send test event: one signed webhook.test, the result in the reply.
	code, out := call(t, "POST", ts.URL+"/api/webhooks/"+h.ID+"/test", admin, "")
	if code != http.StatusOK || !strings.Contains(out, `"status":200`) {
		t.Fatalf("test: %d %s", code, out)
	}
	r := next(t, got)
	if r.header.Get("X-Velo-Event") != "webhook.test" || r.header.Get("X-Velo-Signature") != sign(h.Secret, r.body) {
		t.Fatalf("test delivery: %v %s", r.header, r.body)
	}
	if code, _ := call(t, "POST", ts.URL+"/api/webhooks/missing/test", admin, ""); code != http.StatusNotFound {
		t.Fatalf("test missing: %d", code)
	}
	if code, _ := call(t, "DELETE", ts.URL+"/api/webhooks/"+h.ID, admin, ""); code != http.StatusOK {
		t.Fatalf("delete: %d", code)
	}
	if code, _ := call(t, "DELETE", ts.URL+"/api/webhooks/"+h.ID, admin, ""); code != http.StatusNotFound {
		t.Fatalf("delete twice: %d", code)
	}
}

// A hanging URL does not hold up delivery to the other webhooks.
func TestWebhookSlowHookDoesNotBlockOthers(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	srv.webhooks.timeout = 10 * time.Second
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	release := make(chan struct{})
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer hang.Close()
	defer close(release)
	createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, hang.URL)) // first, so a single queue would try it first
	rs, got := receiver(t, ok200)
	createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, rs.URL))

	for i := 0; i < 3; i++ {
		call(t, "POST", ts.URL+"/api/issues", admin, fmt.Sprintf(`{"project_ref":"DEV","title":"t%d"}`, i))
	}
	for i := 0; i < 3; i++ {
		select {
		case <-got:
		case <-time.After(2 * time.Second):
			t.Fatalf("delivery %d to the healthy webhook waited on the hanging one", i+1)
		}
	}
}

// Deleting a project removes its webhooks from the delivery side too.
func TestWebhookGoesWithProject(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	rs, got := receiver(t, ok200)
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q,"project":"DEV"}`, rs.URL))
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"t"}`)
	next(t, got) // the webhook's worker is running
	if c, b := call(t, "DELETE", ts.URL+"/api/projects/DEV", admin, ""); c != http.StatusOK {
		t.Fatalf("delete project: %d %s", c, b)
	}
	srv.webhooks.mu.Lock()
	_, queued := srv.webhooks.queues[h.ID]
	srv.webhooks.mu.Unlock()
	if srv.webhooks.target(h.ID) != nil || queued {
		t.Fatal("a deleted project's webhook is still a delivery target")
	}
}

// Concurrent changes leave the cached list equal to the database.
func TestWebhookConcurrentReload(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	var ids []string
	for i := 0; i < 4; i++ {
		ids = append(ids, createHook(t, ts, admin, fmt.Sprintf(`{"url":"http://127.0.0.1:1/h%d"}`, i)).ID)
	}
	for round := 0; round < 20; round++ {
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				call(t, "PATCH", ts.URL+"/api/webhooks/"+ids[i%len(ids)], admin, fmt.Sprintf(`{"enabled":%v}`, (i+round)%3 != 0))
			}(i)
		}
		wg.Wait()
		want, err := srv.store.WebhookTargets()
		if err != nil {
			t.Fatal(err)
		}
		srv.webhooks.mu.Lock()
		cached := srv.webhooks.targets
		srv.webhooks.mu.Unlock()
		if fmt.Sprint(cached) != fmt.Sprint(want) {
			t.Fatalf("round %d: cached targets %v, database %v", round, cached, want)
		}
	}
}

// A long error is cut to 500 bytes without splitting a character.
func TestWebhookErrorTruncation(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	h := createHook(t, ts, admin, `{"url":"http://127.0.0.1:1/x"}`)
	srv.webhooks.record(h.ID, 0, errors.New(strings.Repeat("a", 499)+strings.Repeat("é", 10)))
	got, err := srv.store.GetWebhook(h.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(got.LastError) || got.LastError != strings.Repeat("a", 499) {
		t.Fatalf("last_error %q", got.LastError)
	}
}
