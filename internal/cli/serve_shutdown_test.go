package cli

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/web"
)

// #77: an open event stream must not hold up shutdown; it ends at once and
// the client reconnects to the next process.
func TestShutdownClosesEventStreams(t *testing.T) {
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	admin, _ := st.CreateFirstAdmin("admin@velo.dev", "Admin", "secret123")
	tok, _, _ := st.CreateAPIToken(admin.ID, "cli", db.TokenScope{})
	distFS, _ := web.DistFS()
	srv, _ := server.New(st, dir, distFS)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := newHTTPServer(ln.Addr().String(), srv)
	go httpSrv.Serve(ln)
	t.Cleanup(func() { httpSrv.Close() })

	req, _ := http.NewRequest("GET", "http://"+ln.Addr().String()+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	stream := bufio.NewReader(resp.Body)
	if line, _ := stream.ReadString('\n'); !strings.Contains(line, "connected") {
		t.Fatalf("stream did not start: %q", line)
	}

	// The deadline only bounds a hang; before the fix Shutdown waits on the
	// stream until it, and passing it at all is the failure.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown waited on the open stream: %v", err)
	}
	if _, err := io.ReadAll(stream); err != nil {
		t.Fatalf("stream did not end cleanly: %v", err)
	}
}
