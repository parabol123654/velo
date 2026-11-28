package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func qaCycSetup(t *testing.T) (url, admin string) {
	t.Helper()
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	return ts.URL, sessionOf(t, body)
}

// Over HTTP: cycles of every status made through the API, issues in them,
// export, import under another key: 201, the cycles and issue cycles come
// back as they were.
func TestQAImportCyclesRoundTripHTTP(t *testing.T) {
	url, admin := qaCycSetup(t)
	call(t, "POST", url+"/api/projects", admin, `{"key":"SRC","name":"Source"}`)
	cycleIDs := map[string]string{}
	for name, status := range map[string]string{"Đợt 1": "completed", "Sprint 2": "active", "Τέλος": "upcoming"} {
		code, b := call(t, "POST", url+"/api/projects/SRC/cycles", admin, `{"name":"`+name+`","status":"`+status+`","start_date":"2026-01-01"}`)
		if code != http.StatusCreated {
			t.Fatalf("create cycle %s: %d %s", name, code, b)
		}
		cycleIDs[name] = idOf(b)
	}
	for _, name := range []string{"Đợt 1", "Sprint 2", "Τέλος"} {
		if code, b := call(t, "POST", url+"/api/issues", admin, `{"project_ref":"SRC","title":"in `+name+`","cycle_id":"`+cycleIDs[name]+`"}`); code != http.StatusCreated {
			t.Fatalf("create issue: %d %s", code, b)
		}
	}
	code, exported := call(t, "GET", url+"/api/projects/SRC/export?format=json", admin, "")
	if code != http.StatusOK {
		t.Fatalf("export: %d %s", code, exported)
	}
	var bundle map[string]any
	if err := json.Unmarshal([]byte(exported), &bundle); err != nil {
		t.Fatal(err)
	}
	bundle["project"].(map[string]any)["key"] = "DST"
	raw, _ := json.Marshal(bundle)
	if code, b := call(t, "POST", url+"/api/projects/import", admin, string(raw)); code != http.StatusCreated {
		t.Fatalf("import: %d %s", code, b)
	}
	code, b := call(t, "GET", url+"/api/projects/DST/cycles", admin, "")
	if code != http.StatusOK {
		t.Fatalf("cycles: %d %s", code, b)
	}
	var cycles []struct {
		Name, Status, StartDate string
		IssueCount              int `json:"issue_count"`
	}
	_ = json.Unmarshal([]byte(b), &cycles)
	got := map[string]string{}
	for _, c := range cycles {
		got[c.Name] = c.Status
		if c.IssueCount != 1 {
			t.Errorf("cycle %s: %d issues, want 1", c.Name, c.IssueCount)
		}
	}
	if len(cycles) != 3 || got["Đợt 1"] != "completed" || got["Sprint 2"] != "active" || got["Τέλος"] != "upcoming" {
		t.Fatalf("DST cycles: %s", b)
	}
	for i, name := range []string{"Đợt 1", "Sprint 2", "Τέλος"} {
		code, b := call(t, "GET", url+"/api/issues/DST-"+string(rune('1'+i)), admin, "")
		if code != http.StatusOK || !strings.Contains(b, `"cycle_name":"`+name+`"`) {
			t.Fatalf("DST-%d: %d %s", i+1, code, b)
		}
	}
}

