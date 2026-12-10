package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// QA for the Timeline start date over HTTP: null versus absent, wrong JSON
// types, permissions, and two clients moving the ends toward each other.

func qaSDDates(t *testing.T, base, auth, ref string) (string, string) {
	t.Helper()
	c, b := call(t, "GET", base+"/api/issues/"+ref, auth, "")
	if c != http.StatusOK {
		t.Fatalf("get %s: %d %s", ref, c, b)
	}
	var v struct {
		StartDate string `json:"start_date"`
		DueDate   string `json:"due_date"`
	}
	if err := json.Unmarshal([]byte(b), &v); err != nil {
		t.Fatal(err)
	}
	return v.StartDate, v.DueDate
}

func TestQAStartDateHTTPNullAbsentAndTypes(t *testing.T) {
	e := newQAEnv(t)
	c, b := call(t, "POST", e.ts+"/api/issues", e.admin, `{"project_ref":"DEV","title":"d","start_date":"2026-06-01","due_date":"2026-06-10"}`)
	if c != http.StatusCreated {
		t.Fatalf("create: %d %s", c, b)
	}
	ref := "DEV-1"
	// null and absent keep the field.
	for _, body := range []string{`{"start_date":null}`, `{"title":"t2"}`, `{"start_date":null,"due_date":null}`} {
		if c, b := call(t, "PATCH", e.ts+"/api/issues/"+ref, e.admin, body); c != http.StatusOK {
			t.Fatalf("%s: %d %s", body, c, b)
		}
		if s, d := qaSDDates(t, e.ts, e.admin, ref); s != "2026-06-01" || d != "2026-06-10" {
			t.Fatalf("after %s: start %q due %q", body, s, d)
		}
	}
	// Wrong JSON types and bad dates are 400 and change nothing.
	for _, body := range []string{
		`{"start_date":20260601}`, `{"start_date":true}`, `{"start_date":["2026-06-01"]}`,
		`{"start_date":"2026-06-11"}`, `{"start_date":"2026-06-02","due_date":"bad"}`,
		`{"start_date":"bad","due_date":"2026-06-20"}`, `{"due_date":"2026-05-31"}`,
	} {
		if c, b := call(t, "PATCH", e.ts+"/api/issues/"+ref, e.admin, body); c != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", body, c, b)
		}
	}
	if s, d := qaSDDates(t, e.ts, e.admin, ref); s != "2026-06-01" || d != "2026-06-10" {
		t.Fatalf("after refused patches: start %q due %q", s, d)
	}
	if c, b := call(t, "POST", e.ts+"/api/issues", e.admin, `{"project_ref":"DEV","title":"n","start_date":5}`); c != http.StatusBadRequest {
		t.Errorf("create with numeric start: %d %s", c, b)
	}
	// Clearing due while start is set.
	if c, b := call(t, "PATCH", e.ts+"/api/issues/"+ref, e.admin, `{"due_date":""}`); c != http.StatusOK || !strings.Contains(b, `"start_date":"2026-06-01"`) {
		t.Fatalf("clear due: %d %s", c, b)
	}
	// Permissions: a read-only token and a token for another project.
	if c, _ := call(t, "PATCH", e.ts+"/api/issues/"+ref, e.adminRO, `{"start_date":"2026-05-01"}`); c != http.StatusForbidden {
		t.Errorf("read-only token: %d, want 403", c)
	}
	if c, _ := call(t, "PATCH", e.ts+"/api/issues/"+ref, e.adminOps, `{"start_date":"2026-05-01"}`); c == http.StatusOK {
		t.Errorf("OPS-only token changed a DEV issue")
	}
	if c, _ := call(t, "PATCH", e.ts+"/api/issues/"+ref, "", `{"start_date":"2026-05-01"}`); c != http.StatusUnauthorized {
		t.Errorf("no login: %d, want 401", c)
	}
	if s, _ := qaSDDates(t, e.ts, e.admin, ref); s != "2026-06-01" {
		t.Fatalf("refused callers changed the start to %q", s)
	}
}

// Two clients drag the ends toward each other at the same time; every
// answer is either a change or a 400, never a 5xx, and the issue never ends
// up with the start after the due date.
func TestQAStartDateHTTPConcurrentEnds(t *testing.T) {
	e := newQAEnv(t)
	if c, b := call(t, "POST", e.ts+"/api/issues", e.admin, `{"project_ref":"DEV","title":"d","start_date":"2026-01-01","due_date":"2026-01-31"}`); c != http.StatusCreated {
		t.Fatalf("create: %d %s", c, b)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var odd []string
	run := func(auth, field string, day func(k int) int) {
		defer wg.Done()
		for k := 1; k <= 30; k++ {
			body := fmt.Sprintf(`{%q:"2026-01-%02d"}`, field, day(k))
			c, b := call(t, "PATCH", e.ts+"/api/issues/DEV-1", auth, body)
			if c != http.StatusOK && c != http.StatusBadRequest {
				mu.Lock()
				odd = append(odd, fmt.Sprintf("%s: %d %s", body, c, b))
				mu.Unlock()
			}
		}
	}
	wg.Add(2)
	go run(e.admin, "start_date", func(k int) int { return 1 + k })
	go run(e.member, "due_date", func(k int) int { return 31 - k })
	wg.Wait()
	if len(odd) > 0 {
		t.Fatalf("unexpected answers: %q", odd)
	}
	if s, d := qaSDDates(t, e.ts, e.admin, "DEV-1"); s > d {
		t.Fatalf("start %s is after due %s", s, d)
	}
}
