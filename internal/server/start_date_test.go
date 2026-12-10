package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Timeline: start dates through the HTTP API, with an SSE event, so a bar
// dragged on one timeline moves on the others.
func TestStartDateHTTP(t *testing.T) {
	base, srv, admin, _ := xoSetup(t)
	ch, unsub := srv.Hub().Subscribe("watcher", nil)
	defer unsub()

	c, b := call(t, "POST", base+"/api/issues", admin, `{"project_ref":"DEV","title":"dated","start_date":"2026-12-01","due_date":"2026-12-31"}`)
	if c != http.StatusCreated || !strings.Contains(b, `"start_date":"2026-12-01"`) {
		t.Fatalf("create: %d %s", c, b)
	}
	var created struct {
		Identifier string `json:"identifier"`
	}
	_ = json.Unmarshal([]byte(b), &created)
	if c, b := call(t, "POST", base+"/api/issues", admin, `{"project_ref":"DEV","title":"bad","start_date":"2026-12-02","due_date":"2026-12-01"}`); c != http.StatusBadRequest {
		t.Fatalf("create with start after due: %d %s", c, b)
	}
	for len(ch) > 0 {
		<-ch
	}
	c, b = call(t, "PATCH", base+"/api/issues/"+created.Identifier, admin, `{"start_date":"2026-12-05","due_date":"2027-01-10"}`)
	if c != http.StatusOK || !strings.Contains(b, `"start_date":"2026-12-05"`) || !strings.Contains(b, `"due_date":"2027-01-10"`) {
		t.Fatalf("patch: %d %s", c, b)
	}
	timeout := time.After(2 * time.Second)
	for got := false; !got; {
		select {
		case ev := <-ch:
			if ev.Type != "issue.updated" {
				continue
			}
			raw, _ := json.Marshal(ev.Payload)
			if !strings.Contains(string(raw), `"start_date":"2026-12-05"`) {
				t.Fatalf("issue.updated payload lacks the start date: %s", raw)
			}
			got = true
		case <-timeout:
			t.Fatal("no issue.updated event after setting a start date")
		}
	}
	if c, b := call(t, "PATCH", base+"/api/issues/"+created.Identifier, admin, `{"start_date":"2027-02-01"}`); c != http.StatusBadRequest {
		t.Fatalf("patch start after due: %d %s", c, b)
	}
	c, b = call(t, "PATCH", base+"/api/issues/"+created.Identifier, admin, `{"start_date":""}`)
	if c != http.StatusOK || strings.Contains(b, `"start_date"`) {
		t.Fatalf("clear: %d %s", c, b)
	}
}
