package client

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// QA: errors from the server keep the text CLI users have always seen
// ("API 404: msg"), and are an *APIError carrying the status.
func TestQAAPIErrorTextUnchanged(t *testing.T) {
	for _, c := range []struct {
		status int
		body   string
		want   string
	}{
		{404, `{"error":"issue not found"}`, "API 404: issue not found"},
		{403, `{"error":"token cannot access project OPS"}`, "API 403: token cannot access project OPS"},
		{500, "  plain text failure \n", "API 500: plain text failure"},
		{502, `{"error":""}`, `API 502: {"error":""}`},
		{400, `{"error":"bad: été"}`, "API 400: bad: été"},
	} {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		}))
		_, err := New(ts.URL, "velo_x").GetProject("VELO")
		ts.Close()
		if err == nil || err.Error() != c.want {
			t.Errorf("%d %q: err %v, want %q", c.status, c.body, err, c.want)
			continue
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Status != c.status {
			t.Errorf("%d: not an *APIError with the status: %#v", c.status, err)
		}
	}
}

// QA: a transport failure is not an APIError (so MCP cannot mistake it for a 404).
func TestQATransportErrorIsNotAPIError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	ts.Close()
	_, err := New(ts.URL, "velo_x").GetProject("VELO")
	var apiErr *APIError
	if err == nil || errors.As(err, &apiErr) {
		t.Fatalf("closed server: err %#v", err)
	}
}

// QA: ExportProject and ImportProject return *APIError on a server error too.
func TestQAExportImportErrorsAreAPIErrors(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"project not found"}`)
	}))
	defer ts.Close()
	c := New(ts.URL, "velo_x")
	var apiErr *APIError
	if _, err := c.ExportProject("NOPE", "json"); !errors.As(err, &apiErr) || apiErr.Status != 404 || err.Error() != "API 404: project not found" {
		t.Errorf("export: %v", err)
	}
	if _, err := c.ImportProject([]byte(`{}`)); !errors.As(err, &apiErr) || apiErr.Status != 404 {
		t.Errorf("import: %v", err)
	}
}

// QA: long() returns a copy; the original client keeps its timeout, its
// transport and its token, and the copy keeps the transport.
func TestQALongDoesNotMutateOriginal(t *testing.T) {
	tr := &http.Transport{}
	c := New("http://example.invalid/", " velo_x ")
	c.http.Transport = tr
	orig := c.http
	l := c.long()
	if c.http != orig || c.http.Timeout != 15*time.Second {
		t.Fatalf("original changed: %p %v", c.http, c.http.Timeout)
	}
	if l == c || l.http == c.http {
		t.Fatalf("long() shares the client or its http.Client")
	}
	if l.http.Timeout != 10*time.Minute || l.http.Transport != tr {
		t.Errorf("long copy: timeout %v transport kept %v", l.http.Timeout, l.http.Transport == tr)
	}
	if l.baseURL != c.baseURL || l.token != "velo_x" {
		t.Errorf("long copy: base %q token %q", l.baseURL, l.token)
	}
	// Changing the copy does not reach the original.
	l.http.Timeout = time.Second
	if c.http.Timeout != 15*time.Second {
		t.Errorf("original timeout followed the copy: %v", c.http.Timeout)
	}
}

// QA: export, import and ordinary calls share one client from several
// goroutines (MCP and the agent do); run with -race.
func TestQALongConcurrent(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/export"):
			_, _ = io.WriteString(w, "# export")
		case r.URL.Path == "/api/projects/import":
			_, _ = io.WriteString(w, `{"key":"VELO"}`)
		default:
			_, _ = io.WriteString(w, `{"project":{"key":"VELO"}}`)
		}
	}))
	defer ts.Close()
	c := New(ts.URL, "velo_x")
	var wg sync.WaitGroup
	errs := make(chan error, 90)
	for i := 0; i < 30; i++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			if _, err := c.ExportProject("VELO", "markdown"); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := c.ImportProject([]byte(`{}`)); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := c.GetProject("VELO"); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if c.http.Timeout != 15*time.Second {
		t.Errorf("timeout changed to %v", c.http.Timeout)
	}
}

// QA: ordinary calls still use the short timeout (only export/import/batch
// import are long). The handler blocks until the client gives up, so the
// test does not depend on how fast the clock moves.
func TestQAOrdinaryCallKeepsShortTimeout(t *testing.T) {
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer ts.Close()
	defer close(release)
	c := New(ts.URL, "velo_x")
	c.http.Timeout = 50 * time.Millisecond
	if _, err := c.GetProject("VELO"); err == nil {
		t.Fatalf("GetProject did not time out")
	}
}

func checkItemBodies(t *testing.T) (*Client, *[]map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var bodies []map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		bodies = append(bodies, m)
		mu.Unlock()
		_, _ = io.WriteString(w, `{"identifier":"VELO-1"}`)
	}))
	t.Cleanup(ts.Close)
	return New(ts.URL, "velo_x"), &bodies
}

// QA: CheckItem leaves expect out when empty (the CLI and older servers see
// the same body as before) and sends it verbatim otherwise.
func TestQACheckItemBody(t *testing.T) {
	c, bodies := checkItemBodies(t)
	if _, err := c.CheckItem("VELO-1", "first", 0, "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CheckItem("VELO-1", "", 2, "Ünïcode ✓ 日本", false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CheckItem("VELO-1", "", 1, "  ", true); err != nil {
		t.Fatal(err)
	}
	b := *bodies
	if len(b) != 3 {
		t.Fatalf("bodies: %v", b)
	}
	if _, ok := b[0]["expect"]; ok {
		t.Errorf("empty expect was sent: %v", b[0])
	}
	if b[0]["item"] != "first" || b[0]["checked"] != true {
		t.Errorf("first body: %v", b[0])
	}
	if b[1]["expect"] != "Ünïcode ✓ 日本" || b[1]["index"] != float64(2) || b[1]["checked"] != false {
		t.Errorf("second body: %v", b[1])
	}
	if b[2]["expect"] != "  " {
		t.Errorf("whitespace expect: %v", b[2])
	}
}
