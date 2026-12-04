package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA for #5 (due dates) over HTTP: permissions, input types, SSE scope,
// concurrency, filters and the batch import endpoint.

type qaDueEnv struct {
	url, admin, member, full, readOnly, devOnly string
	srv                                         *Server
}

func qaDueSetup(t *testing.T) qaDueEnv {
	t.Helper()
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	e := qaDueEnv{url: ts.URL, admin: sessionOf(t, body), srv: srv}
	for _, k := range []string{"DEV", "OPS"} {
		if c, b := call(t, "POST", e.url+"/api/projects", e.admin, `{"key":"`+k+`","name":"`+k+`"}`); c != http.StatusCreated {
			t.Fatalf("project %s: %d %s", k, c, b)
		}
		if c, b := call(t, "POST", e.url+"/api/issues", e.admin, `{"project_ref":"`+k+`","title":"`+k+` one","due_date":"2000-01-01"}`); c != http.StatusCreated {
			t.Fatalf("issue %s: %d %s", k, c, b)
		}
	}
	token := func(scope string) string {
		t.Helper()
		c, b := call(t, "POST", e.url+"/api/tokens", e.admin, scope)
		if c != http.StatusCreated {
			t.Fatalf("token %s: %d %s", scope, c, b)
		}
		return between(b, `"token":"`, `"`)
	}
	e.full = token(`{"name":"full"}`)
	e.readOnly = token(`{"name":"reader","access":"read"}`)
	e.devOnly = token(`{"name":"dev","projects":["DEV"]}`)
	if _, err := srv.store.CreateUserDirect("member@velo.dev", "Member", "password123", "member"); err != nil {
		t.Fatal(err)
	}
	_, body = call(t, "POST", e.url+"/api/auth/login", "", `{"email":"member@velo.dev","password":"password123"}`)
	e.member = sessionOf(t, body)
	return e
}

func (e qaDueEnv) due(t *testing.T, ref string) string {
	t.Helper()
	iss, err := e.srv.store.GetIssue(ref)
	if err != nil {
		t.Fatal(err)
	}
	return iss.DueDate
}

func TestQADueDatePermissions(t *testing.T) {
	e := qaDueSetup(t)
	cases := []struct {
		name, method, path, tok, body string
		want                          int
	}{
		{"no login patch", "PATCH", "/api/issues/DEV-1", "", `{"due_date":"2030-01-01"}`, 401},
		{"bad token patch", "PATCH", "/api/issues/DEV-1", "velo_nope", `{"due_date":"2030-01-01"}`, 401},
		{"no login create", "POST", "/api/issues", "", `{"project_ref":"DEV","title":"x","due_date":"2030-01-01"}`, 401},
		{"read-only patch", "PATCH", "/api/issues/DEV-1", e.readOnly, `{"due_date":"2030-01-01"}`, 403},
		{"read-only clear", "PATCH", "/api/issues/DEV-1", e.readOnly, `{"due_date":""}`, 403},
		{"read-only create", "POST", "/api/issues", e.readOnly, `{"project_ref":"DEV","title":"x","due_date":"2030-01-01"}`, 403},
		{"dev token patch OPS", "PATCH", "/api/issues/OPS-1", e.devOnly, `{"due_date":"2030-01-01"}`, 403},
		{"dev token clear OPS", "PATCH", "/api/issues/OPS-1", e.devOnly, `{"due_date":""}`, 403},
		{"dev token create OPS", "POST", "/api/issues", e.devOnly, `{"project_ref":"OPS","title":"x","due_date":"2030-01-01"}`, 403},
	}
	for _, c := range cases {
		if code, b := call(t, c.method, e.url+c.path, c.tok, c.body); code != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, code, b, c.want)
		}
	}
	if d := e.due(t, "DEV-1"); d != "2000-01-01" {
		t.Fatalf("DEV-1 due changed by a refused call: %q", d)
	}
	if d := e.due(t, "OPS-1"); d != "2000-01-01" {
		t.Fatalf("OPS-1 due changed by a refused call: %q", d)
	}
	if all, _ := e.srv.store.ListIssues(db.IssueFilter{}); len(all) != 2 {
		t.Fatalf("a refused create made an issue: %d issues", len(all))
	}
	// Allowed: the member, the full token, the DEV token in DEV.
	for _, c := range []struct{ tok, d string }{{e.member, "2030-01-01"}, {e.full, "2030-01-02"}, {e.devOnly, "2030-01-03"}} {
		if code, b := call(t, "PATCH", e.url+"/api/issues/DEV-1", c.tok, `{"due_date":"`+c.d+`"}`); code != 200 {
			t.Fatalf("allowed patch: %d %s", code, b)
		}
		if got := e.due(t, "DEV-1"); got != c.d {
			t.Fatalf("due = %q, want %q", got, c.d)
		}
	}
	// A disabled member's session stops setting dates.
	users, _ := e.srv.store.ListUsers()
	var memberID string
	for _, u := range users {
		if u.Email == "member@velo.dev" {
			memberID = u.ID
		}
	}
	if code, b := call(t, "PATCH", e.url+"/api/users/"+memberID, e.admin, `{"disabled":true}`); code != 200 {
		t.Fatalf("disable: %d %s", code, b)
	}
	if code, _ := call(t, "PATCH", e.url+"/api/issues/DEV-1", e.member, `{"due_date":""}`); code != 401 && code != 403 {
		t.Fatalf("disabled member patched: %d", code)
	}
	if got := e.due(t, "DEV-1"); got != "2030-01-03" {
		t.Fatalf("disabled member changed due to %q", got)
	}
}

