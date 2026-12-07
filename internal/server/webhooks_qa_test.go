package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/web"
)

// qaWHDo is call without *testing.T, for use inside receiver handlers.
func qaWHDo(method, url, bearer, body string) (int, string, error) {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, _ := http.NewRequest(method, url, rd)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), nil
}

// qaWHWorkers counts goroutines running a webhook worker or recording a drop.
func qaWHWorkers() int {
	buf := make([]byte, 8<<20)
	n := runtime.Stack(buf, true)
	s := string(buf[:n])
	return strings.Count(s, "(*webhooks).work(") + strings.Count(s, "(*webhooks).record(")
}

// qaWaitWorkers polls until at most max webhook goroutines remain.
func qaWaitWorkers(t *testing.T, max int, what string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for qaWHWorkers() > max {
		if time.Now().After(deadline) {
			t.Fatalf("%s: %d webhook goroutines still running, want <= %d", what, qaWHWorkers(), max)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func qaGetHook(t *testing.T, ts *httptest.Server, admin, id string) map[string]any {
	t.Helper()
	code, out := call(t, "GET", ts.URL+"/api/webhooks/"+id, admin, "")
	if code != http.StatusOK {
		t.Fatalf("get webhook %s: %d %s", id, code, out)
	}
	var w map[string]any
	if err := json.Unmarshal([]byte(out), &w); err != nil {
		t.Fatal(err)
	}
	return w
}

// qaWaitHook polls GET /api/webhooks/{id} until ok returns true.
func qaWaitHook(t *testing.T, ts *httptest.Server, admin, id string, ok func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		w := qaGetHook(t, ts, admin, id)
		if ok(w) {
			return w
		}
		if time.Now().After(deadline) {
			t.Fatalf("webhook never reached the expected state: %v", w)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

type qaEnvelope struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
	SentAt  time.Time       `json:"sent_at"`
}

func qaCompact(t *testing.T, b []byte) string {
	t.Helper()
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil {
		t.Fatalf("compact %s: %v", b, err)
	}
	return buf.String()
}

func qaIssueID(t *testing.T, out string) string {
	t.Helper()
	var v struct {
		ID         string `json:"id"`
		Identifier string `json:"identifier"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil || v.ID == "" {
		t.Fatalf("no id in %s", out)
	}
	return v.ID
}

func qaMust(t *testing.T, want int, method, url, bearer, body string) string {
	t.Helper()
	code, out := call(t, method, url, bearer, body)
	if code != want {
		t.Fatalf("%s %s: want %d, got %d %s", method, url, want, code, out)
	}
	return out
}

// QA #8: every issue and comment mutation path (create, edit, move, link,
// unlink, claim, checklist, comment create/edit/delete, GitHub inbound
// comment and close, delete) reaches the webhook with the exact SSE payload,
// in the same order, signed over the exact bytes; nothing else is sent.
func TestQAWebhookEveryMutationMatchesSSE(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	const ghSecret = "gh-secret"
	srv.GitHubWebhookSecret = ghSecret
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	rs, got := receiver(t, ok200)
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, rs.URL))

	sse, unsub := srv.hub.Subscribe("", nil)
	defer unsub()

	a := qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"A","description":"- [ ] one\n- [ ] two"}`)
	_ = qaIssueID(t, a)
	qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"B"}`)
	qaMust(t, 200, "PATCH", ts.URL+"/api/issues/DEV-1", admin, `{"title":"A2","priority":2}`)
	var states []struct {
		ID       string `json:"id"`
		Category string `json:"category"`
	}
	_ = json.Unmarshal([]byte(qaMust(t, 200, "GET", ts.URL+"/api/projects/DEV/states", admin, "")), &states)
	var started string
	for _, s := range states {
		if s.Category == "started" {
			started = s.ID
		}
	}
	if started == "" {
		t.Fatalf("no started state in %v", states)
	}
	qaMust(t, 200, "PATCH", ts.URL+"/api/issues/DEV-1", admin, fmt.Sprintf(`{"state_id":%q}`, started)) // move
	qaMust(t, 201, "POST", ts.URL+"/api/issues/DEV-1/links", admin, `{"kind":"blocks","target":"DEV-2"}`)
	qaMust(t, 200, "DELETE", ts.URL+"/api/issues/DEV-1/links/DEV-2", admin, "")
	qaMust(t, 200, "POST", ts.URL+"/api/issues/DEV-2/claim", admin, "")
	qaMust(t, 200, "POST", ts.URL+"/api/issues/DEV-1/checklist", admin, `{"item":"one"}`)
	cm := qaMust(t, 201, "POST", ts.URL+"/api/issues/DEV-1/comments", admin, `{"body":"hello <b>é "}`)
	cmID := qaIssueID(t, cm)
	qaMust(t, 200, "PATCH", ts.URL+"/api/comments/"+cmID, admin, `{"body":"edited"}`)
	qaMust(t, 200, "DELETE", ts.URL+"/api/comments/"+cmID, admin, "")

	push := `{"ref":"refs/heads/main","repository":{"default_branch":"main"},"commits":[
		{"id":"abc1234def","message":"Fixes DEV-1","url":"https://github.com/o/r/commit/abc1234def","author":{"name":"Dev","email":"dev@velo.dev"}}]}`
	req, _ := http.NewRequest("POST", ts.URL+"/api/webhooks/github", strings.NewReader(push))
	req.Header.Set("X-GitHub-Event", "push")
	req.Header.Set("X-Hub-Signature-256", sign(ghSecret, []byte(push)))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		t.Fatalf("github push: %d", resp.StatusCode)
	}
	qaMust(t, 200, "DELETE", ts.URL+"/api/issues/DEV-2", admin, "")

	// Non-issue events in between are not sent.
	qaMust(t, 201, "POST", ts.URL+"/api/projects/DEV/labels", admin, `{"name":"qa-label","color":"#ff0000"}`)
	qaMust(t, 200, "PATCH", ts.URL+"/api/projects/DEV", admin, `{"name":"Dev 2"}`)

	// The SSE side: every issue./comment. event in order.
	var want []Event
	seen := map[string]bool{}
drain:
	for {
		select {
		case ev := <-sse:
			seen[ev.Type] = true
			if strings.HasPrefix(ev.Type, "issue.") || strings.HasPrefix(ev.Type, "comment.") {
				want = append(want, ev)
			}
		default:
			break drain
		}
	}
	for _, typ := range []string{"issue.created", "issue.updated", "issue.deleted", "comment.created", "comment.updated", "comment.deleted"} {
		if !seen[typ] {
			t.Errorf("the scenario produced no %s on SSE", typ)
		}
	}
	for i, ev := range want {
		r := next(t, got)
		if r.header.Get("X-Velo-Signature") != sign(h.Secret, r.body) {
			t.Fatalf("delivery %d (%s): bad signature", i, ev.Type)
		}
		var env qaEnvelope
		dec := json.NewDecoder(bytes.NewReader(r.body))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&env); err != nil {
			t.Fatalf("delivery %d: body %s: %v", i, r.body, err)
		}
		if env.Type != ev.Type || r.header.Get("X-Velo-Event") != ev.Type {
			t.Fatalf("delivery %d: type %q / header %q, SSE had %q", i, env.Type, r.header.Get("X-Velo-Event"), ev.Type)
		}
		if env.SentAt.IsZero() || env.SentAt.Location() != time.UTC {
			t.Errorf("delivery %d: sent_at %v", i, env.SentAt)
		}
		sseJSON, err := json.Marshal(ev.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if qaCompact(t, env.Payload) != qaCompact(t, sseJSON) {
			t.Fatalf("delivery %d (%s): payload differs from SSE\nwebhook: %s\nsse:     %s", i, ev.Type, env.Payload, sseJSON)
		}
	}
	// Marker: the next delivery is this one, so nothing else was queued.
	qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"marker"}`)
	if r := next(t, got); !strings.Contains(string(r.body), `"marker"`) {
		t.Fatalf("an extra delivery was sent: %s %s", r.header.Get("X-Velo-Event"), r.body)
	}
}

// QA #8: scoping. A project webhook gets only its project; a global one gets
// everything, including events whose project is unknown ("?"), which a
// project webhook must never get. A project-restricted token's mutations are
// delivered too. Uses marker events instead of waiting.
func TestQAWebhookScopingHiddenAndRestricted(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"OPS","name":"Ops"}`)
	dev, err := srv.store.GetProject("DEV")
	if err != nil {
		t.Fatal(err)
	}
	ops, err := srv.store.GetProject("OPS")
	if err != nil {
		t.Fatal(err)
	}

	grs, gGot := receiver(t, ok200)
	drs, dGot := receiver(t, ok200)
	ors, oGot := receiver(t, ok200)
	createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, grs.URL))
	createHook(t, ts, admin, fmt.Sprintf(`{"url":%q,"project":"dev"}`, drs.URL))
	createHook(t, ts, admin, fmt.Sprintf(`{"url":%q,"project":%q}`, ors.URL, ops.ID)) // by ID

	tokOut := qaMust(t, 201, "POST", ts.URL+"/api/tokens", admin, `{"name":"dev","projects":["DEV"]}`)
	tok := between(tokOut, `"token":"`, `"`)
	qaMust(t, 201, "POST", ts.URL+"/api/issues", tok, `{"project_ref":"DEV","title":"by-token"}`)
	for _, ch := range []chan hookReq{gGot, dGot} {
		if r := next(t, ch); !strings.Contains(string(r.body), "by-token") {
			t.Fatalf("restricted token's issue: %s", r.body)
		}
	}

	// User events (project "") and the hidden project "?".
	if _, err = srv.store.CreateUserDirect("x@velo.dev", "X", "password1", "member"); err != nil {
		t.Fatal(err)
	}
	srv.hub.Broadcast("user.created", "", map[string]string{"id": "u-x"})
	srv.hub.Broadcast("comment.deleted", hiddenProject, map[string]string{"id": "hidden-c", "issue_id": "gone"})
	srv.hub.Broadcast("issue.updated", ops.ID, map[string]string{"id": "ops-marker"})
	srv.hub.Broadcast("issue.updated", dev.ID, map[string]string{"id": "dev-marker"})

	if r := next(t, gGot); !strings.Contains(string(r.body), "hidden-c") {
		t.Fatalf("global hook: want the hidden-project event first, got %s", r.body)
	}
	if r := next(t, gGot); !strings.Contains(string(r.body), "ops-marker") {
		t.Fatalf("global hook: %s", r.body)
	}
	if r := next(t, gGot); !strings.Contains(string(r.body), "dev-marker") {
		t.Fatalf("global hook: %s", r.body)
	}
	if r := next(t, dGot); !strings.Contains(string(r.body), "dev-marker") {
		t.Fatalf("DEV hook got another project's or a hidden event: %s", r.body)
	}
	if r := next(t, oGot); !strings.Contains(string(r.body), "ops-marker") {
		t.Fatalf("OPS hook got another project's or a hidden event: %s", r.body)
	}
}

// QA #8: failure modes are recorded and retried, never followed or hung on.
func TestQAWebhookFailureModes(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	srv.webhooks.retryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	srv.webhooks.timeout = 300 * time.Millisecond
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)

	// Only one hook is enabled per subtest, so each event goes to one URL.
	only := func(id string) {
		_, out := call(t, "GET", ts.URL+"/api/webhooks", admin, "")
		var list []map[string]any
		_ = json.Unmarshal([]byte(out), &list)
		for _, w := range list {
			if w["id"] != id && w["enabled"] == true {
				qaMust(t, 200, "PATCH", ts.URL+"/api/webhooks/"+w["id"].(string), admin, `{"enabled":false}`)
			}
		}
	}
	issue := func(title string) {
		qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, fmt.Sprintf(`{"project_ref":"DEV","title":%q}`, title))
	}

	t.Run("redirects are retried and never followed", func(t *testing.T) {
		target, hit := receiver(t, ok200)
		for _, code := range []int{301, 302, 303, 307, 308} {
			var n atomic.Int32
			redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n.Add(1)
				http.Redirect(w, r, target.URL, code)
			}))
			h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, redir.URL))
			only(h.ID)
			issue(fmt.Sprintf("redir-%d", code))
			w := qaWaitHook(t, ts, admin, h.ID, func(w map[string]any) bool { return n.Load() == 4 && w["last_status"] == float64(code) })
			if !strings.Contains(fmt.Sprint(w["last_error"]), fmt.Sprint(code)) {
				t.Errorf("%d: last_error %v", code, w["last_error"])
			}
			redir.Close()
		}
		none(t, hit, 100*time.Millisecond)
	})

	t.Run("connection refused, userinfo password not recorded", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		l.Close()
		h := createHook(t, ts, admin, fmt.Sprintf(`{"url":"http://alice:hunter2@%s/x"}`, addr))
		only(h.ID)
		issue("refused")
		w := qaWaitHook(t, ts, admin, h.ID, func(w map[string]any) bool { return w["last_delivery_at"] != nil })
		if w["last_status"] != float64(0) || w["last_error"] == "" {
			t.Fatalf("refused: %v", w)
		}
		if strings.Contains(fmt.Sprint(w["last_error"]), "hunter2") {
			t.Errorf("last_error shows the URL password: %v", w["last_error"])
		}
	})

	t.Run("huge response bodies do not hang delivery", func(t *testing.T) {
		for _, code := range []int{200, 500} {
			big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(code)
				chunk := bytes.Repeat([]byte("x"), 1<<20)
				for i := 0; i < 50; i++ {
					if _, err := w.Write(chunk); err != nil {
						return
					}
				}
			}))
			h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, big.URL))
			only(h.ID)
			issue(fmt.Sprintf("big-%d", code))
			w := qaWaitHook(t, ts, admin, h.ID, func(w map[string]any) bool { return w["last_status"] == float64(code) })
			if (code == 200) != (w["last_error"] == "") {
				t.Errorf("%d: last_error %v", code, w["last_error"])
			}
			big.Close()
		}
	})

	t.Run("timeouts are retried", func(t *testing.T) {
		var n atomic.Int32
		release := make(chan struct{})
		slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}))
		defer slow.Close()
		defer close(release)
		h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, slow.URL))
		only(h.ID)
		issue("slow")
		qaWaitHook(t, ts, admin, h.ID, func(w map[string]any) bool { return n.Load() >= 4 && w["last_error"] != "" })
		if got := n.Load(); got != 4 {
			t.Fatalf("attempts: %d, want 4", got)
		}
	})

	t.Run("very long error text is cut", func(t *testing.T) {
		// A URL near the 2000-character limit makes a long error message.
		l, _ := net.Listen("tcp", "127.0.0.1:0")
		addr := l.Addr().String()
		l.Close()
		u := "http://" + addr + "/" + strings.Repeat("é", 900)
		h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, u))
		only(h.ID)
		issue("long")
		w := qaWaitHook(t, ts, admin, h.ID, func(w map[string]any) bool { return w["last_delivery_at"] != nil })
		if len(fmt.Sprint(w["last_error"])) > 600 {
			t.Errorf("last_error is %d bytes", len(fmt.Sprint(w["last_error"])))
		}
	})
}

// QA #8: a retry goes to the URL set between attempts, with the same body and
// a signature from the unchanged secret.
func TestQAWebhookURLChangeBetweenRetries(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	srv.webhooks.retryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	bSrv, bGot := receiver(t, ok200)
	var id atomic.Value
	firstBody := make(chan []byte, 4)
	patchErr := make(chan error, 4)
	aSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		firstBody <- b
		code, out, err := qaWHDo("PATCH", ts.URL+"/api/webhooks/"+id.Load().(string), admin, fmt.Sprintf(`{"url":%q}`, bSrv.URL+"/moved"))
		if err == nil && code != 200 {
			err = fmt.Errorf("patch: %d %s", code, out)
		}
		patchErr <- err
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer aSrv.Close()
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, aSrv.URL))
	id.Store(h.ID)
	qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"moving"}`)
	var a []byte
	select {
	case a = <-firstBody:
	case <-time.After(5 * time.Second):
		t.Fatal("no first attempt")
	}
	if err := <-patchErr; err != nil {
		t.Fatal(err)
	}
	r := next(t, bGot)
	if !bytes.Equal(r.body, a) {
		t.Fatalf("retry body differs:\n%s\n%s", a, r.body)
	}
	if r.header.Get("X-Velo-Signature") != sign(h.Secret, r.body) {
		t.Fatal("retry to the new URL is not signed with the webhook's secret")
	}
	qaWaitHook(t, ts, admin, h.ID, func(w map[string]any) bool { return w["last_status"] == float64(200) && w["last_error"] == "" })
}