// Bad bundles are 400s that name the problem; wrong JSON types are 400s
// too, never 500; no project appears; and no project.created event is sent
// for a refused import (the first event a board sees is the later good one).
func TestQAImportBadCyclesHTTP(t *testing.T) {
	url, admin := qaCycSetup(t)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", url+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	events := bufio.NewReader(resp.Body)
	events.ReadString('\n') // connected

	for _, tc := range []struct{ bundle, want string }{
		{`{"project":{"key":"BAD","name":"Bad"},"cycles":[{"name":"Sprint 1","status":"Active"}]}`, `cycle \"Sprint 1\" has an unknown status \"Active\"`},
		{`{"project":{"key":"BAD","name":"Bad"},"cycles":[{"name":"Sprint 1","status":" active"}]}`, `unknown status \" active\"`},
		{`{"project":{"key":"BAD","name":"Bad"},"cycles":[{"name":"   "}]}`, `cycle with no name`},
		{`{"project":{"key":"BAD","name":"Bad"},"cycles":[{"name":"Đợt 1"}],"issues":[{"identifier":"OLD-1","title":"x","cycle_name":"Đợt 2"},{"identifier":"OLD-2","title":"y","cycle_name":"ĐỢT 1"}]}`, `issues use cycles the bundle does not define: OLD-1: \"Đợt 2\"`},
		{`{"project":{"key":"BAD","name":"Bad"},"cycles":[{"name":"Sprint 1","status":1}]}`, `invalid JSON`},
		{`{"project":{"key":"BAD","name":"Bad"},"cycles":{"name":"Sprint 1"}}`, `invalid JSON`},
		{`{"project":{"key":"BAD","name":"Bad"},"issues":[{"identifier":"OLD-1","title":"x","cycle_name":["Sprint 1"]}]}`, `invalid JSON`},
	} {
		code, b := call(t, "POST", url+"/api/projects/import", admin, tc.bundle)
		if code != http.StatusBadRequest || !strings.Contains(b, tc.want) {
			t.Fatalf("%s: %d %s, want 400 containing %s", tc.bundle, code, b, tc.want)
		}
	}
	if code, _ := call(t, "GET", url+"/api/projects/BAD", admin, ""); code != http.StatusNotFound {
		t.Fatalf("refused imports created the project: %d", code)
	}
	if code, b := call(t, "GET", url+"/api/projects", admin, ""); code != http.StatusOK || strings.Contains(b, `"BAD"`) {
		t.Fatalf("project list: %d %s", code, b)
	}

	if code, b := call(t, "POST", url+"/api/projects/import", admin, `{"project":{"key":"GOOD","name":"Good"},"cycles":[{"name":"Đợt 1"}],"issues":[{"identifier":"OLD-1","title":"x","cycle_name":"đợt 1"}]}`); code != http.StatusCreated {
		t.Fatalf("good import: %d %s", code, b)
	}
	for {
		line, err := events.ReadString('\n')
		if err != nil {
			t.Fatalf("no project.created event: %v", err)
		}
		if strings.HasPrefix(line, "data:") && strings.Contains(line, "project.created") {
			if !strings.Contains(line, `"GOOD"`) {
				t.Fatalf("first project.created is not the good import: %s", line)
			}
			break
		}
	}
}

// PATCH /api/cycles/{id} and the batch import endpoint accept and refuse
// the same statuses as before the shared set.
func TestQACycleStatusesHTTP(t *testing.T) {
	url, admin := qaCycSetup(t)
	call(t, "POST", url+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	code, b := call(t, "POST", url+"/api/projects/DEV/cycles", admin, `{"name":"S"}`)
	if code != http.StatusCreated || !strings.Contains(b, `"status":"active"`) {
		t.Fatalf("create cycle with no status: %d %s", code, b)
	}
	id := idOf(b)
	for _, s := range []string{"upcoming", "completed", "active"} {
		if code, b := call(t, "PATCH", url+"/api/cycles/"+id, admin, `{"status":"`+s+`"}`); code != http.StatusOK || !strings.Contains(b, `"status":"`+s+`"`) {
			t.Fatalf("PATCH %s: %d %s", s, code, b)
		}
	}
	for _, s := range []string{"", "Active", " active", "done"} {
		if code, b := call(t, "PATCH", url+"/api/cycles/"+id, admin, `{"status":"`+s+`"}`); code != http.StatusBadRequest {
			t.Fatalf("PATCH %q: %d %s, want 400", s, code, b)
		}
		if code, b := call(t, "POST", url+"/api/projects/DEV/cycles", admin, `{"name":"T","status":"`+s+`"}`); s != "" && code != http.StatusBadRequest {
			t.Fatalf("POST cycle %q: %d %s, want 400", s, code, b)
		}
	}
	for _, s := range []string{"Active", "done"} {
		code, b := call(t, "POST", url+"/api/projects/DEV/import", admin, `{"source":"qa","cycles":[{"name":"Sprint","status":"`+s+`"}],"issues":[{"external_id":"1","title":"a","cycle":"Sprint"}]}`)
		if code != http.StatusBadRequest || !strings.Contains(b, `invalid status`) {
			t.Fatalf("batch status %q: %d %s", s, code, b)
		}
	}
	code, b = call(t, "POST", url+"/api/projects/DEV/import", admin, `{"source":"qa","cycles":[{"name":"Sprint","status":"completed"}],"issues":[{"external_id":"1","title":"a","cycle":"sprint"}]}`)
	if code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("batch valid status: %d %s", code, b)
	}
	code, b = call(t, "GET", url+"/api/projects/DEV/cycles", admin, "")
	if code != http.StatusOK || !strings.Contains(b, `"status":"completed"`) {
		t.Fatalf("batch cycle: %d %s", code, b)
	}
}