// Wrong JSON types and absurd values are 400s and change nothing.
func TestQADueDateHTTPBadInput(t *testing.T) {
	e := qaDueSetup(t)
	long := strings.Repeat("9", 100000)
	for _, body := range []string{
		`{"due_date":20261231}`, `{"due_date":true}`, `{"due_date":["2026-12-31"]}`, `{"due_date":{"d":"2026-12-31"}}`,
		`{"due_date":"2026-02-29"}`, `{"due_date":"2026-12-31T00:00:00Z"}`, `{"due_date":"` + long + `"}`,
		`{"due_date":"２０２６-１２-３１"}`, `{"due_date":" 2026-12-31"}`, `{"due_date":"2026-12-31","title":""}`,
	} {
		code, b := call(t, "PATCH", e.url+"/api/issues/DEV-1", e.admin, body)
		if code != http.StatusBadRequest {
			t.Errorf("PATCH %.60s: %d %.200s, want 400", body, code, b)
		}
		if !strings.Contains(b, `"error"`) {
			t.Errorf("PATCH %.60s: no error message: %.200s", body, b)
		}
		cb := strings.Replace(body, "{", `{"project_ref":"DEV","title":"x",`, 1)
		if strings.Contains(body, `"title":""`) {
			cb = `{"project_ref":"DEV","title":"","due_date":"2026-12-31"}`
		}
		if code, b := call(t, "POST", e.url+"/api/issues", e.admin, cb); code != http.StatusBadRequest {
			t.Errorf("POST %.60s: %d %.200s, want 400", cb, code, b)
		}
	}
	if d := e.due(t, "DEV-1"); d != "2000-01-01" {
		t.Fatalf("a refused patch changed the due date to %q", d)
	}
	if all, _ := e.srv.store.ListIssues(db.IssueFilter{ProjectRef: "DEV"}); len(all) != 1 {
		t.Fatalf("refused creates made issues: %d", len(all))
	}
}

// A restricted stream gets DEV due date changes, with the date in the
// payload, and never OPS ones; clearing sends a payload without due_date.
func TestQADueDateSSEScope(t *testing.T) {
	e := qaDueSetup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.url+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+e.devOnly)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	rd := bufio.NewReader(resp.Body)
	rd.ReadString('\n') // connected

	call(t, "PATCH", e.url+"/api/issues/OPS-1", e.admin, `{"due_date":"2031-03-03"}`)
	call(t, "PATCH", e.url+"/api/issues/OPS-1", e.admin, `{"due_date":""}`)
	call(t, "PATCH", e.url+"/api/issues/DEV-1", e.admin, `{"due_date":"2032-04-04"}`)
	call(t, "PATCH", e.url+"/api/issues/DEV-1", e.admin, `{"due_date":""}`)
	call(t, "PATCH", e.url+"/api/issues/DEV-1", e.admin, `{"title":"dev end"}`)

	var devEvents []map[string]any
	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			t.Fatalf("stream ended early: %v", err)
		}
		if strings.Contains(line, "OPS") || strings.Contains(line, "2031-03-03") {
			t.Fatalf("restricted stream received an OPS event: %s", line)
		}
		data, ok := strings.CutPrefix(strings.TrimSpace(line), "data: ")
		if !ok {
			continue
		}
		var ev struct {
			Type    string         `json:"type"`
			Payload map[string]any `json:"payload"`
		}
		if json.Unmarshal([]byte(data), &ev) != nil || ev.Type != "issue.updated" {
			continue
		}
		devEvents = append(devEvents, ev.Payload)
		if ev.Payload["title"] == "dev end" {
			break
		}
	}
	if len(devEvents) != 3 {
		t.Fatalf("DEV issue.updated events = %d, want 3: %v", len(devEvents), devEvents)
	}
	if devEvents[0]["due_date"] != "2032-04-04" {
		t.Errorf("set event due_date = %v", devEvents[0]["due_date"])
	}
	if v, ok := devEvents[1]["due_date"]; ok {
		t.Errorf("clear event still carries due_date %v", v)
	}
}