// QA #8: deleting a webhook while its delivery is in flight records nothing,
// retries nothing and stops its worker.
func TestQAWebhookDeleteDuringDelivery(t *testing.T) {
	base := qaWHWorkers()
	ts, srv, admin := webhookServer(t)
	srv.webhooks.retryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	var id atomic.Value
	var n atomic.Int32
	done := make(chan error, 8)
	rs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if n.Add(1) == 1 {
			code, out, err := qaWHDo("DELETE", ts.URL+"/api/webhooks/"+id.Load().(string), admin, "")
			if err == nil && code != 200 {
				err = fmt.Errorf("delete: %d %s", code, out)
			}
			done <- err
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer rs.Close()
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, rs.URL))
	id.Store(h.ID)
	qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"x"}`)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no delivery")
	}
	qaWaitWorkers(t, base, "after delete")
	if got := n.Load(); got != 1 {
		t.Fatalf("a deleted webhook got %d requests", got)
	}
	if code, _ := call(t, "GET", ts.URL+"/api/webhooks/"+h.ID, admin, ""); code != http.StatusNotFound {
		t.Fatalf("deleted webhook: %d", code)
	}
}

// QA #8: disabling a webhook while its delivery is in flight cancels it
// without recording; re-enabling starts a fresh worker for new events only.
func TestQAWebhookDisableDuringDeliveryAndReenable(t *testing.T) {
	ts, _, admin := webhookServer(t)
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	var id atomic.Value
	var n atomic.Int32
	got := make(chan string, 16)
	errs := make(chan error, 8)
	rs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if n.Add(1) == 1 {
			code, out, err := qaWHDo("PATCH", ts.URL+"/api/webhooks/"+id.Load().(string), admin, `{"enabled":false}`)
			if err == nil && code != 200 {
				err = fmt.Errorf("disable: %d %s", code, out)
			}
			errs <- err
		}
		got <- string(b)
	}))
	defer rs.Close()
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, rs.URL))
	id.Store(h.ID)
	qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"first"}`)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	<-got
	// Disabled: these are not queued anywhere.
	qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"while-off"}`)
	if w := qaGetHook(t, ts, admin, h.ID); w["enabled"] != false {
		t.Fatalf("not disabled: %v", w)
	}
	qaMust(t, 200, "PATCH", ts.URL+"/api/webhooks/"+h.ID, admin, `{"enabled":true}`)
	qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"after-on"}`)
	select {
	case b := <-got:
		if !strings.Contains(b, "after-on") {
			t.Fatalf("after re-enabling, got %s", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no delivery after re-enabling")
	}
	w := qaWaitHook(t, ts, admin, h.ID, func(w map[string]any) bool { return w["last_status"] == float64(200) })
	if w["last_error"] != "" {
		t.Fatalf("%v", w)
	}
}

// QA #8: a retry that comes due after the webhook was disabled is dropped.
func TestQAWebhookDisableDuringBackoff(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	srv.webhooks.retryDelays = []time.Duration{300 * time.Millisecond, 300 * time.Millisecond, 300 * time.Millisecond}
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	var id atomic.Value
	var n atomic.Int32
	errs := make(chan error, 8)
	rs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusInternalServerError)
		w.(http.Flusher).Flush()
		if n.Add(1) == 1 {
			code, out, err := qaWHDo("PATCH", ts.URL+"/api/webhooks/"+id.Load().(string), admin, `{"enabled":false}`)
			if err == nil && code != 200 {
				err = fmt.Errorf("disable: %d %s", code, out)
			}
			errs <- err
		}
	}))
	defer rs.Close()
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, rs.URL))
	id.Store(h.ID)
	qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"x"}`)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // several retry delays: a negative check needs a wait
	if got := n.Load(); got != 1 {
		t.Fatalf("a disabled webhook got %d attempts", got)
	}
}

// QA #8: many webhooks and a burst. A hanging webhook drops events once its
// queue is full and says so; the healthy ones get every event in order and
// record no error.
func TestQAWebhookBurstManyHooks(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	srv.webhooks.queueSize = 40
	srv.webhooks.retryDelays = nil
	srv.webhooks.timeout = time.Minute
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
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
	hung := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, hang.URL))

	const hooks, events = 8, 60
	type healthy struct {
		id  string
		got chan hookReq
	}
	var hs []healthy
	for i := 0; i < hooks; i++ {
		got := make(chan hookReq, events+10)
		rs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			got <- hookReq{header: r.Header.Clone(), body: b}
		}))
		t.Cleanup(rs.Close)
		hs = append(hs, healthy{createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, rs.URL)).ID, got})
	}
	for i := 0; i < events; i++ {
		qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, fmt.Sprintf(`{"project_ref":"DEV","title":"burst-%03d"}`, i))
	}
	for _, h := range hs {
		for i := 0; i < events; i++ {
			r := next(t, h.got)
			if !strings.Contains(string(r.body), fmt.Sprintf(`"burst-%03d"`, i)) {
				t.Fatalf("hook %s delivery %d out of order: %s", h.id, i, r.body)
			}
		}
		w := qaWaitHook(t, ts, admin, h.id, func(w map[string]any) bool { return w["last_status"] == float64(200) })
		if w["last_error"] != "" {
			t.Errorf("healthy hook recorded %v", w["last_error"])
		}
	}
	qaWaitHook(t, ts, admin, hung.ID, func(w map[string]any) bool {
		return strings.Contains(fmt.Sprint(w["last_error"]), "queue full")
	})
}

// QA #8: admins edit, delete and add webhooks concurrently while events flow
// (run with -race). Afterwards the delivery side matches the database and
// every deleted or disabled webhook's worker is gone.
func TestQAWebhookConcurrentEditsDuringDelivery(t *testing.T) {
	base := qaWHWorkers()
	ts, srv, admin := webhookServer(t)
	srv.webhooks.retryDelays = []time.Duration{time.Millisecond}
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"OPS","name":"Ops"}`)
	var hits atomic.Int32
	rs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if hits.Add(1)%3 == 0 {
			w.WriteHeader(500)
		}
	}))
	defer rs.Close()
	var ids []string
	for i := 0; i < 6; i++ {
		ids = append(ids, createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, rs.URL+fmt.Sprint("/h", i))).ID)
	}
	var wg sync.WaitGroup
	errs := make(chan string, 1000)
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				proj := []string{"DEV", "OPS"}[i%2]
				if code, out, err := qaWHDo("POST", ts.URL+"/api/issues", admin, fmt.Sprintf(`{"project_ref":%q,"title":"c%d-%d"}`, proj, g, i)); err != nil || code != 201 {
					errs <- fmt.Sprint("issue: ", code, out, err)
				}
			}
		}(g)
	}
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 15; i++ {
				id := ids[(g+i)%len(ids)]
				var body string
				switch i % 4 {
				case 0:
					body = `{"enabled":false}`
				case 1:
					body = `{"enabled":true}`
				case 2:
					body = fmt.Sprintf(`{"project":%q}`, []string{"DEV", "OPS", ""}[i%3])
				case 3:
					body = fmt.Sprintf(`{"url":%q}`, rs.URL+fmt.Sprint("/e", g, i))
				}
				if code, out, err := qaWHDo("PATCH", ts.URL+"/api/webhooks/"+id, admin, body); err != nil || code != 200 {
					errs <- fmt.Sprint("patch: ", code, out, err)
				}
			}
		}(g)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			code, out, err := qaWHDo("POST", ts.URL+"/api/webhooks", admin, fmt.Sprintf(`{"url":%q}`, rs.URL+"/tmp"))
			if err != nil || code != 201 {
				errs <- fmt.Sprint("create: ", code, out, err)
				continue
			}
			id := between(out, `"id":"`, `"`)
			_, _, _ = qaWHDo("POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"tmp"}`)
			if code, out, err := qaWHDo("DELETE", ts.URL+"/api/webhooks/"+id, admin, ""); err != nil || code != 200 {
				errs <- fmt.Sprint("delete: ", code, out, err)
			}
		}
	}()
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	want, err := srv.store.WebhookTargets()
	if err != nil {
		t.Fatal(err)
	}
	srv.webhooks.mu.Lock()
	cached := fmt.Sprint(srv.webhooks.targets)
	for id := range srv.webhooks.queues {
		if srv.webhooks.targetLocked(id) == nil {
			t.Errorf("worker for webhook %s that is no longer a target", id)
		}
	}
	srv.webhooks.mu.Unlock()
	if cached != fmt.Sprint(want) {
		t.Fatalf("cached targets %s, database %v", cached, want)
	}
	srv.Close()
	qaWaitWorkers(t, base, "after Close")
}

