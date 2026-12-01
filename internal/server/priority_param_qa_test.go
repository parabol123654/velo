package server

import (
	"encoding/json"
	"net/url"
	"sort"
	"strings"
	"testing"
)

// QA: every shape of the priority parameter on GET /api/issues. Valid integers
// 0-4 filter (0 = no priority); anything else is a 400 naming the value, and
// nothing silently returns every issue.
func TestQAListIssuesPriorityShapes(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	for _, in := range []string{
		`{"project_ref":"DEV","title":"none one"}`,                // DEV-1
		`{"project_ref":"DEV","title":"low one","priority":1}`,    // DEV-2
		`{"project_ref":"DEV","title":"high one","priority":3}`,   // DEV-3
		`{"project_ref":"DEV","title":"urgent one","priority":4}`, // DEV-4
	} {
		if code, b := call(t, "POST", ts.URL+"/api/issues", admin, in); code >= 300 {
			t.Fatalf("create %s: %d %s", in, code, b)
		}
	}
	ids := func(b string) string {
		var issues []struct{ Identifier string }
		if err := json.Unmarshal([]byte(b), &issues); err != nil {
			t.Fatalf("bad JSON %v: %s", err, b)
		}
		var out []string
		for _, it := range issues {
			out = append(out, it.Identifier)
		}
		sort.Strings(out)
		return strings.Join(out, ",")
	}
	get := func(raw string) (int, string) {
		return call(t, "GET", ts.URL+"/api/issues?project=DEV&"+raw, admin, "")
	}

	for raw, want := range map[string]string{
		"priority=0":                   "DEV-1",
		"priority=1":                   "DEV-2",
		"priority=3":                   "DEV-3",
		"priority=4":                   "DEV-4",
		"priority=2":                   "",
		"priority=03":                  "DEV-3", // Atoi: leading zero is still 3
		"priority=%2B3":                "DEV-3", // "+3"
		"":                             "DEV-1,DEV-2,DEV-3,DEV-4",
		"priority=":                    "DEV-1,DEV-2,DEV-3,DEV-4", // empty means no filter
		"priority=4&q=urgent":          "DEV-4",
		"priority=0&q=is:open":         "DEV-1",
		"priority=1&q=priority%3Ahigh": "!both", // same field both ways
	} {
		code, b := get(raw)
		if want == "!both" {
			if code != 400 || !strings.Contains(b, "both as a parameter") {
				t.Errorf("%s: %d %s, want 400 both as a parameter", raw, code, b)
			}
			continue
		}
		if code != 200 {
			t.Errorf("%s: %d %s", raw, code, b)
			continue
		}
		if got := ids(b); got != want {
			t.Errorf("%s: got [%s] want [%s]", raw, got, want)
		}
	}

	for _, bad := range []string{
		"urgent", "high", "none", " 3", "3 ", "4.0", "3.5", "1e0", "0x3", "-0x1",
		"-1", "5", "100", "99999999999999999999", "-99999999999999999999",
		"9223372036854775807", "NaN", "true", "٣", // Arabic-Indic digit three
		"3\x00", "%",
	} {
		code, b := get("priority=" + url.QueryEscape(bad))
		if code != 400 || !strings.Contains(b, "priority") {
			t.Errorf("priority=%q: %d %s, want a 400 about priority", bad, code, b)
		}
		if code == 400 && strings.Contains(b, "DEV-") {
			t.Errorf("priority=%q: 400 body leaks issues: %s", bad, b)
		}
	}
	// A bad priority together with a q that also sets priority still 400s.
	if code, b := get("priority=urgent&q=priority%3A4"); code != 400 {
		t.Errorf("priority=urgent with q priority: %d %s", code, b)
	}
}

// QA: a repeated priority parameter. Only the first value is read, so a
// second, invalid value is not checked. Documented as observed behaviour.
func TestQAListIssuesPriorityRepeated(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"low one","priority":1}`)
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"urgent one","priority":4}`)

	// priority=&priority=urgent: the first (empty) value wins, so "urgent" is
	// ignored and every issue comes back: the silent "list everything" the
	// change set out to remove.
	code, b := call(t, "GET", ts.URL+"/api/issues?project=DEV&priority=&priority=urgent", admin, "")
	if code != 400 {
		t.Errorf("priority=&priority=urgent: %d (lists %d issues), want a 400 naming urgent", code, strings.Count(b, `"identifier"`))
	}
	code, b = call(t, "GET", ts.URL+"/api/issues?project=DEV&priority=4&priority=urgent", admin, "")
	if code != 400 {
		t.Errorf("priority=4&priority=urgent: %d (lists %d issues), want a 400", code, strings.Count(b, `"identifier"`))
	}
	// Round 2: every repeated form is a 400 that says so, even when the
	// values agree or are empty, and with q set too.
	for _, raw := range []string{"priority=4&priority=4", "priority=&priority=", "priority=1&q=x&priority=1", "priority=4&priority=urgent&q=priority%3A4"} {
		code, b := call(t, "GET", ts.URL+"/api/issues?project=DEV&"+raw, admin, "")
		if code != 400 || !strings.Contains(b, "priority once") || strings.Contains(b, "identifier") {
			t.Errorf("%s: %d %s, want a 400 'give priority once'", raw, code, b)
		}
	}
	// A single priority, and other repeated parameters, are unaffected.
	if code, b := call(t, "GET", ts.URL+"/api/issues?project=DEV&priority=4", admin, ""); code != 200 || strings.Count(b, `"identifier"`) != 1 {
		t.Errorf("single priority=4: %d %s", code, b)
	}
}

// QA: permissions are unchanged: no login is 401 even with a bad priority
// (the auth check comes first, nothing about the data leaks).
func TestQAListIssuesBadPriorityNoLogin(t *testing.T) {
	ts, _ := newTestServer(t)
	call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	if code, b := call(t, "GET", ts.URL+"/api/issues?priority=urgent", "", ""); code != 401 {
		t.Errorf("no login, bad priority: %d %s, want 401", code, b)
	}
}