// The overdue filter, over HTTP, follows the token's projects and the
// server's local date, on both /api/issues and /api/search.
func TestQADueDateFilterScope(t *testing.T) {
	e := qaDueSetup(t)
	for _, path := range []string{"/api/issues?q=is:overdue", "/api/search?q=is:overdue", "/api/issues?q=has:due", "/api/issues?project=OPS&q=is:overdue"} {
		code, b := call(t, "GET", e.url+path, e.devOnly, "")
		if code != 200 || strings.Contains(b, "OPS-1") {
			t.Errorf("dev token %s: %d %s", path, code, b)
		}
		if !strings.Contains(path, "OPS") && !strings.Contains(b, "DEV-1") {
			t.Errorf("dev token %s misses DEV-1: %s", path, b)
		}
	}
	code, b := call(t, "GET", e.url+"/api/search?q=is:overdue", e.readOnly, "")
	if code != 200 || !strings.Contains(b, "DEV-1") || !strings.Contains(b, "OPS-1") {
		t.Fatalf("read-only search is:overdue: %d %s", code, b)
	}
	for _, q := range []string{"is:late", "has:due%20no:due", "has:due%20has:due", "due:2026-01-01", "has:deadline"} {
		if code, b := call(t, "GET", e.url+"/api/issues?q="+q, e.admin, ""); code != 400 {
			t.Errorf("q=%s: %d %s, want 400", q, code, b)
		}
	}
	// Saved filter with the new terms, over HTTP.
	if code, b := call(t, "POST", e.url+"/api/filters", e.admin, `{"name":"late","query":"is:overdue has:due"}`); code != http.StatusCreated && code != 200 {
		t.Fatalf("save filter: %d %s", code, b)
	}
	// Finishing the issue removes it from is:overdue; reopening brings it back.
	call(t, "PATCH", e.url+"/api/issues/DEV-1", e.admin, `{"state_id":"Done"}`)
	if _, b := call(t, "GET", e.url+"/api/issues?project=DEV&q=is:overdue", e.admin, ""); strings.Contains(b, "DEV-1") {
		t.Fatalf("a done issue is overdue: %s", b)
	}
	call(t, "PATCH", e.url+"/api/issues/DEV-1", e.admin, `{"state_id":"Canceled"}`)
	if _, b := call(t, "GET", e.url+"/api/issues?project=DEV&q=is:overdue", e.admin, ""); strings.Contains(b, "DEV-1") {
		t.Fatalf("a canceled issue is overdue: %s", b)
	}
	call(t, "PATCH", e.url+"/api/issues/DEV-1", e.admin, `{"state_id":"Todo"}`)
	if _, b := call(t, "GET", e.url+"/api/issues?project=DEV&q=is:overdue", e.admin, ""); !strings.Contains(b, "DEV-1") {
		t.Fatalf("a reopened past-due issue is not overdue: %s", b)
	}
}