// QA #8: Close during a delivery, with a retry pending and events queued,
// stops every worker (no goroutine leak); events after Close start nothing.
func TestQAWebhookCloseStopsEverything(t *testing.T) {
	base := qaWHWorkers()
	ts, srv, admin := webhookServer(t)
	srv.webhooks.timeout = time.Minute
	srv.webhooks.retryDelays = []time.Duration{200 * time.Millisecond, 200 * time.Millisecond, 200 * time.Millisecond}
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	started := make(chan struct{}, 8)
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		started <- struct{}{}
		<-r.Context().Done()
	}))
	defer hang.Close()
	var failHits atomic.Int32
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		failHits.Add(1)
		w.WriteHeader(500)
	}))
	defer fail.Close()
	okSrv, okGot := receiver(t, ok200)
	createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, hang.URL))
	failHook := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, fail.URL))
	createHook(t, ts, admin, fmt.Sprintf(`{"url":%q}`, okSrv.URL))
	for i := 0; i < 5; i++ {
		qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, fmt.Sprintf(`{"project_ref":"DEV","title":"c%d"}`, i))
	}
	<-started
	for i := 0; i < 5; i++ {
		next(t, okGot)
	}
	qaWaitHook(t, ts, admin, failHook.ID, func(w map[string]any) bool { return w["last_status"] == float64(500) })
	if qaWHWorkers() < base+3 {
		t.Fatalf("expected 3 running workers, have %d (base %d)", qaWHWorkers(), base)
	}

	srv.Close()
	qaWaitWorkers(t, base, "after Close")
	hitsAtClose := failHits.Load()
	qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"after-close"}`)
	if qaWHWorkers() > base {
		t.Fatal("an event after Close started a worker")
	}
	none(t, okGot, 300*time.Millisecond)
	// Pending retries (200 ms) came due meanwhile and were dropped.
	if got := failHits.Load(); got != hitsAtClose {
		t.Fatalf("a retry was sent after Close: %d -> %d", hitsAtClose, got)
	}
	srv.Close() // twice is fine
}

// QA #8: authorization beyond the basic matrix: cross-site browser writes
// with the admin cookie, a demoted admin, a disabled admin.
func TestQAWebhookAuthz(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	h := createHook(t, ts, admin, `{"url":"https://example.com/h"}`)

	cookieReq := func(method, path, session string, hdr map[string]string, body string) int {
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: session})
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	writes := []struct{ method, path, body string }{
		{"POST", "/api/webhooks", `{"url":"https://evil.example/h"}`},
		{"PATCH", "/api/webhooks/" + h.ID, `{"url":"https://evil.example/h"}`},
		{"POST", "/api/webhooks/" + h.ID + "/test", ""},
		{"DELETE", "/api/webhooks/" + h.ID, ""},
	}
	for _, hdr := range []map[string]string{{"Sec-Fetch-Site": "cross-site"}, {"Origin": "https://evil.example"}} {
		for _, rq := range writes {
			if code := cookieReq(rq.method, rq.path, admin, hdr, rq.body); code != http.StatusForbidden {
				t.Errorf("cross-site %s %s with %v: %d, want 403", rq.method, rq.path, hdr, code)
			}
		}
	}
	if w := qaGetHook(t, ts, admin, h.ID); w["url"] != "https://example.com/h" {
		t.Fatalf("a cross-site write changed the webhook: %v", w)
	}
	if code := cookieReq("GET", "/api/webhooks", admin, map[string]string{"Sec-Fetch-Site": "same-origin"}, ""); code != http.StatusOK {
		t.Errorf("same-origin cookie read: %d", code)
	}

	second, err := srv.store.CreateUserDirect("admin2@velo.dev", "Admin2", "password123", "admin")
	if err != nil {
		t.Fatal(err)
	}
	_, body := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin2@velo.dev","password":"password123"}`)
	s2 := sessionOf(t, body)
	qaMust(t, 200, "GET", ts.URL+"/api/webhooks", s2, "")
	qaMust(t, 200, "PATCH", ts.URL+"/api/users/"+second.ID, admin, `{"role":"member"}`)
	if code, _ := call(t, "GET", ts.URL+"/api/webhooks", s2, ""); code != http.StatusForbidden {
		t.Errorf("demoted admin: %d, want 403", code)
	}
	qaMust(t, 200, "PATCH", ts.URL+"/api/users/"+second.ID, admin, `{"role":"admin"}`)
	qaMust(t, 200, "PATCH", ts.URL+"/api/users/"+second.ID, admin, `{"disabled":true}`)
	if code, _ := call(t, "POST", ts.URL+"/api/webhooks", s2, `{"url":"https://example.com/x"}`); code != http.StatusUnauthorized {
		t.Errorf("disabled admin: %d, want 401", code)
	}
	if code, _ := call(t, "GET", ts.URL+"/api/webhooks", "vs_bogus", ""); code != http.StatusUnauthorized {
		t.Errorf("bogus session: %d, want 401", code)
	}
}

