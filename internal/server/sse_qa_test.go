package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA tests for closing a slow SSE stream instead of dropping its events.

func hubClientCount(h *SSEHub) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// gatedWriter is a ResponseWriter whose writes after the first one block until
// gate is closed: a client that stopped reading.
type gatedWriter struct {
	mu     sync.Mutex
	header http.Header
	buf    bytes.Buffer
	writes int
	gate   chan struct{}
}

func (g *gatedWriter) Header() http.Header { return g.header }
func (g *gatedWriter) WriteHeader(int)     {}
func (g *gatedWriter) Flush()              {}
func (g *gatedWriter) Write(p []byte) (int, error) {
	g.mu.Lock()
	n := g.writes
	g.writes++
	g.mu.Unlock()
	if n > 0 {
		<-g.gate
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buf.Write(p)
}
func (g *gatedWriter) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.writes
}

// payloads parses the "event: message" data lines of an SSE body into their
// integer payloads, and reports whether the connected event came first.
func payloads(t *testing.T, body string) (connected bool, got []int) {
	t.Helper()
	sc := bufio.NewScanner(strings.NewReader(body))
	sc.Buffer(make([]byte, 1<<20), 1<<22)
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first && line != "" {
			connected = line == "event: connected"
			first = false
		}
		if !strings.HasPrefix(line, "data: ") || strings.Contains(line, `"ok":true`) {
			continue
		}
		var ev struct {
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			t.Fatalf("bad data line %q: %v", line, err)
		}
		var p struct {
			N int `json:"n"`
		}
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			var n int
			if err := json.Unmarshal(ev.Payload, &n); err != nil {
				t.Fatalf("bad payload %s", ev.Payload)
			}
			p.N = n
		}
		got = append(got, p.N)
	}
	return connected, got
}

func assertContiguous(t *testing.T, got []int) {
	t.Helper()
	for i, n := range got {
		if n != i {
			t.Fatalf("event %d has payload %d: events were lost or reordered before the close", i, n)
		}
	}
}

// After an overflow, ServeHTTP writes every event that was buffered, in order,
// and then ends the response (the reviewer's suggested HTTP-level test).
func TestQASSEOverflowWritesBufferedEventsThenEndsResponse(t *testing.T) {
	hub := NewSSEHub()
	w := &gatedWriter{header: http.Header{}, gate: make(chan struct{})}
	req := httptest.NewRequest("GET", "/api/events", nil)
	done := make(chan struct{})
	go func() { hub.ServeHTTP(w, req); close(done) }()

	waitFor(t, "the stream to subscribe and send connected", func() bool { return hubClientCount(hub) == 1 && w.count() >= 1 })

	const sent = 400
	for i := 0; i < sent; i++ {
		hub.Broadcast("issue.updated", "p1", i)
	}
	if n := hubClientCount(hub); n != 0 {
		t.Fatalf("slow stream still registered after %d events: %d clients", sent, n)
	}
	select {
	case <-done:
		t.Fatal("handler returned while its writes were still blocked")
	default:
	}

	close(w.gate) // the client reads again
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not end the response after its stream was closed")
	}

	connected, got := payloads(t, w.buf.String())
	if !connected {
		t.Fatalf("response does not start with the connected event: %q", w.buf.String()[:40])
	}
	assertContiguous(t, got)
	// One event may already be in flight in the handler when the buffer fills.
	if len(got) < 256 || len(got) > 257 {
		t.Fatalf("wrote %d events before ending, want the 256 buffered (+1 in flight)", len(got))
	}
}

// Same over a real TCP connection: a client that stops reading during a large
// burst gets every event up to the close, then a clean end of stream, and a
// reconnect gets a fresh, working stream.
func TestQASSEOverflowOverRealConnectionThenReconnect(t *testing.T) {
	hub := NewSSEHub()
	ts := httptest.NewServer(hub)
	defer ts.Close()

	open := func() (*http.Response, *bufio.Reader, context.CancelFunc) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			t.Fatalf("connect: %v", err)
		}
		r := bufio.NewReaderSize(resp.Body, 1<<16)
		line, err := r.ReadString('\n')
		if err != nil || line != "event: connected\n" {
			cancel()
			t.Fatalf("want connected event, got %q (%v)", line, err)
		}
		r.ReadString('\n')
		r.ReadString('\n')
		return resp, r, cancel
	}

	resp, r, cancel := open()
	defer cancel()
	waitFor(t, "subscribe", func() bool { return hubClientCount(hub) == 1 })

	// Big payloads so the socket buffers fill while the client is not reading.
	big := strings.Repeat("x", 32<<10)
	sent := 0
	for hubClientCount(hub) == 1 {
		if sent > 5000 {
			t.Fatal("stream never overflowed")
		}
		hub.Broadcast("issue.updated", "p1", map[string]any{"n": sent, "pad": big})
		sent++
	}

	rest, err := io.ReadAll(r)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("stream did not end cleanly after overflow: %v", err)
	}
	_, got := payloads(t, "event: connected\n\n"+string(rest))
	assertContiguous(t, got)
	if len(got) < 256 || len(got) >= sent {
		t.Fatalf("read %d events of %d sent; want at least the 256 buffered and fewer than all", len(got), sent)
	}

	// Reconnect: a fresh stream that gets new events.
	resp2, r2, cancel2 := open()
	defer cancel2()
	defer resp2.Body.Close()
	waitFor(t, "resubscribe", func() bool { return hubClientCount(hub) == 1 })
	hub.Broadcast("issue.updated", "p1", map[string]any{"n": 0})
	line, _ := r2.ReadString('\n')
	data, _ := r2.ReadString('\n')
	if line != "event: message\n" || !strings.Contains(data, `"n":0`) {
		t.Fatalf("reconnected stream got %q %q", line, data)
	}
}

