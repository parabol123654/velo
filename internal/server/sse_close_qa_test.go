package server

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// QA for #77 (SSEHub.Close ends every stream, now and later).

// qaClosed reports whether ch is closed and drained, without blocking.
func qaClosed(ch chan Event) bool {
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return true
			}
		default:
			return false
		}
	}
}

// Reviewer request: Subscribe after Close hands back an already-closed
// channel, registers nothing, and its unsub (even twice) does not panic.
func TestQAHubSubscribeAfterClose(t *testing.T) {
	h := NewSSEHub()
	h.Close()
	ch, unsub := h.Subscribe("u1", nil)
	if !qaClosed(ch) {
		t.Fatal("Subscribe after Close returned an open channel")
	}
	if n := hubClientCount(h); n != 0 {
		t.Fatalf("Subscribe after Close registered a client: %d", n)
	}
	ch2, unsub2 := h.Subscribe("u2", []string{"p1"})
	if !qaClosed(ch2) {
		t.Fatal("second Subscribe after Close returned an open channel")
	}
	unsub()
	unsub()
	unsub2()
	// Everything else stays a no-op on a closed hub.
	h.Broadcast("issue.updated", "p1", map[string]string{"x": "y"})
	h.DisconnectUser("u1")
	h.DisconnectToken("t")
	h.DisconnectSessions("u1", "")
	h.DisconnectSession("raw")
	h.Close()
}

// Close twice, and unsub after Close, are safe; every stream open at
// Close time ends, buffered events first.
func TestQAHubCloseTwiceAndUnsubAfter(t *testing.T) {
	h := NewSSEHub()
	var chans []chan Event
	var unsubs []func()
	for i, p := range [][]string{nil, {"p1"}, {"p2"}, {}} {
		ch, un := h.subscribe(sseClient{userID: "u", projects: p, tokenID: string(rune('a' + i))})
		chans = append(chans, ch)
		unsubs = append(unsubs, un)
	}
	h.Broadcast("issue.created", "p1", 1)
	h.Close()
	h.Close()
	for i, ch := range chans {
		// Buffered events are still delivered before the close.
		for range ch {
		}
		if !qaClosed(ch) {
			t.Fatalf("stream %d still open after Close", i)
		}
	}
	for _, un := range unsubs {
		un()
		un()
	}
	if n := hubClientCount(h); n != 0 {
		t.Fatalf("clients left after Close: %d", n)
	}
}

// Close racing with Subscribe/unsub, Broadcast and every Disconnect*: no
// panic (double close, send on closed channel), no data race under -race,
// and after Close returns every channel ends up closed.
func TestQAHubCloseConcurrentWithEverything(t *testing.T) {
	for round := 0; round < 50; round++ {
		h := NewSSEHub()
		var mu sync.Mutex
		var all []chan Event
		start := make(chan struct{})
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				<-start
				for i := 0; i < 20; i++ {
					c := sseClient{userID: "u", tokenID: "t", session: sessionKey("s")}
					if i%2 == 0 {
						c.projects = []string{"p1"}
					}
					ch, un := h.subscribe(c)
					mu.Lock()
					all = append(all, ch)
					mu.Unlock()
					if i%3 == 0 {
						un()
					}
				}
			}(g)
		}
		for _, f := range []func(){
			func() { h.Broadcast("issue.updated", "p1", 1) },
			func() { h.Broadcast("user.created", "", 1) },
			func() { h.DisconnectUser("u") },
			func() { h.DisconnectToken("t") },
			func() { h.DisconnectSessions("u", "") },
			func() { h.DisconnectSession("s") },
		} {
			wg.Add(1)
			go func(f func()) {
				defer wg.Done()
				<-start
				for i := 0; i < 20; i++ {
					f()
				}
			}(f)
		}
		closed := make(chan struct{})
		go func() {
			<-start
			h.Close()
			close(closed)
		}()
		close(start)
		wg.Wait()
		<-closed
		if n := hubClientCount(h); n != 0 {
			t.Fatalf("round %d: %d clients left after Close", round, n)
		}
		for _, ch := range all {
			for range ch { // drain; ends only if closed
			}
		}
	}
}

