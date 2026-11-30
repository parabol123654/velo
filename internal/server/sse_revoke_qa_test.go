package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA for fix/sse-revoke: each revocation ends exactly the streams of the
// revoked credential.

type qaRevokeEnv struct {
	ts     *httptest.Server
	srv    *Server
	admin  string // admin session
	dev    string // dev (member) session
	devID  string
	adminU string
}

func qaRevokeSetup(t *testing.T) qaRevokeEnv {
	t.Helper()
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	var me struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	_ = json.Unmarshal([]byte(body), &me)
	dev, err := srv.store.CreateUserDirect("dev@velo.dev", "Dev", "devpass12", "member")
	if err != nil {
		t.Fatal(err)
	}
	_, body = call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"dev@velo.dev","password":"devpass12"}`)
	return qaRevokeEnv{ts: ts, srv: srv, admin: admin, dev: sessionOf(t, body), devID: dev.ID, adminU: me.User.ID}
}

func qaMkToken(t *testing.T, ts *httptest.Server, sess, body string) (raw, id string) {
	t.Helper()
	code, b := call(t, "POST", ts.URL+"/api/tokens", sess, body)
	var v struct {
		Token string `json:"token"`
		Meta  struct {
			ID string `json:"id"`
		} `json:"token_meta"`
	}
	if err := json.Unmarshal([]byte(b), &v); err != nil || v.Token == "" {
		t.Fatalf("create token: %d %s", code, b)
	}
	return v.Token, v.Meta.ID
}

func qaLogin(t *testing.T, ts *httptest.Server, email, pw string) string {
	t.Helper()
	_, b := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"`+email+`","password":"`+pw+`"}`)
	return sessionOf(t, b)
}

func qaEventsStatus(t *testing.T, ts *httptest.Server, h http.Header) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
	req.Header = h
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func cookieHdr(sess string) http.Header {
	return http.Header{"Cookie": {sessionCookieName + "=" + sess}}
}

// A member cannot delete the admin's token: 404, and the admin's stream stays.
func TestQARevokeDeleteOtherUsersTokenClosesNothing(t *testing.T) {
	e := qaRevokeSetup(t)
	raw, id := qaMkToken(t, e.ts, e.admin, `{"name":"a"}`)
	st := openStream(t, e.ts, bearer(raw))
	if code, b := call(t, "DELETE", e.ts.URL+"/api/tokens/"+id, e.dev, ""); code != 404 {
		t.Fatalf("member deleting admin token: %d %s", code, b)
	}
	if code, _ := call(t, "DELETE", e.ts.URL+"/api/tokens/nope", e.admin, ""); code != 404 {
		t.Fatalf("unknown token: %d", code)
	}
	if streamEnds(st) {
		t.Fatal("a failed token delete closed the token's stream")
	}
	if qaEventsStatus(t, e.ts, bearer(raw)) != 200 {
		t.Fatal("token no longer works")
	}
}

// Deleting a project-restricted token ends its stream but not another
// restricted token's, a session's or another user's stream; the deleted
// token cannot reconnect.
func TestQARevokeRestrictedTokenOnlyItsStreams(t *testing.T) {
	e := qaRevokeSetup(t)
	call(t, "POST", e.ts.URL+"/api/projects", e.admin, `{"key":"DEV","name":"Dev"}`)
	call(t, "POST", e.ts.URL+"/api/projects", e.admin, `{"key":"OPS","name":"Ops"}`)
	rA, idA := qaMkToken(t, e.ts, e.admin, `{"name":"a","projects":["DEV"]}`)
	rB, _ := qaMkToken(t, e.ts, e.admin, `{"name":"b","projects":["DEV"],"access":"read"}`)
	rDev, _ := qaMkToken(t, e.ts, e.dev, `{"name":"d"}`)

	a1, a2 := openStream(t, e.ts, bearer(rA)), openStream(t, e.ts, bearer(rA))
	b := openStream(t, e.ts, bearer(rB))
	sess := openStream(t, e.ts, cookieHdr(e.admin))
	dv := openStream(t, e.ts, bearer(rDev))

	if code, body := call(t, "DELETE", e.ts.URL+"/api/tokens/"+idA, e.admin, ""); code != 200 {
		t.Fatalf("delete: %d %s", code, body)
	}
	if !streamEnds(a1) || !streamEnds(a2) {
		t.Fatal("a stream of the deleted token is still open")
	}
	if streamEnds(b) || streamEnds(sess) || streamEnds(dv) {
		t.Fatal("deleting one token closed an unrelated stream")
	}
	if code := qaEventsStatus(t, e.ts, bearer(rA)); code != 401 {
		t.Fatalf("deleted token reconnected: %d", code)
	}
}

