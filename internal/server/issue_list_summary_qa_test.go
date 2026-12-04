package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// qaSumSetup: DEV (from xoSetup, issue "orig") plus issues with descriptions,
// labels, an assignee, a cycle, a parent and a blocking link, and OPS with
// one issue; returns the base URL, an admin session and a DEV-only token.
func qaSumSetup(t *testing.T) (base, admin, devTok string) {
	t.Helper()
	base, _, admin, _ = xoSetup(t)
	must := func(method, path, body string, want int) string {
		t.Helper()
		c, b := call(t, method, base+path, admin, body)
		if c != want {
			t.Fatalf("%s %s: %d %s", method, path, c, b)
		}
		return b
	}
	must("POST", "/api/projects", `{"key":"OPS","name":"Ops"}`, http.StatusCreated)
	must("POST", "/api/projects/DEV/cycles", `{"name":"Sprint 1","status":"active"}`, http.StatusCreated)
	must("POST", "/api/issues", `{"project_ref":"DEV","title":"alpha","description":"zebra crossing","priority":3,"label_ids":["bug"]}`, http.StatusCreated)
	must("PATCH", "/api/issues/DEV-2", `{"cycle_id":"Sprint 1"}`, http.StatusOK)
	must("POST", "/api/issues", `{"project_ref":"DEV","title":"beta","description":"zebra stripes","parent_ref":"DEV-2","label_ids":["bug","feature"]}`, http.StatusCreated)
	must("POST", "/api/issues", `{"project_ref":"DEV","title":"gamma","description":"- [ ] item"}`, http.StatusCreated)
	must("POST", "/api/issues/DEV-2/links", `{"kind":"blocks","target":"DEV-4"}`, http.StatusCreated)
	must("POST", "/api/issues", `{"project_ref":"OPS","title":"ops","description":"zebra ops","label_ids":["bug"]}`, http.StatusCreated)
	// Assign alpha to the admin through the query syntax's "me".
	st := must("GET", "/api/auth/status", "", http.StatusOK)
	uid := between(st, `"user":{"id":"`, `"`)
	if uid == "" {
		t.Fatalf("no user id in %s", st)
	}
	must("PATCH", "/api/issues/DEV-2", `{"assignee_id":"`+uid+`"}`, http.StatusOK)
	b := must("POST", "/api/tokens", `{"name":"dev","projects":["DEV"]}`, http.StatusCreated)
	devTok = between(b, `"token":"`, `"`)
	if devTok == "" {
		t.Fatalf("no token in %s", b)
	}
	return base, admin, devTok
}

func qaSumList(t *testing.T, url, bearer string) []map[string]any {
	t.Helper()
	c, body := call(t, "GET", url, bearer, "")
	if c != http.StatusOK {
		t.Fatalf("GET %s: %d %s", url, c, body)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("GET %s: %v in %s", url, err, body)
	}
	return list
}

// QA gap 9: for every list filter, alone and with q, summary=1 returns the
// same issues in the same order with the same fields (labels included),
// except that each description is empty; for a session and for a token
// restricted to DEV (which never sees OPS either way).
func TestQAListSummaryWithEveryFilter(t *testing.T) {
	base, admin, devTok := qaSumSetup(t)
	queries := []string{
		"",
		"project=DEV",
		"project=OPS",
		"q=zebra",
		"project=DEV&q=zebra",
		"q=" + url.QueryEscape("label:bug label:feature"),
		"label=bug",
		"label=feature&q=zebra",
		"state=Todo",
		"category=unstarted",
		"assignee=admin@velo.dev",
		"assignee=none",
		"q=" + url.QueryEscape("assignee:me"),
		"unblocked=1",
		"unblocked=true&project=DEV",
		"q=" + url.QueryEscape("is:blocked"),
		"cycle=" + url.QueryEscape("Sprint 1"),
		"cycle=none&project=DEV",
		"priority=3",
		"q=" + url.QueryEscape("priority:>=2"),
		"parent=DEV-2",
		"parent=root",
		"q=" + url.QueryEscape("has:parent"),
		"limit=2",
		"q=DEV-3",
		"q=" + url.QueryEscape(`"zebra stripes"`),
		"label=nosuch",
	}
	for _, who := range []struct{ name, bearer string }{{"admin", admin}, {"dev token", devTok}} {
		for _, q := range queries {
			full := qaSumList(t, base+"/api/issues?"+q, who.bearer)
			sep := "&"
			if q == "" {
				sep = ""
			}
			short := qaSumList(t, base+"/api/issues?"+q+sep+"summary=1", who.bearer)
			if len(full) != len(short) {
				t.Errorf("%s %q: %d issues, %d with summary", who.name, q, len(full), len(short))
				continue
			}
			for i := range full {
				if d, ok := short[i]["description"]; !ok || d != "" {
					t.Errorf("%s %q: %v has description %#v (present %v), want \"\"", who.name, q, short[i]["identifier"], d, ok)
				}
				if who.bearer == devTok && short[i]["project_key"] != "DEV" {
					t.Errorf("dev token %q: sees %v", q, short[i]["identifier"])
				}
				f := full[i]
				f["description"] = ""
				if !reflect.DeepEqual(f, short[i]) {
					t.Errorf("%s %q: row %d differs beyond description:\nfull    %v\nsummary %v", who.name, q, i, f, short[i])
				}
			}
		}
	}
	// Sanity: the fixture really has descriptions and the filters bite.
	if l := qaSumList(t, base+"/api/issues?q=zebra&summary=1", admin); len(l) != 3 {
		t.Fatalf("q=zebra (only in descriptions): want 3 issues, got %d", len(l))
	}
	if l := qaSumList(t, base+"/api/issues?q=zebra&summary=1", devTok); len(l) != 2 {
		t.Fatalf("dev token q=zebra: want 2 issues, got %d", len(l))
	}
	if l := qaSumList(t, base+"/api/issues?project=DEV&summary=1&q="+url.QueryEscape("label:bug label:feature"), admin); len(l) != 1 || len(l[0]["labels"].([]any)) != 2 {
		t.Fatalf("labels in summary: %v", l)
	}
}