// QA #8: the secret never leaves the server except in the create reply: not
// in list, get, PATCH, test reply, delete, export, SSE, the delivered body or
// last_error.
func TestQAWebhookSecretNeverLeaks(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	sse, unsub := srv.hub.Subscribe("", nil)
	defer unsub()
	rs, got := receiver(t, func(int) int { return 500 })
	srv.webhooks.retryDelays = nil
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q,"project":"DEV"}`, rs.URL))
	qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"leak?"}`)
	r := next(t, got)
	outs := []string{string(r.body)}
	for _, rq := range []struct{ method, path, body string }{
		{"GET", "/api/webhooks", ""},
		{"GET", "/api/webhooks/" + h.ID, ""},
		{"PATCH", "/api/webhooks/" + h.ID, `{"enabled":false}`},
		{"PATCH", "/api/webhooks/" + h.ID, `{"url":"` + rs.URL + `/v2","project":""}`},
		{"POST", "/api/webhooks/" + h.ID + "/test", ""},
		{"GET", "/api/projects/DEV/export", ""},
		{"GET", "/api/projects/DEV/export?format=csv", ""},
		{"GET", "/api/projects", ""},
	} {
		_, out := call(t, rq.method, ts.URL+rq.path, admin, rq.body)
		outs = append(outs, out)
	}
	next(t, got) // the test delivery
	qaMust(t, 200, "DELETE", ts.URL+"/api/webhooks/"+h.ID, admin, "")