// The session kept by a password change is read like authentication reads
// it: any-case "Bearer", and a bearer session wins over the cookie.
func TestQARevokePasswordChangeBearerCaseAndCookie(t *testing.T) {
	e := qaRevokeSetup(t)
	s2 := qaLogin(t, e.ts, "admin@velo.dev", "password123")
	s3 := qaLogin(t, e.ts, "admin@velo.dev", "password123")
	tokRaw, _ := qaMkToken(t, e.ts, e.admin, `{"name":"t"}`)

	keepStream := openStream(t, e.ts, http.Header{"Authorization": {"bearer " + e.admin}})
	keepCookie := openStream(t, e.ts, cookieHdr(e.admin))
	s2Cookie := openStream(t, e.ts, cookieHdr(s2))
	s3Bearer := openStream(t, e.ts, http.Header{"Authorization": {"BEARER  " + s3}})
	tok := openStream(t, e.ts, bearer(tokRaw))
	devStream := openStream(t, e.ts, cookieHdr(e.dev))

	// The request carries the admin session as an upper-case bearer and s2 as
	// its cookie: the bearer is what authenticated it, so it is kept.
	req, _ := http.NewRequest("POST", e.ts.URL+"/api/auth/password", strings.NewReader(`{"current_password":"password123","new_password":"password456"}`))
	req.Header.Set("Authorization", "BEARER "+e.admin)
	req.Header.Set("Cookie", sessionCookieName+"="+s2)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("change password: %v %v", err, resp)
	}
	resp.Body.Close()

	if !streamEnds(s2Cookie) || !streamEnds(s3Bearer) {
		t.Fatal("a signed-out session's stream is still open")
	}
	if streamEnds(keepStream) || streamEnds(keepCookie) || streamEnds(tok) || streamEnds(devStream) {
		t.Fatal("password change closed a stream whose credential is still valid")
	}
	for _, h := range []http.Header{cookieHdr(s2), bearer(s3)} {
		if code := qaEventsStatus(t, e.ts, h); code != 401 {
			t.Fatalf("signed-out session reconnected: %d", code)
		}
	}
	if qaEventsStatus(t, e.ts, bearer(e.admin)) != 200 || qaEventsStatus(t, e.ts, bearer(tokRaw)) != 200 {
		t.Fatal("kept credentials no longer work")
	}
}

// A failed password change (wrong current password) closes nothing.
func TestQARevokeFailedPasswordChangeClosesNothing(t *testing.T) {
	e := qaRevokeSetup(t)
	s2 := qaLogin(t, e.ts, "admin@velo.dev", "password123")
	st := openStream(t, e.ts, bearer(s2))
	if code, _ := call(t, "POST", e.ts.URL+"/api/auth/password", e.admin, `{"current_password":"wrong-one","new_password":"password456"}`); code == 200 {
		t.Fatal("wrong current password accepted")
	}
	if streamEnds(st) {
		t.Fatal("a failed password change closed a stream")
	}
}

