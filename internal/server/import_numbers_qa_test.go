package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"
)

// QA for Known gap 20 over HTTP: JSON export, delete, import keeps every
// issue's KEY-N, gaps included, with everything that hangs off the numbers.

type qaNumIssue struct {
	Identifier       string `json:"identifier"`
	Number           int    `json:"number"`
	Title            string `json:"title"`
	Description      string `json:"description"`
	StateName        string `json:"state_name"`
	ParentIdentifier string `json:"parent_identifier"`
	CycleName        string `json:"cycle_name"`
	Priority         int    `json:"priority"`
	Labels           []struct {
		Name string `json:"name"`
	} `json:"labels"`
	Links []struct {
		Kind  string `json:"kind"`
		Issue struct {
			Identifier string `json:"identifier"`
		} `json:"issue"`
	} `json:"links"`
}

func qaNumMust(t *testing.T, method, url, tok, body string, want int) string {
	t.Helper()
	c, b := call(t, method, url, tok, body)
	if c != want {
		t.Fatalf("%s %s %s: %d %s, want %d", method, url, body, c, b, want)
	}
	return b
}

// qaNumSnapshot describes the project: the board, column by column in
// order, and for every issue its number, title, description, state, parent,
// cycle, labels, links and comments, all by identifier.
func qaNumSnapshot(t *testing.T, url, tok, key string) (board []string, detail map[string]string) {
	t.Helper()
	var list []qaNumIssue
	if err := json.Unmarshal([]byte(qaNumMust(t, "GET", url+"/api/issues?project="+key, tok, "", 200)), &list); err != nil {
		t.Fatal(err)
	}
	detail = map[string]string{}
	for _, it := range list {
		board = append(board, it.StateName+":"+it.Identifier)
		var full qaNumIssue
		if err := json.Unmarshal([]byte(qaNumMust(t, "GET", url+"/api/issues/"+it.Identifier, tok, "", 200)), &full); err != nil {
			t.Fatal(err)
		}
		var labels, links []string
		for _, l := range full.Labels {
			labels = append(labels, l.Name)
		}
		for _, l := range full.Links {
			links = append(links, l.Kind+" "+l.Issue.Identifier)
		}
		sort.Strings(labels)
		sort.Strings(links)
		var comments []struct {
			Body string `json:"body"`
		}
		if err := json.Unmarshal([]byte(qaNumMust(t, "GET", url+"/api/issues/"+it.Identifier+"/comments", tok, "", 200)), &comments); err != nil {
			t.Fatal(err)
		}
		var bodies []string
		for _, c := range comments {
			bodies = append(bodies, c.Body)
		}
		if full.Number <= 0 || full.Identifier != fmt.Sprintf("%s-%d", key, full.Number) {
			t.Errorf("%s has number %d", full.Identifier, full.Number)
		}
		detail[full.Identifier] = fmt.Sprintf("title=%q desc=%q state=%s parent=%s cycle=%s prio=%d labels=%v links=%v comments=%q",
			full.Title, full.Description, full.StateName, full.ParentIdentifier, full.CycleName, full.Priority, labels, links, bodies)
	}
	return board, detail
}