drain:
	for {
		select {
		case ev := <-sse:
			b, _ := json.Marshal(ev)
			outs = append(outs, string(b))
			if strings.HasPrefix(ev.Type, "webhook") {
				t.Errorf("webhook changes are broadcast: %s", b)
			}
		default:
			break drain
		}
	}
	for i, out := range outs {
		if strings.Contains(out, h.Secret) || strings.Contains(out, `"secret"`) {
			t.Errorf("output %d shows the secret: %.300s", i, out)
		}
	}
}

// QA #8: URL validation edge cases through the API, on create and update.
func TestQAWebhookURLValidation(t *testing.T) {
	ts, _, admin := webhookServer(t)
	h := createHook(t, ts, admin, `{"url":"https://example.com/ok"}`)
	long := "https://example.com/" + strings.Repeat("a", 2000-len("https://example.com/"))
	bad := []string{
		``, `   `, `http://`, `https:///p`, `//example.com/x`, `example.com`, `mailto:a@b.c`,
		`file:///etc/passwd`, `javascript:alert(1)`, `ws://example.com`, `gopher://example.com`,
		`http://exa mple.com/`, "http://example.com/\x00", "http://exa\nmple.com", `http://:8080/x`,
		`http://example.com:port/`, `http://[::1/`, long + "a",
	}
	for _, u := range bad {
		body := fmt.Sprintf(`{"url":%q}`, u)
		if code, out := call(t, "POST", ts.URL+"/api/webhooks", admin, body); code != http.StatusBadRequest {
			t.Errorf("create %q: %d %s, want 400", u, code, out)
		}
		if code, out := call(t, "PATCH", ts.URL+"/api/webhooks/"+h.ID, admin, body); code != http.StatusBadRequest {
			t.Errorf("update %q: %d %s, want 400", u, code, out)
		}
	}
	if w := qaGetHook(t, ts, admin, h.ID); w["url"] != "https://example.com/ok" {
		t.Fatalf("a refused update changed the URL: %v", w["url"])
	}
	good := []string{`HTTPS://Example.com/x`, `http://user:pass@example.com/x`, `http://[::1]:8080/x`, `http://127.0.0.1:9/x`, `https://example.com/a?b=c#d`, long, "  https://example.com/trim  "}
	for _, u := range good {
		if code, out := call(t, "POST", ts.URL+"/api/webhooks", admin, fmt.Sprintf(`{"url":%q}`, u)); code != http.StatusCreated {
			t.Errorf("create %q: %d %s, want 201", u, code, out)
		}
	}
	for _, body := range []string{``, `{}`, `{"url":null}`, `{"url":5}`, `{"url":"https://e.com","enabled":"yes"}`, `{"url":"https://e.com","project":"NOPE"}`, `{"url":"https://e.com","project":7}`, `[]`, `{"url":"https://e.com"} {}`} {
		if code, out := call(t, "POST", ts.URL+"/api/webhooks", admin, body); code != http.StatusBadRequest {
			t.Errorf("create body %q: %d %s, want 400", body, code, out)
		}
	}
	for _, body := range []string{`{"enabled":"no"}`, `{"project":"NOPE"}`, `{"url":7}`} {
		if code, out := call(t, "PATCH", ts.URL+"/api/webhooks/"+h.ID, admin, body); code != http.StatusBadRequest {
			t.Errorf("update body %q: %d %s, want 400", body, code, out)
		}
	}
	for _, m := range []string{"GET", "PATCH", "DELETE"} {
		if code, _ := call(t, m, ts.URL+"/api/webhooks/does-not-exist", admin, `{"enabled":true}`); code != http.StatusNotFound {
			t.Errorf("%s unknown id: %d, want 404", m, code)
		}
	}
}