// Logout: both the cookie and bearer streams of that session end; an empty or
// unknown cookie, and a bearer-only logout (which deletes no session), close
// nothing, in particular not API token streams (which have no session).
func TestQARevokeLogoutEdges(t *testing.T) {
	e := qaRevokeSetup(t)
	s2 := qaLogin(t, e.ts, "admin@velo.dev", "password123")
	tokRaw, _ := qaMkToken(t, e.ts, e.admin, `{"name":"t"}`)
	tok := openStream(t, e.ts, bearer(tokRaw))
	adminStream := openStream(t, e.ts, bearer(e.admin))
	s2Cookie, s2Bearer := openStream(t, e.ts, cookieHdr(s2)), openStream(t, e.ts, bearer(s2))

	logout := func(h http.Header) {
		req, _ := http.NewRequest("POST", e.ts.URL+"/api/auth/logout", nil)
		req.Header = h
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("logout: %v %v", err, resp)
		}
		resp.Body.Close()
	}
	logout(http.Header{"Cookie": {sessionCookieName + "="}})
	logout(cookieHdr("vs_unknown"))
	logout(bearer(e.admin)) // no cookie: nothing is deleted
	if streamEnds(tok) || streamEnds(adminStream) {
		t.Fatal("a logout without that session closed a stream")
	}
	if qaEventsStatus(t, e.ts, bearer(e.admin)) != 200 {
		t.Fatal("bearer-only logout signed the session out without closing its streams")
	}

	logout(cookieHdr(s2))
	if !streamEnds(s2Cookie) || !streamEnds(s2Bearer) {
		t.Fatal("a stream of the logged-out session is still open")
	}
	if streamEnds(tok) || streamEnds(adminStream) {
		t.Fatal("logout closed another credential's stream")
	}
	if code := qaEventsStatus(t, e.ts, cookieHdr(s2)); code != 401 {
		t.Fatalf("logged-out session reconnected: %d", code)
	}
}

// Disabling a user still ends their API token streams too.
func TestQARevokeDisableUserEndsTokenStreams(t *testing.T) {
	e := qaRevokeSetup(t)
	tokRaw, _ := qaMkToken(t, e.ts, e.dev, `{"name":"d"}`)
	st, ss := openStream(t, e.ts, bearer(tokRaw)), openStream(t, e.ts, cookieHdr(e.dev))
	adm := openStream(t, e.ts, bearer(e.admin))
	if code, b := call(t, "PATCH", e.ts.URL+"/api/users/"+e.devID, e.admin, `{"disabled":true}`); code != 200 {
		t.Fatalf("disable: %d %s", code, b)
	}
	if !streamEnds(st) || !streamEnds(ss) {
		t.Fatal("a disabled user's stream is still open")
	}
	if streamEnds(adm) {
		t.Fatal("disabling dev closed the admin's stream")
	}
}

// Hub level: revocation after a slow-client close (and the reverse), and
// concurrent revocations with streams subscribing/unsubscribing, never
// double-close a channel.
func TestQARevokeHubSlowCloseAndConcurrency(t *testing.T) {
	h := NewSSEHub()
	ch, unsub := h.subscribe(sseClient{userID: "u", tokenID: "t1"})
	for i := 0; i < 300; i++ { // overflow: Broadcast closes the stream
		h.Broadcast("x", "", i)
	}
	h.DisconnectToken("t1")
	h.DisconnectUser("u")
	unsub()
	n := 0
	for range ch {
		n++
	}
	if n != 256 {
		t.Fatalf("buffered events before close: %d", n)
	}

	_, unsub2 := h.subscribe(sseClient{userID: "u", session: sessionKey("vs_a")})
	h.DisconnectSession("vs_a")
	h.Broadcast("x", "", 1)
	unsub2()

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				c := sseClient{userID: "u", tokenID: "t", session: ""}
				if g%2 == 0 {
					c = sseClient{userID: "u", session: sessionKey("vs_" + string(rune('a'+g)))}
				}
				ch, un := h.subscribe(c)
				h.Broadcast("x", "", g)
				if g%3 == 0 {
					un()
					un()
				} else {
					go func() {
						for range ch {
						}
					}()
					un()
				}
			}
		}(g)
	}
	for i := 0; i < 2000; i++ {
		h.DisconnectToken("t")
		h.DisconnectSessions("u", "vs_a")
		h.DisconnectSession("vs_c")
		h.DisconnectUser("u")
	}
	close(stop)
	wg.Wait()
}