// qaNumBuild makes project DEV over HTTP: custom labels, a cycle, issues in
// several states (some moved so the board order differs from the numbers),
// sub-issues, links of every kind, comments mentioning other issues, and
// deleted issues leaving gaps, the last number among them.
func qaNumBuild(t *testing.T, url, tok string) {
	t.Helper()
	labelID := map[string]string{}
	for _, n := range []string{"qa-bug", "Lỗi"} {
		var l struct{ ID string }
		_ = json.Unmarshal([]byte(qaNumMust(t, "POST", url+"/api/projects/DEV/labels", tok, `{"name":"`+n+`"}`, 201)), &l)
		labelID[n] = l.ID
	}
	var cy struct{ ID string }
	_ = json.Unmarshal([]byte(qaNumMust(t, "POST", url+"/api/projects/DEV/cycles", tok, `{"name":"Sprint 1"}`, 201)), &cy)

	mk := func(body string) {
		t.Helper()
		qaNumMust(t, "POST", url+"/api/issues", tok, `{"project_ref":"DEV",`+body+`}`, 201)
	}
	mk(`"title":"one","state_id":"Todo","label_ids":["` + labelID["qa-bug"] + `"]`)                   // DEV-1
	mk(`"title":"two","state_id":"Backlog","description":"see DEV-1 and DEV-4","priority":3`)         // DEV-2
	mk(`"title":"three (deleted)"`)                                                                   // DEV-3
	mk(`"title":"four","state_id":"Todo","cycle_id":"` + cy.ID + `"`)                                 // DEV-4
	mk(`"title":"five","state_id":"In Progress","label_ids":["` + labelID["Lỗi"] + `"]`)              // DEV-5
	mk(`"title":"six, child of four","parent_ref":"DEV-4","state_id":"Todo"`)                         // DEV-6
	mk(`"title":"seven, child of six","parent_ref":"DEV-6","description":"parent DEV-6, root DEV-4"`) // DEV-7
	mk(`"title":"eight","state_id":"Done"`)                                                           // DEV-8
	mk(`"title":"nine (deleted)"`)                                                                    // DEV-9
	mk(`"title":"ten","state_id":"Todo"`)                                                             // DEV-10
	mk(`"title":"eleven (deleted, the last number)"`)                                                 // DEV-11

	// Board order unlike number order: DEV-10 to the top of Todo, DEV-1 below DEV-6.
	qaNumMust(t, "PATCH", url+"/api/issues/DEV-10", tok, `{"position":1}`, 200)
	qaNumMust(t, "PATCH", url+"/api/issues/DEV-1", tok, `{"position":999999}`, 200)

	for _, l := range []struct{ src, kind, dst string }{
		{"DEV-2", "blocks", "DEV-10"},
		{"DEV-5", "blocked_by", "DEV-1"},
		{"DEV-4", "relates", "DEV-8"},
		{"DEV-8", "duplicates", "DEV-2"},
		{"DEV-1", "duplicated_by", "DEV-10"},
	} {
		qaNumMust(t, "POST", url+"/api/issues/"+l.src+"/links", tok, `{"kind":"`+l.kind+`","target":"`+l.dst+`"}`, 201)
	}
	qaNumMust(t, "POST", url+"/api/issues/DEV-1/comments", tok, `{"body":"duplicate of DEV-10? see DEV-2"}`, 201)
	qaNumMust(t, "POST", url+"/api/issues/DEV-1/comments", tok, `{"body":"second comment"}`, 201)
	qaNumMust(t, "POST", url+"/api/issues/DEV-7/comments", tok, `{"body":"DEV-5 first"}`, 201)
	for _, ref := range []string{"DEV-3", "DEV-9", "DEV-11"} {
		qaNumMust(t, "DELETE", url+"/api/issues/"+ref, tok, "", 200)
	}
}