// QA #8: the test action sends exactly one signed webhook.test (no retry),
// also to a disabled webhook, and reports failures in a 200 reply.
func TestQAWebhookTestAction(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	srv.webhooks.retryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	var n atomic.Int32
	got := make(chan hookReq, 10)
	rs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		n.Add(1)
		got <- hookReq{header: r.Header.Clone(), body: b}
		w.WriteHeader(http.StatusTeapot)
	}))
	defer rs.Close()
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q,"enabled":false}`, rs.URL))
	if w := qaGetHook(t, ts, admin, h.ID); w["enabled"] != false {
		t.Fatalf("created with enabled:false: %v", w)
	}
	code, out := call(t, "POST", ts.URL+"/api/webhooks/"+h.ID+"/test", admin, "")
	var res struct {
		Status int    `json:"status"`
		Error  string `json:"error"`
	}
	_ = json.Unmarshal([]byte(out), &res)
	if code != 200 || res.Status != 418 || !strings.Contains(res.Error, "418") {
		t.Fatalf("test reply: %d %s", code, out)
	}
	r := next(t, got)
	var env qaEnvelope
	_ = json.Unmarshal(r.body, &env)
	if env.Type != "webhook.test" || r.header.Get("X-Velo-Signature") != sign(h.Secret, r.body) || qaCompact(t, env.Payload) != fmt.Sprintf(`{"id":%q}`, h.ID) {
		t.Fatalf("test delivery: %v %s", r.header, r.body)
	}
	w := qaGetHook(t, ts, admin, h.ID)
	if w["last_status"] != float64(418) || w["last_delivery_at"] == nil {
		t.Fatalf("test result not recorded: %v", w)
	}
	none(t, got, 200*time.Millisecond)
	if n.Load() != 1 {
		t.Fatalf("test action made %d requests", n.Load())
	}

	// Refused connection: status 0 and an error, still a 200 reply.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	qaMust(t, 200, "PATCH", ts.URL+"/api/webhooks/"+h.ID, admin, fmt.Sprintf(`{"url":"http://%s/"}`, addr))
	code, out = call(t, "POST", ts.URL+"/api/webhooks/"+h.ID+"/test", admin, "")
	_ = json.Unmarshal([]byte(out), &res)
	if code != 200 || res.Status != 0 || res.Error == "" {
		t.Fatalf("refused test: %d %s", code, out)
	}
}

// QA #8: a database made by the previous build (no webhooks table) with data
// opens with the new server, keeps its data and delivers.
func TestQAWebhookOldDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "velo.db")
	st, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateFirstAdmin("admin@velo.dev", "Admin", "password123"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`DROP TABLE webhooks`); err != nil {
		t.Fatal(err)
	}
	st.Close()

	st, err = db.Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	distFS, err := web.DistFS()
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(st, dir, distFS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	_, body := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"admin@velo.dev","password":"password123"}`)
	admin := sessionOf(t, body)
	rs, got := receiver(t, ok200)
	createHook(t, ts, admin, fmt.Sprintf(`{"url":%q,"project":"DEV"}`, rs.URL))
	qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"old-db"}`)
	if r := next(t, got); !strings.Contains(string(r.body), "old-db") {
		t.Fatalf("%s", r.body)
	}
}

// QA #8: a webhook moved to another project (and URL) between attempts must
// not deliver the old project's event: SPEC says a project webhook gets
// "only those of its project". A retry re-reads URL and secret but not scope.
func TestQAWebhookProjectChangeBetweenRetries(t *testing.T) {
	ts, srv, admin := webhookServer(t)
	srv.webhooks.retryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	qaMust(t, 201, "POST", ts.URL+"/api/projects", admin, `{"key":"OPS","name":"Ops"}`)
	opsSrv, opsGot := receiver(t, ok200)
	var id atomic.Value
	errs := make(chan error, 4)
	var n atomic.Int32
	devSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if n.Add(1) == 1 {
			// The admin repurposes the webhook for the OPS team's endpoint.
			code, out, err := qaWHDo("PATCH", ts.URL+"/api/webhooks/"+id.Load().(string), admin,
				fmt.Sprintf(`{"project":"OPS","url":%q}`, opsSrv.URL))
			if err == nil && code != 200 {
				err = fmt.Errorf("patch: %d %s", code, out)
			}
			errs <- err
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer devSrv.Close()
	h := createHook(t, ts, admin, fmt.Sprintf(`{"url":%q,"project":"DEV"}`, devSrv.URL))
	id.Store(h.ID)
	qaMust(t, 201, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"dev-secret-title"}`)
	if err := <-errs; err != nil {
		t.Fatal(err)
	}
	// The retry is due 1 ms after the failed attempt; a negative check needs a wait.
	select {
	case r := <-opsGot:
		t.Fatalf("the webhook, moved to OPS, delivered a DEV event to the OPS URL: %s", r.body)
	case <-time.After(time.Second):
	}
}