// Through HTTP: streams keep (re)connecting with a token while it is
// deleted. Once the DELETE has answered and the reconnect loop has seen a
// 401, no stream opened with that token may remain open.
func TestQARevokeConcurrentReconnectWhileDeleting(t *testing.T) {
	e := qaRevokeSetup(t)
	rA, idA := qaMkToken(t, e.ts, e.admin, `{"name":"a"}`)
	rB, _ := qaMkToken(t, e.ts, e.admin, `{"name":"b"}`)

	var mu sync.Mutex
	var aStreams []*bufio.Reader
	var deleted atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/api/events", nil)
				req.Header = bearer(rA)
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					return
				}
				if resp.StatusCode != 200 {
					resp.Body.Close()
					if deleted.Load() {
						return
					}
					continue
				}
				rd := bufio.NewReader(resp.Body)
				rd.ReadString('\n')
				mu.Lock()
				aStreams = append(aStreams, rd)
				mu.Unlock()
			}
		}()
	}
	bStream := openStream(t, e.ts, bearer(rB))
	time.Sleep(200 * time.Millisecond)
	if code, b := call(t, "DELETE", e.ts.URL+"/api/tokens/"+idA, e.admin, ""); code != 200 {
		t.Fatalf("delete: %d %s", code, b)
	}
	deleted.Store(true)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	open := 0
	var ends sync.WaitGroup
	var still atomic.Int32
	for _, rd := range aStreams {
		ends.Add(1)
		go func(rd *bufio.Reader) {
			defer ends.Done()
			if !streamEnds(rd) {
				still.Add(1)
			}
		}(rd)
	}
	ends.Wait()
	open = int(still.Load())
	if open != 0 {
		t.Fatalf("%d of %d streams opened with the deleted token are still open", open, len(aStreams))
	}
	if streamEnds(bStream) {
		t.Fatal("token B's stream was closed")
	}
}

// A request authenticated just before its credential is revoked, but
// subscribed just after, must not get a stream that outlives the revocation.
// Simulated directly: the hub serves a request whose token was already
// deleted (and DisconnectToken already ran).
func TestQARevokeStreamSubscribedAfterRevocation(t *testing.T) {
	e := qaRevokeSetup(t)
	rawA, idA := qaMkToken(t, e.ts, e.admin, `{"name":"a"}`)
	rawB, idB := qaMkToken(t, e.ts, e.admin, `{"name":"b"}`)
	u, err := e.srv.store.GetUserBySession(e.admin)
	if err != nil {
		t.Fatal(err)
	}
	// serve runs the hub on a request that passed authentication with raw
	// (id) and reports how long the stream stayed open and its status.
	serve := func(raw, id string) (time.Duration, int) {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		ctx = context.WithValue(ctx, userCtxKey, u)
		ctx = context.WithValue(ctx, tokenCtxKey, &db.APIToken{ID: id})
		req := httptest.NewRequest("GET", "/api/events", nil).WithContext(ctx)
		req.Header.Set("Authorization", "Bearer "+raw)
		rec := httptest.NewRecorder()
		start := time.Now()
		e.srv.hub.ServeHTTP(rec, req)
		return time.Since(start), rec.Code
	}
	// Positive control: a token still valid keeps its stream until the client leaves.
	if took, code := serve(rawB, idB); took < time.Second || code != 200 {
		t.Fatalf("a valid token's stream ended after %s with %d", took, code)
	}
	// Revocation happens while the stream request is between
	// authenticateRequest and subscribe.
	if code, _ := call(t, "DELETE", e.ts.URL+"/api/tokens/"+idA, e.admin, ""); code != 200 {
		t.Fatal("delete failed")
	}
	if took, code := serve(rawA, idA); took > time.Second || code != 401 {
		t.Fatalf("a stream subscribed after its token was deleted stayed %s (status %d); want an immediate 401", took, code)
	}
}