// Full round trip over HTTP: export JSON, delete the project, import. Every
// issue keeps its KEY-N (gaps stay gaps), references written in text point
// at the same titles, the board order per column is unchanged, the answer is
// 201 with the project and issue_seq, SSE sends project.created, and the
// next issue continues after the highest number the project used (DEV-12,
// though DEV-11 was deleted before the export).
func TestQAImportKeepsNumbersHTTPRoundTrip(t *testing.T) {
	url, _, admin := importQASetup(t)
	qaNumBuild(t, url, admin)
	boardBefore, before := qaNumSnapshot(t, url, admin, "DEV")
	if len(before) != 8 {
		t.Fatalf("setup: %d issues, want 8: %v", len(before), boardBefore)
	}
	if !strings.Contains(before["DEV-1"], "duplicated_by DEV-10") || !strings.Contains(before["DEV-7"], "parent=DEV-6") || !strings.Contains(before["DEV-1"], "second comment") {
		t.Fatalf("snapshot misses links, parents or comments: %v", before)
	}
	bundle := qaNumMust(t, "GET", url+"/api/projects/DEV/export?format=json", admin, "", 200)
	qaNumMust(t, "DELETE", url+"/api/projects/DEV", admin, "", 200)

	next := sseTypes(t, url, admin)
	var res struct {
		Key      string `json:"key"`
		IssueSeq int    `json:"issue_seq"`
	}
	if err := json.Unmarshal([]byte(qaNumMust(t, "POST", url+"/api/projects/import", admin, bundle, 201)), &res); err != nil {
		t.Fatal(err)
	}
	if res.Key != "DEV" || res.IssueSeq != 11 {
		t.Errorf("import answer key %q issue_seq %d, want DEV and 11", res.Key, res.IssueSeq)
	}
	if ev := next(); !strings.Contains(ev, "project.created") {
		t.Errorf("first event after import: %s, want project.created", ev)
	}

	boardAfter, after := qaNumSnapshot(t, url, admin, "DEV")
	if strings.Join(boardAfter, ",") != strings.Join(boardBefore, ",") {
		t.Errorf("board order changed:\nbefore %v\nafter  %v", boardBefore, boardAfter)
	}
	for ref, want := range before {
		if after[ref] != want {
			t.Errorf("%s changed:\nbefore %s\nafter  %s", ref, want, after[ref])
		}
	}
	for _, gone := range []string{"DEV-3", "DEV-9", "DEV-11"} {
		if c, b := call(t, "GET", url+"/api/issues/"+gone, admin, ""); c != http.StatusNotFound {
			t.Errorf("%s after import: %d %s, want 404 (it was deleted before the export)", gone, c, b)
		}
	}
	// "see DEV-1 and DEV-4" in DEV-2 still names the same titles.
	for ref, title := range map[string]string{"DEV-1": `"one"`, "DEV-4": `"four"`, "DEV-10": `"ten"`, "DEV-6": `"six, child of four"`} {
		if !strings.Contains(after[ref], "title="+title) {
			t.Errorf("%s is %s, want title %s", ref, after[ref], title)
		}
	}
	b := qaNumMust(t, "POST", url+"/api/issues", admin, `{"project_ref":"DEV","title":"new"}`, 201)
	if !strings.Contains(b, `"identifier":"DEV-12"`) {
		t.Errorf("next issue %s, want DEV-12", b)
	}

	// The same file under a new key: 201 with the same numbers; again: 409
	// and CPY unchanged.
	cpy := strings.Replace(bundle, `"key":"DEV"`, `"key":"CPY"`, 1)
	qaNumMust(t, "POST", url+"/api/projects/import", admin, cpy, 201)
	boardCpy, detailCpy := qaNumSnapshot(t, url, admin, "CPY")
	for ref := range before {
		n := strings.TrimPrefix(ref, "DEV-")
		if _, ok := detailCpy["CPY-"+n]; !ok {
			t.Errorf("CPY-%s missing after import under a new key: %v", n, boardCpy)
		}
	}
	if c, b := call(t, "POST", url+"/api/projects/import", admin, cpy); c != http.StatusConflict {
		t.Errorf("second import under CPY: %d %s, want 409", c, b)
	}
	boardCpy2, detailCpy2 := qaNumSnapshot(t, url, admin, "CPY")
	if strings.Join(boardCpy2, ",") != strings.Join(boardCpy, ",") || len(detailCpy2) != len(detailCpy) {
		t.Errorf("refused second import changed CPY:\n%v\n%v", boardCpy, boardCpy2)
	}
	if b := qaNumMust(t, "POST", url+"/api/issues", admin, `{"project_ref":"CPY","title":"new"}`, 201); !strings.Contains(b, `"identifier":"CPY-12"`) {
		t.Errorf("next CPY issue %s, want CPY-12", b)
	}
}