// qaReadToEnd reads the whole response body; it fails the test if the
// stream is still open after a generous bound (it only bounds a hang).
func qaReadToEnd(t *testing.T, name string, body io.Reader) string {
	t.Helper()
	type res struct {
		b   []byte
		err error
	}
	done := make(chan res, 1)
	go func() {
		b, err := io.ReadAll(body)
		done <- res{b, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			t.Fatalf("%s: stream did not end cleanly: %v", name, r.err)
		}
		return string(r.b)
	case <-time.After(20 * time.Second):
		t.Fatalf("%s: stream still open after Close", name)
		return ""
	}
}

// Close ends streams of every kind of credential: session cookie, session
// bearer, unrestricted, project-restricted and read-only API tokens, a
// member's session; and leaves the server answering other requests.
func TestQAHubCloseEndsEveryKindOfStream(t *testing.T) {
	e := qaRevokeSetup(t)
	call(t, "POST", e.ts.URL+"/api/projects", e.admin, `{"key":"DEV","name":"Dev"}`)
	full, _ := qaMkToken(t, e.ts, e.admin, `{"name":"full"}`)
	restr, _ := qaMkToken(t, e.ts, e.admin, `{"name":"r","projects":["DEV"]}`)
	ro, _ := qaMkToken(t, e.ts, e.admin, `{"name":"ro","access":"read"}`)
	devTok, _ := qaMkToken(t, e.ts, e.dev, `{"name":"d"}`)

	streams := map[string]*bufio.Reader{
		"admin cookie":     openStream(t, e.ts, cookieHdr(e.admin)),
		"admin bearer":     openStream(t, e.ts, bearer(e.admin)),
		"full token":       openStream(t, e.ts, bearer(full)),
		"restricted token": openStream(t, e.ts, bearer(restr)),
		"read-only token":  openStream(t, e.ts, bearer(ro)),
		"member cookie":    openStream(t, e.ts, cookieHdr(e.dev)),
		"member token":     openStream(t, e.ts, bearer(devTok)),
	}
	if n := hubClientCount(e.srv.Hub()); n != len(streams) {
		t.Fatalf("hub has %d clients, want %d", n, len(streams))
	}
	e.srv.Hub().Close()
	for name, rd := range streams {
		qaReadToEnd(t, name, rd)
	}
	if n := hubClientCount(e.srv.Hub()); n != 0 {
		t.Fatalf("%d clients left", n)
	}
	// Mutations after Close still succeed (Broadcast into an empty hub).
	if code, b := call(t, "POST", e.ts.URL+"/api/projects", e.admin, `{"key":"OPS","name":"Ops"}`); code != 201 {
		t.Fatalf("create project after Close: %d %s", code, b)
	}
}

// A stream requested after Close (a request that arrives while the server
// shuts down) answers and ends at once instead of holding the connection.
func TestQAHubStreamOpenedAfterCloseEndsAtOnce(t *testing.T) {
	e := qaRevokeSetup(t)
	tok, _ := qaMkToken(t, e.ts, e.admin, `{"name":"t"}`)
	e.srv.Hub().Close()
	for name, h := range map[string]http.Header{
		"token":   bearer(tok),
		"session": cookieHdr(e.admin),
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "GET", e.ts.URL+"/api/events", nil)
		req.Header = h
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			t.Fatalf("%s: %v", name, err)
		}
		body := qaReadToEnd(t, name, resp.Body)
		resp.Body.Close()
		cancel()
		if resp.StatusCode != 200 && resp.StatusCode != 503 {
			t.Fatalf("%s: status %d", name, resp.StatusCode)
		}
		if strings.Contains(body, "event: message") {
			t.Fatalf("%s: got events after Close: %q", name, body)
		}
	}
	// Unauthenticated requests are still refused, not streamed.
	if code := qaEventsStatus(t, e.ts, http.Header{}); code != 401 {
		t.Fatalf("no login after Close: %d", code)
	}
	if n := hubClientCount(e.srv.Hub()); n != 0 {
		t.Fatalf("%d clients registered after Close", n)
	}
}
