package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/web"
)

// QA for #77: velo serve's Shutdown ends every event stream.

type qaShutdownEnv struct {
	st      *db.Store
	srv     *server.Server
	httpSrv *http.Server
	addr    string
	adminID string
	session string
	served  chan error
}

func qaShutdownSetup(t *testing.T) qaShutdownEnv {
	t.Helper()
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	admin, err := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	distFS, _ := web.DistFS()
	srv, err := server.New(st, dir, distFS)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := newHTTPServer(ln.Addr().String(), srv)
	served := make(chan error, 1)
	go func() { served <- httpSrv.Serve(ln) }()
	t.Cleanup(func() { httpSrv.Close() })
	e := qaShutdownEnv{st: st, srv: srv, httpSrv: httpSrv, addr: ln.Addr().String(), adminID: admin.ID, served: served}

	resp, err := http.Post("http://"+e.addr+"/api/auth/login", "application/json",
		strings.NewReader(`{"email":"admin@velo.dev","password":"secret123"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	for _, c := range resp.Cookies() {
		if c.Value != "" && strings.Contains(strings.ToLower(c.Name), "session") {
			e.session = c.Name + "=" + c.Value
		}
	}
	if resp.StatusCode != 200 || e.session == "" {
		t.Fatalf("login: %d cookies=%v", resp.StatusCode, resp.Cookies())
	}
	return e
}

func (e qaShutdownEnv) open(t *testing.T, h http.Header) io.ReadCloser {
	t.Helper()
	req, _ := http.NewRequest("GET", "http://"+e.addr+"/api/events", nil)
	req.Header = h
	// A transport per stream so each has its own connection.
	resp, err := (&http.Client{Transport: &http.Transport{}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("events: %d", resp.StatusCode)
	}
	rd := bufio.NewReader(resp.Body)
	if l, _ := rd.ReadString('\n'); !strings.Contains(l, "connected") {
		t.Fatalf("stream did not start: %q", l)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return struct {
		io.Reader
		io.Closer
	}{rd, resp.Body}
}

// qaEnds fails if r is still open after a generous bound (only bounds a hang).
func qaEnds(t *testing.T, name string, r io.Reader) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(r)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s: stream did not end cleanly: %v", name, err)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("%s: stream still open after shutdown", name)
	}
}

// Many streams with every kind of credential all end, and Shutdown returns
// nil instead of hitting its deadline.
func TestQAShutdownEndsManyStreams(t *testing.T) {
	e := qaShutdownSetup(t)
	p, err := e.st.CreateProject("DEV", "Dev", "")
	if err != nil {
		t.Fatal(err)
	}
	full, _, _ := e.st.CreateAPIToken(e.adminID, "full", db.TokenScope{})
	restr, _, _ := e.st.CreateAPIToken(e.adminID, "r", db.TokenScope{Projects: []string{p.ID}})
	ro, _, _ := e.st.CreateAPIToken(e.adminID, "ro", db.TokenScope{Access: "read"})

	headers := []http.Header{
		{"Cookie": {e.session}},
		{"Authorization": {"Bearer " + full}},
		{"Authorization": {"Bearer " + restr}},
		{"Authorization": {"Bearer " + ro}},
	}
	var streams []io.Reader
	for i := 0; i < 24; i++ {
		streams = append(streams, e.open(t, headers[i%len(headers)]))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := e.httpSrv.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown waited on open streams: %v", err)
	}
	for i, s := range streams {
		qaEnds(t, fmt.Sprintf("stream %d", i), s)
	}
	if err := <-e.served; err != http.ErrServerClosed {
		t.Fatalf("Serve returned %v", err)
	}
}

// A stream request that is mid-flight when Shutdown starts (its connection
// is accepted, headers not yet complete) does not hold the server open, and
// Shutdown still returns nil.
func TestQAShutdownStreamRequestArrivingDuringShutdown(t *testing.T) {
	e := qaShutdownSetup(t)
	tok, _, _ := e.st.CreateAPIToken(e.adminID, "t", db.TokenScope{})
	held := e.open(t, http.Header{"Authorization": {"Bearer " + tok}})

	conn, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Start the request but hold back the end of the headers.
	fmt.Fprintf(conn, "GET /api/events HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\n", e.addr, tok)

	shutdownErr := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	go func() { shutdownErr <- e.httpSrv.Shutdown(ctx) }()

	// Wait until the hub is closed (the shutdown hook has run): a probe
	// Subscribe then gets an already-closed channel.
	deadline := time.Now().Add(30 * time.Second)
	for {
		ch, unsub := e.srv.Hub().Subscribe("probe", nil)
		closed := false
		select {
		case _, ok := <-ch:
			closed = !ok
		default:
		}
		unsub()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("hub never closed during shutdown")
		}
		runtime.Gosched()
	}

	// Finish the request now that shutdown is under way.
	fmt.Fprintf(conn, "\r\n")
	conn.SetReadDeadline(time.Now().Add(30 * time.Second)) // bounds a hang only
	// net/http drops a request whose headers complete after Shutdown began
	// (the connection closes without a response); if it was read before, the
	// handler subscribes to the closed hub and ends at once. Either way the
	// connection must end, not stay open.
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatal("late stream request kept its connection open during shutdown")
	}
	if err == nil {
		qaEnds(t, "late stream", resp.Body)
	}
	qaEnds(t, "held stream", held)
	if err := <-shutdownErr; err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}