// Limits over HTTP: a number or issue_seq of exactly 1,000,000,000 imports,
// one more is a 400 naming it and leaves no project; a number too big for
// the JSON field and a number of the wrong type are 400s; numbers only in
// identifiers (number 0) are numbered in order.
func TestQAImportNumberLimitsHTTP(t *testing.T) {
	url, _, admin := importQASetup(t)
	for _, tc := range []struct {
		name, body string
		code       int
		want       string
	}{
		{"max number", `{"project":{"key":"MAXN","name":"m"},"issues":[{"identifier":"X-1","number":1000000000,"title":"big"}]}`, 201, `"issue_seq":1000000000`},
		{"max seq", `{"project":{"key":"MAXS","name":"m","issue_seq":1000000000},"issues":[{"identifier":"X-1","number":1,"title":"a"}]}`, 201, `"issue_seq":1000000000`},
		{"number over", `{"project":{"key":"OVRN","name":"m"},"issues":[{"identifier":"X-1","number":1000000001,"title":"big"}]}`, 400, "1000000001"},
		{"seq over", `{"project":{"key":"OVRS","name":"m","issue_seq":1000000001},"issues":[{"identifier":"X-1","number":1,"title":"a"}]}`, 400, "1000000001"},
		{"number over int64", `{"project":{"key":"I64","name":"m"},"issues":[{"identifier":"X-1","number":99999999999999999999,"title":"a"}]}`, 400, ""},
		{"number as string", `{"project":{"key":"STR","name":"m"},"issues":[{"identifier":"X-1","number":"5","title":"a"}]}`, 400, ""},
		{"number as fraction", `{"project":{"key":"FRC","name":"m"},"issues":[{"identifier":"X-1","number":5.5,"title":"a"}]}`, 400, ""},
	} {
		c, b := call(t, "POST", url+"/api/projects/import", admin, tc.body)
		if c != tc.code || !strings.Contains(b, tc.want) {
			t.Errorf("%s: %d %s, want %d containing %q", tc.name, c, b, tc.code, tc.want)
		}
		if c != 201 {
			key := between(tc.body, `"key":"`, `"`)
			if c, b := call(t, "GET", url+"/api/projects/"+key, admin, ""); c != http.StatusNotFound {
				t.Errorf("%s: refused import left %s: %d %s", tc.name, key, c, b)
			}
		}
	}
	if b := qaNumMust(t, "GET", url+"/api/issues/MAXN-1000000000", admin, "", 200); !strings.Contains(b, `"number":1000000000`) {
		t.Errorf("MAXN-1000000000: %s", b)
	}
	if b := qaNumMust(t, "POST", url+"/api/issues", admin, `{"project_ref":"MAXN","title":"after"}`, 201); !strings.Contains(b, `"identifier":"MAXN-1000000001"`) {
		t.Errorf("issue after the maximum: %s", b)
	}
	if b := qaNumMust(t, "POST", url+"/api/issues", admin, `{"project_ref":"MAXS","title":"after"}`, 201); !strings.Contains(b, `"identifier":"MAXS-1000000001"`) {
		t.Errorf("issue after issue_seq 1e9: %s", b)
	}

	// Numbers only in identifiers: in bundle order, from 1.
	qaNumMust(t, "POST", url+"/api/projects/import", admin, `{"project":{"key":"IDS","name":"i"},"issues":[
		{"identifier":"OLD-9","title":"nine","parent_identifier":"OLD-4"},{"identifier":"OLD-4","title":"four"}],
		"links":[{"source":"OLD-4","kind":"blocks","target":"OLD-9"}]}`, 201)
	if b := qaNumMust(t, "GET", url+"/api/issues/IDS-1", admin, "", 200); !strings.Contains(b, `"title":"nine"`) || !strings.Contains(b, `"parent_identifier":"IDS-2"`) || !strings.Contains(b, `"blocked_by"`) {
		t.Errorf("IDS-1: %s", b)
	}
	if c, b := call(t, "GET", url+"/api/issues/IDS-9", admin, ""); c != http.StatusNotFound {
		t.Errorf("IDS-9 exists: %d %s", c, b)
	}
}

// A bundle with numbers that fails after the project exists (a parent loop)
// leaves no project and no issues, sends no event, and the key is free: the
// fixed bundle then imports with its numbers and project.created is the
// first event.
func TestQAImportNumbersFailingBundleHTTP(t *testing.T) {
	url, _, admin := importQASetup(t)
	next := sseTypes(t, url, admin)
	loop := `{"project":{"key":"LOOP","name":"l","issue_seq":30},"issues":[
		{"identifier":"LOOP-20","number":20,"title":"a","parent_identifier":"LOOP-7"},
		{"identifier":"LOOP-7","number":7,"title":"b","parent_identifier":"LOOP-20"}]}`
	if c, b := call(t, "POST", url+"/api/projects/import", admin, loop); c != http.StatusBadRequest || !strings.Contains(b, "loop") {
		t.Fatalf("parent loop: %d %s, want 400 naming the loop", c, b)
	}
	if c, b := call(t, "GET", url+"/api/projects/LOOP", admin, ""); c != http.StatusNotFound {
		t.Fatalf("failed import left LOOP: %d %s", c, b)
	}
	for _, ref := range []string{"LOOP-7", "LOOP-20"} {
		if c, b := call(t, "GET", url+"/api/issues/"+ref, admin, ""); c != http.StatusNotFound {
			t.Errorf("failed import left %s: %d %s", ref, c, b)
		}
	}
	fixed := strings.Replace(loop, `,"parent_identifier":"LOOP-20"`, "", 1)
	qaNumMust(t, "POST", url+"/api/projects/import", admin, fixed, 201)
	if ev := next(); !strings.Contains(ev, "project.created") || !strings.Contains(ev, "LOOP") {
		t.Errorf("first event: %s, want the fixed import's project.created", ev)
	}
	if b := qaNumMust(t, "GET", url+"/api/issues/LOOP-20", admin, "", 200); !strings.Contains(b, `"parent_identifier":"LOOP-7"`) {
		t.Errorf("LOOP-20: %s", b)
	}
	if b := qaNumMust(t, "POST", url+"/api/issues", admin, `{"project_ref":"LOOP","title":"n"}`, 201); !strings.Contains(b, `"identifier":"LOOP-31"`) {
		t.Errorf("next LOOP issue %s, want LOOP-31 (bundle issue_seq 30)", b)
	}
}