// Parallel PATCHes over HTTP: every one answers 200, the final date is one
// of those sent, and the activity chain is consistent.
func TestQADueDateConcurrentHTTP(t *testing.T) {
	e := qaDueSetup(t)
	const n = 16
	var wg sync.WaitGroup
	codes := make(chan int, 2*n)
	for i := 0; i < n; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			c, _ := call(t, "PATCH", e.url+"/api/issues/DEV-1", e.full, fmt.Sprintf(`{"due_date":"2040-02-%02d"}`, i+1))
			codes <- c
		}(i)
		go func(i int) {
			defer wg.Done()
			c, _ := call(t, "PATCH", e.url+"/api/issues/DEV-1", e.admin, fmt.Sprintf(`{"priority":%d}`, i%5))
			codes <- c
		}(i)
	}
	wg.Wait()
	close(codes)
	for c := range codes {
		if c != 200 {
			t.Errorf("concurrent PATCH: %d", c)
		}
	}
	got := e.due(t, "DEV-1")
	if !strings.HasPrefix(got, "2040-02-") {
		t.Fatalf("final due date %q is none of those sent", got)
	}
	iss, _ := e.srv.store.GetIssue("DEV-1")
	acts, _ := e.srv.store.ListActivities(iss.ID)
	prev, count := "2000-01-01", 0
	for _, a := range acts {
		if a.Field == "due_date" {
			if a.OldValue != prev {
				t.Fatalf("activity chain broken: old %q after %q", a.OldValue, prev)
			}
			prev = a.NewValue
			count++
		}
	}
	if prev != got || count != n {
		t.Fatalf("activities: %d due_date entries ending %q; want %d ending %q", count, prev, n, got)
	}
}

// The batch import endpoint refuses a bad due date with 400 in a dry run and
// a real one, writing nothing; a good one lands.
func TestQADueDateBatchImportHTTP(t *testing.T) {
	e := qaDueSetup(t)
	bad := `{"source":"qa","issues":[{"external_id":"A","title":"a","due_date":"2026-12-31"},{"external_id":"B","title":"b","due_date":"2026-13-01"}]}`
	for _, q := range []string{"?dry_run=1", ""} {
		code, b := call(t, "POST", e.url+"/api/projects/DEV/import"+q, e.admin, bad)
		if code != 400 || !strings.Contains(b, "due_date") {
			t.Errorf("import%s: %d %s, want 400 naming due_date", q, code, b)
		}
	}
	if code, b := call(t, "POST", e.url+"/api/projects/DEV/import", e.admin, `{"source":"qa","issues":[{"external_id":"A","title":"a","due_date":123}]}`); code != 400 {
		t.Errorf("numeric due_date: %d %s", code, b)
	}
	if all, _ := e.srv.store.ListIssues(db.IssueFilter{ProjectRef: "DEV"}); len(all) != 1 {
		t.Fatalf("refused imports wrote: %d issues", len(all))
	}
	if code, b := call(t, "POST", e.url+"/api/projects/DEV/import", e.devOnly, `{"source":"qa","issues":[{"external_id":"A","title":"a","due_date":"2024-02-29"}]}`); code != 200 && code != 201 {
		t.Fatalf("good import: %d %s", code, b)
	}
	if d := e.due(t, "DEV-2"); d != "2024-02-29" {
		t.Fatalf("imported due = %q", d)
	}
	if code, _ := call(t, "POST", e.url+"/api/projects/OPS/import", e.devOnly, `{"source":"qa","issues":[{"external_id":"A","title":"a","due_date":"2024-02-29"}]}`); code != 403 {
		t.Fatalf("dev token imported into OPS: %d", code)
	}
	if code, _ := call(t, "POST", e.url+"/api/projects/DEV/import", e.readOnly, `{"source":"qa","issues":[{"external_id":"Z","title":"z","due_date":"2024-02-29"}]}`); code != 403 {
		t.Fatalf("read-only token imported: %d", code)
	}
}

// Export over HTTP then project import over HTTP keeps every date.
func TestQADueDateExportImportHTTP(t *testing.T) {
	e := qaDueSetup(t)
	call(t, "POST", e.url+"/api/issues", e.admin, `{"project_ref":"DEV","title":"leap","due_date":"2024-02-29"}`)
	call(t, "POST", e.url+"/api/issues", e.admin, `{"project_ref":"DEV","title":"none"}`)
	code, b := call(t, "GET", e.url+"/api/projects/DEV/export", e.admin, "")
	if code != 200 {
		t.Fatalf("export: %d %s", code, b)
	}
	b = strings.Replace(b, `"key":"DEV"`, `"key":"CPY"`, 1)
	if code, rb := call(t, "POST", e.url+"/api/projects/import", e.admin, b); code != 200 && code != 201 {
		t.Fatalf("import: %d %s", code, rb)
	}
	want := map[string]string{"CPY-1": "2000-01-01", "CPY-2": "2024-02-29", "CPY-3": ""}
	for ref, d := range want {
		if got := e.due(t, ref); got != d {
			t.Errorf("%s due = %q, want %q", ref, got, d)
		}
	}
}