// qaRaceRevoke keeps reconnecting streams with each header while revoke
// runs. After revoke returns and every loop has seen a non-200, no stream
// opened with those headers may still be open.
func qaRaceRevoke(t *testing.T, ts *httptest.Server, headers []http.Header, revoke func()) {
	t.Helper()
	var mu sync.Mutex
	var streams []*bufio.Reader
	var revoked atomic.Bool
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for _, h := range headers {
		for g := 0; g < 4; g++ {
			wg.Add(1)
			go func(h http.Header) {
				defer wg.Done()
				for {
					req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
					req.Header = h.Clone()
					resp, err := http.DefaultClient.Do(req)
					if err != nil {
						return
					}
					if resp.StatusCode != 200 {
						resp.Body.Close()
						if revoked.Load() {
							return
						}
						continue
					}
					rd := bufio.NewReader(resp.Body)
					rd.ReadString('\n')
					mu.Lock()
					streams = append(streams, rd)
					mu.Unlock()
				}
			}(h)
		}
	}
	time.Sleep(150 * time.Millisecond)
	revoke()
	revoked.Store(true)
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	var still atomic.Int32
	var ends sync.WaitGroup
	for _, rd := range streams {
		ends.Add(1)
		go func(rd *bufio.Reader) {
			defer ends.Done()
			if !streamEnds(rd) {
				still.Add(1)
			}
		}(rd)
	}
	ends.Wait()
	if n := still.Load(); n != 0 {
		t.Fatalf("%d of %d streams opened with a revoked credential are still open", n, len(streams))
	}
	if len(streams) == 0 {
		t.Fatal("no stream was opened before the revocation; the race was not exercised")
	}
}

func TestQARevokeRaceSessionPaths(t *testing.T) {
	t.Run("password change", func(t *testing.T) {
		e := qaRevokeSetup(t)
		s2 := qaLogin(t, e.ts, "admin@velo.dev", "password123")
		qaRaceRevoke(t, e.ts, []http.Header{cookieHdr(s2), bearer(s2)}, func() {
			if code, b := call(t, "POST", e.ts.URL+"/api/auth/password", e.admin, `{"current_password":"password123","new_password":"password456"}`); code != 200 {
				t.Errorf("change password: %d %s", code, b)
			}
		})
		if qaEventsStatus(t, e.ts, cookieHdr(e.admin)) != 200 {
			t.Fatal("the kept session can no longer stream")
		}
	})
	t.Run("cookie logout", func(t *testing.T) {
		e := qaRevokeSetup(t)
		s2 := qaLogin(t, e.ts, "admin@velo.dev", "password123")
		qaRaceRevoke(t, e.ts, []http.Header{cookieHdr(s2), bearer(s2)}, func() {
			req, _ := http.NewRequest("POST", e.ts.URL+"/api/auth/logout", nil)
			req.Header = cookieHdr(s2)
			resp, err := http.DefaultClient.Do(req)
			if err != nil || resp.StatusCode != 200 {
				t.Errorf("logout: %v %v", err, resp)
				return
			}
			resp.Body.Close()
		})
		if qaEventsStatus(t, e.ts, bearer(e.admin)) != 200 {
			t.Fatal("another session can no longer stream")
		}
	})
}

func TestQARevokeRaceUserPaths(t *testing.T) {
	for _, path := range []string{"disable", "delete", "reset"} {
		t.Run(path, func(t *testing.T) {
			e := qaRevokeSetup(t)
			tok, _ := qaMkToken(t, e.ts, e.dev, `{"name":"d"}`)
			hs := []http.Header{cookieHdr(e.dev), bearer(e.dev), bearer(tok)}
			if path == "reset" {
				hs = hs[:2] // a reset keeps API tokens valid
			}
			qaRaceRevoke(t, e.ts, hs, func() {
				var code int
				var b string
				switch path {
				case "disable":
					code, b = call(t, "PATCH", e.ts.URL+"/api/users/"+e.devID, e.admin, `{"disabled":true}`)
				case "delete":
					code, b = call(t, "DELETE", e.ts.URL+"/api/users/"+e.devID, e.admin, "")
				case "reset":
					code, b = call(t, "POST", e.ts.URL+"/api/users/"+e.devID+"/password", e.admin, `{"password":"newpass123"}`)
				}
				if code != 200 {
					t.Errorf("%s: %d %s", path, code, b)
				}
			})
			if qaEventsStatus(t, e.ts, bearer(e.admin)) != 200 {
				t.Fatal("the admin can no longer stream")
			}
		})
	}
}
