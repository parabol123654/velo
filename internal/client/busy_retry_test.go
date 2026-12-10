package client

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A 503 with Retry-After (the server is busy with a large import; nothing
// was written) is retried with the same body, so the CLI, MCP and the agent
// runner do not lose a write to a running import (gap 34).
func TestBusyIsRetried(t *testing.T) {
	old := busyWait
	busyWait = func(time.Duration) {}
	t.Cleanup(func() { busyWait = old })

	var calls atomic.Int32
	var mu sync.Mutex
	var bodies []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		if calls.Add(1) <= 2 {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"busy"}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer ts.Close()

	var out struct{ OK bool }
	if err := New(ts.URL, "t").do("POST", "/x", map[string]int{"a": 1}, &out); err != nil || !out.OK {
		t.Fatalf("after two busy replies: %v %+v", err, out)
	}
	mu.Lock()
	defer mu.Unlock()
	for i, b := range bodies {
		if b != `{"a":1}` {
			t.Errorf("attempt %d sent %q", i+1, b)
		}
	}
}

// It gives up after a few tries with the server's message, and does not
// retry a 503 without Retry-After or any other status.
func TestBusyRetryGivesUp(t *testing.T) {
	old := busyWait
	busyWait = func(time.Duration) {}
	t.Cleanup(func() { busyWait = old })

	for _, tc := range []struct {
		name       string
		status     int
		retryAfter string
		maxCalls   int32
	}{
		{"busy", 503, "5", 4},
		{"503 without Retry-After", 503, "", 1},
		{"429", 429, "5", 1},
	} {
		var calls atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if tc.retryAfter != "" {
				w.Header().Set("Retry-After", tc.retryAfter)
			}
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(`{"error":"no"}`))
		}))
		err := New(ts.URL, "t").do("GET", "/x", nil, nil)
		ts.Close()
		var ae *APIError
		if !errors.As(err, &ae) || ae.Status != tc.status || ae.Message != "no" {
			t.Errorf("%s: %v", tc.name, err)
		}
		if got := calls.Load(); got != tc.maxCalls {
			t.Errorf("%s: %d calls, want %d", tc.name, got, tc.maxCalls)
		}
	}
}
