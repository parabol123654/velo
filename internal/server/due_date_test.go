package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// #5: due dates through the HTTP API, with an SSE event and an activity entry.
func TestDueDateHTTP(t *testing.T) {
	base, srv, admin, _ := xoSetup(t)
	ch, unsub := srv.Hub().Subscribe("watcher", nil)
	defer unsub()

	c, b := call(t, "POST", base+"/api/issues", admin, `{"project_ref":"DEV","title":"dated","due_date":"2026-12-31"}`)
	if c != http.StatusCreated || !strings.Contains(b, `"due_date":"2026-12-31"`) {
		t.Fatalf("create: %d %s", c, b)
	}
	if c, b := call(t, "POST", base+"/api/issues", admin, `{"project_ref":"DEV","title":"bad","due_date":"2026-02-30"}`); c != http.StatusBadRequest {
		t.Fatalf("create with bad date: %d %s", c, b)
	}

	// Drain the events so far, then watch for the update.
	for len(ch) > 0 {
		<-ch
	}
	c, b = call(t, "PATCH", base+"/api/issues/DEV-2", admin, `{"due_date":"2027-01-15"}`)
	if c != http.StatusOK || !strings.Contains(b, `"due_date":"2027-01-15"`) {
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
			if !strings.Contains(string(raw), `"due_date":"2027-01-15"`) {
				t.Fatalf("issue.updated payload lacks the due date: %s", raw)
			}
			got = true
		case <-timeout:
			t.Fatal("no issue.updated event after setting a due date")
		}
	}
	// null, like an absent field, keeps the date.
	c, b = call(t, "PATCH", base+"/api/issues/DEV-2", admin, `{"due_date":null,"title":"renamed"}`)
	if c != http.StatusOK || !strings.Contains(b, `"due_date":"2027-01-15"`) {
		t.Fatalf("patch with due_date null: %d %s", c, b)
	}
	if c, b := call(t, "PATCH", base+"/api/issues/DEV-2", admin, `{"due_date":"soon"}`); c != http.StatusBadRequest {
		t.Fatalf("patch with bad date: %d %s", c, b)
	}
	c, b = call(t, "PATCH", base+"/api/issues/DEV-2", admin, `{"due_date":""}`)
	if c != http.StatusOK || strings.Contains(b, `"due_date"`) {
		t.Fatalf("clear: %d %s", c, b)
	}
	c, b = call(t, "GET", base+"/api/issues/DEV-2?detail=1", admin, "")
	if c != http.StatusOK || !strings.Contains(b, `"field":"due_date","old_value":"2026-12-31","new_value":"2027-01-15"`) {
		t.Fatalf("activity for the due date missing: %d %s", c, b)
	}
	if c, b := call(t, "GET", base+"/api/issues?project=DEV&q=is:overdue", admin, ""); c != http.StatusOK {
		t.Fatalf("is:overdue: %d %s", c, b)
	}
}