// Events a project-restricted stream does not receive never fill its buffer,
// so they cannot close it; user events (no project) do count.
func TestQASSERestrictedStreamNotClosedByOtherProjectsEvents(t *testing.T) {
	hub := NewSSEHub()
	all, unsubAll := hub.Subscribe("u1", nil)
	defer unsubAll()
	restricted, unsubR := hub.Subscribe("u2", []string{"p2"})
	defer unsubR()

	for i := 0; i < 2000; i++ {
		hub.Broadcast("issue.updated", "p1", i)
		hub.Broadcast("issue.updated", hiddenProject, i)
	}
	if len(restricted) != 0 {
		t.Fatalf("restricted stream buffered %d events of another project", len(restricted))
	}
	hub.mu.Lock()
	_, rOpen := hub.clients[restricted]
	_, aOpen := hub.clients[all]
	hub.mu.Unlock()
	if !rOpen {
		t.Fatal("restricted stream was closed by events it does not receive")
	}
	if aOpen {
		t.Fatal("unrestricted stream should have overflowed and been closed")
	}
	hub.Broadcast("issue.updated", "p2", "mine")
	select {
	case ev := <-restricted:
		if ev.Payload != "mine" {
			t.Fatalf("got %v", ev.Payload)
		}
	default:
		t.Fatal("restricted stream missed its own project's event")
	}
}

// Through ServeHTTP with a restricted token: a flood for another project
// neither writes nor ends the response.
func TestQASSERestrictedTokenStreamSurvivesOtherProjectFlood(t *testing.T) {
	hub := NewSSEHub()
	w := &gatedWriter{header: http.Header{}, gate: make(chan struct{})}
	close(w.gate)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tok := &db.APIToken{ID: "t1", UserID: "u1", ProjectIDs: []string{"p2"}}
	ctx = context.WithValue(ctx, userCtxKey, &db.User{ID: "u1"})
	ctx = context.WithValue(ctx, tokenCtxKey, tok)
	req := httptest.NewRequest("GET", "/api/events", nil).WithContext(ctx)
	done := make(chan struct{})
	go func() { hub.ServeHTTP(w, req); close(done) }()
	waitFor(t, "subscribe", func() bool { return hubClientCount(hub) == 1 })

	for i := 0; i < 1000; i++ {
		hub.Broadcast("issue.updated", "p1", i)
	}
	hub.Broadcast("issue.updated", "p2", 7)
	waitFor(t, "the p2 event to be written", func() bool { return w.count() >= 2 })
	select {
	case <-done:
		t.Fatal("restricted stream ended because of another project's events")
	default:
	}
	cancel()
	<-done
	w.mu.Lock()
	body := w.buf.String()
	w.mu.Unlock()
	_, got := payloads(t, body)
	if len(got) != 1 || got[0] != 7 {
		t.Fatalf("restricted stream wrote %v, want only [7]", got)
	}
	if hubClientCount(hub) != 0 {
		t.Fatal("stream not unsubscribed after the request ended")
	}
}

// Unsubscribe and DisconnectUser after the hub closed an overflowed stream do
// not double close.
func TestQASSECloseAfterOverflowIsSafe(t *testing.T) {
	hub := NewSSEHub()
	ch, unsub := hub.Subscribe("u1", nil)
	for i := 0; i <= cap(ch); i++ {
		hub.Broadcast("x", "", i)
	}
	hub.DisconnectUser("u1")
	unsub()
	unsub()
	hub.Broadcast("x", "", "after")
	n := 0
	for range ch {
		n++
	}
	if n != cap(ch) {
		t.Fatalf("drained %d events, want %d", n, cap(ch))
	}
}

// Many goroutines subscribing, unsubscribing, broadcasting (with overflows)
// and disconnecting users at once: no double close, no send on a closed
// channel, no deadlock.
func TestQASSEConcurrentOverflowChurn(t *testing.T) {
	hub := NewSSEHub()
	var wg sync.WaitGroup
	stop := make(chan struct{})

	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; ; j++ {
				select {
				case <-stop:
					return
				default:
				}
				pid := fmt.Sprintf("p%d", j%3)
				if j%7 == 0 {
					pid = ""
				}
				hub.Broadcast("issue.updated", pid, j)
			}
		}(i)
	}
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			user := fmt.Sprintf("u%d", i%4)
			for j := 0; ; j++ {
				select {
				case <-stop:
					return
				default:
				}
				var projects []string
				if i%2 == 0 {
					projects = []string{fmt.Sprintf("p%d", j%3)}
				}
				ch, unsub := hub.Subscribe(user, projects)
				// Some readers drain a little, some never read.
				if i%3 == 0 {
				read:
					for k := 0; k < 50; k++ {
						select {
						case _, ok := <-ch:
							if !ok {
								break read
							}
						case <-time.After(time.Millisecond):
							break read
						}
					}
				}
				if j%2 == 0 {
					unsub()
				} else {
					hub.DisconnectUser(user)
					unsub()
				}
				for range ch { // must be closed by now
				}
			}
		}(i)
	}
	time.Sleep(1500 * time.Millisecond)
	close(stop)
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock: goroutines did not finish")
	}
	if n := hubClientCount(hub); n != 0 {
		t.Fatalf("%d streams leaked in the hub", n)
	}
}