// QA: errors stay errors with summary=1, and a token for another project
// still cannot list a project it lacks.
func TestQAListSummaryErrors(t *testing.T) {
	base, admin, devTok := qaSumSetup(t)
	for _, q := range []string{
		"summary=1&priority=9",
		"summary=1&priority=x",
		"summary=1&q=" + url.QueryEscape("bad:x"),
		"summary=1&q=" + url.QueryEscape(`"open`),
		"summary=1&priority=1&q=" + url.QueryEscape("priority:2"),
	} {
		if c, b := call(t, "GET", base+"/api/issues?"+q, admin, ""); c != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d %s", q, c, b)
		}
	}
	if c, _ := call(t, "GET", base+"/api/issues?summary=1", "", ""); c != http.StatusUnauthorized {
		t.Errorf("no login: want 401, got %d", c)
	}
	c, b := call(t, "GET", base+"/api/issues?project=OPS&summary=1", devTok, "")
	if c == http.StatusOK {
		var l []map[string]any
		_ = json.Unmarshal([]byte(b), &l)
		if len(l) != 0 {
			t.Errorf("DEV token lists OPS with summary: %s", b)
		}
	}
}

// QA: only summary=1 drops descriptions; summary=0, empty or absent keep them,
// and detail=1 changes nothing on the list. The single-issue GET ignores
// summary (the drawer needs the description).
func TestQASummaryValues(t *testing.T) {
	base, admin, _ := qaSumSetup(t)
	descOf := func(q string) string {
		t.Helper()
		for _, it := range qaSumList(t, base+"/api/issues?project=DEV&"+q, admin) {
			if it["identifier"] == "DEV-2" {
				return it["description"].(string)
			}
		}
		t.Fatalf("%s: DEV-2 not listed", q)
		return ""
	}
	for _, q := range []string{"summary=0", "summary=", "x=1", "detail=1", "summary=false"} {
		if d := descOf(q); d != "zebra crossing" {
			t.Errorf("%s: description %q, want it kept", q, d)
		}
	}
	for _, q := range []string{"summary=1", "summary=1&detail=1", "detail=1&summary=1"} {
		if d := descOf(q); d != "" {
			t.Errorf("%s: description %q, want empty", q, d)
		}
	}
	for _, path := range []string{"/api/issues/DEV-2?summary=1", "/api/issues/DEV-2?detail=1&summary=1"} {
		c, b := call(t, "GET", base+path, admin, "")
		if c != http.StatusOK || !strings.Contains(b, `"description":"zebra crossing"`) {
			t.Errorf("GET %s: %d, description lost: %s", path, c, b)
		}
	}
}

// QA: the same handler takes unblocked=true as well as 1, and dry_run takes
// true or refuses anything else; summary=true is neither honoured nor
// refused, so a client that writes it silently gets every description.
func TestQASummaryTrueIsNotSilentlyIgnored(t *testing.T) {
	base, admin, _ := qaSumSetup(t)
	for _, v := range []string{"true", "yes", "2"} {
		c, b := call(t, "GET", base+"/api/issues?project=DEV&summary="+v, admin, "")
		if c == http.StatusOK && strings.Contains(b, "zebra crossing") {
			t.Errorf("summary=%s: 200 with descriptions; want them left out (true) or a 400", v)
		}
	}
}

// QA: after an update the next summary list shows the new title and labels
// but still no description; the PATCH answer and the SSE payload keep it.
func TestQASummaryAfterUpdate(t *testing.T) {
	base, admin, _ := qaSumSetup(t)
	c, b := call(t, "PATCH", base+"/api/issues/DEV-2", admin, `{"title":"alpha2","label_ids":["chore"],"description":"new body"}`)
	if c != http.StatusOK || !strings.Contains(b, `"description":"new body"`) {
		t.Fatalf("patch: %d %s", c, b)
	}
	for _, it := range qaSumList(t, base+"/api/issues?project=DEV&summary=1", admin) {
		if it["identifier"] != "DEV-2" {
			continue
		}
		labels := it["labels"].([]any)
		if it["title"] != "alpha2" || it["description"] != "" || len(labels) != 1 || labels[0].(map[string]any)["name"] != "chore" {
			t.Fatalf("summary after update: %v", it)
		}
		return
	}
	t.Fatal("DEV-2 not listed")
}
