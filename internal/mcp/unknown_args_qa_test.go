package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/web"
)

// QA for Known gap 24: create_issue and update_issue refuse arguments their
// schema does not list; other tools keep ignoring extras.

type qaUAEnv struct {
	api  *client.Client
	st   *db.Store
	mu   sync.Mutex
	reqs []string
}

func (e *qaUAEnv) reset() {
	e.mu.Lock()
	e.reqs = nil
	e.mu.Unlock()
}

func (e *qaUAEnv) requests() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.reqs...)
}

// qaUASetup makes project VELO with VELO-1 "One" and VELO-2 "Two", label
// "bug" (a default), cycle "C1", and records every HTTP request the MCP side makes.
func qaUASetup(t *testing.T) *qaUAEnv {
	t.Helper()
	dir := t.TempDir()
	st, err := db.Open(filepath.Join(dir, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	admin, err := st.CreateFirstAdmin("agent@velo.dev", "Agent", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	tok, _, err := st.CreateAPIToken(admin.ID, "MCP", db.TokenScope{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject("VELO", "Velo", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateCycle(p.ID, "C1", "", "", "", ""); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"One", "Two"} {
		if _, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "VELO", Title: title}); err != nil {
			t.Fatal(err)
		}
	}
	distFS, _ := web.DistFS()
	srv, err := server.New(st, dir, distFS)
	if err != nil {
		t.Fatal(err)
	}
	e := &qaUAEnv{st: st}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.reqs = append(e.reqs, r.Method+" "+r.URL.Path)
		e.mu.Unlock()
		srv.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	e.api = client.New(ts.URL, tok)
	return e
}

type qaUAResp struct {
	ID     int `json:"id"`
	Result *struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Tools []map[string]any `json:"tools"`
	} `json:"result"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (r qaUAResp) text() string {
	if r.Result == nil || len(r.Result.Content) == 0 {
		return ""
	}
	return r.Result.Content[0].Text
}

func (r qaUAResp) isError() bool { return r.Result != nil && r.Result.IsError }

func qaUAServe(t *testing.T, api *client.Client, allowDelete bool, lines ...string) []qaUAResp {
	t.Helper()
	var out bytes.Buffer
	if err := ServeStdio(strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, api, allowDelete); err != nil {
		t.Fatal(err)
	}
	var rs []qaUAResp
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var r qaUAResp
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("bad line %s", line)
		}
		rs = append(rs, r)
	}
	if len(rs) != len(lines) {
		t.Fatalf("%d requests, %d responses", len(lines), len(rs))
	}
	return rs
}

// qaUACall builds a tools/call line; params is raw JSON for "arguments" (or
// "" to leave the key out).
func qaUACall(id int, name, args string) string {
	if args == "" {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q}}`, id, name)
	}
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, args)
}

type qaUAState struct {
	count int
	one   db.Issue
	acts  int
}

func qaUASnap(t *testing.T, st *db.Store) qaUAState {
	t.Helper()
	all, err := st.ListIssues(db.IssueFilter{ProjectRef: "VELO"})
	if err != nil {
		t.Fatal(err)
	}
	one, err := st.GetIssue("VELO-1")
	if err != nil {
		t.Fatal(err)
	}
	return qaUAState{count: len(all), one: *one, acts: qaActivityCount(t, st, "VELO-1")}
}

func qaUASame(a, b qaUAState) bool {
	return a.count == b.count && a.acts == b.acts && qaNullSame(a.one, b.one) &&
		a.one.DueDate == b.one.DueDate && a.one.UpdatedAt.Equal(b.one.UpdatedAt)
}

// Odd unknown keys are refused before any HTTP request is made, so nothing is
// written and no SSE event can be sent.
func TestQAUnknownArgsRefusedWithoutRequest(t *testing.T) {
	e := qaUASetup(t)
	many := map[string]any{"project": "VELO", "title": "T"}
	for i := 0; i < 500; i++ {
		many[fmt.Sprintf("x%03d", i)] = i
	}
	manyJSON, _ := json.Marshal(many)
	manyUpd := map[string]any{"ref": "VELO-1", "title": "Changed"}
	for i := 0; i < 500; i++ {
		manyUpd[fmt.Sprintf("y%03d", i)] = nil
	}
	manyUpdJSON, _ := json.Marshal(manyUpd)
	cases := []struct{ name, tool, args, want string }{
		{"case-only Title", "create_issue", `{"project":"VELO","Title":"T"}`, `"Title"`},
		{"case-only TITLE update", "update_issue", `{"ref":"VELO-1","TITLE":"x"}`, `"TITLE"`},
		{"empty key", "create_issue", `{"project":"VELO","title":"T","":"x"}`, `""`},
		{"empty key null", "update_issue", `{"ref":"VELO-1","title":"x","":null}`, `""`},
		{"trailing space", "update_issue", `{"ref":"VELO-1","title ":"x"}`, `"title "`},
		{"unicode lookalike", "create_issue", `{"project":"VELO","title":"T","títle":"x"}`, `"títle"`},
		{"cyrillic a in state", "update_issue", `{"ref":"VELO-1","stаte":"Done"}`, `"stаte"`},
		{"NUL key", "update_issue", `{"ref":"VELO-1","title":"x","\u0000":1}`, `"\x00"`},
		{"ESC key", "create_issue", `{"project":"VELO","title":"T","\u001b[2J":1}`, `"\x1b[2J"`},
		{"__proto__", "create_issue", `{"project":"VELO","title":"T","__proto__":{}}`, `"__proto__"`},
		{"unknown object", "update_issue", `{"ref":"VELO-1","state":"Done","extra":{"a":[1,2]}}`, `"extra"`},
		{"unknown false", "update_issue", `{"ref":"VELO-1","title":"x","unblocked":false}`, `"unblocked"`},
		{"other tool's arg", "update_issue", `{"ref":"VELO-1","title":"x","body":"c"}`, `"body"`},
		{"project on update", "update_issue", `{"ref":"VELO-1","title":"x","project":"VELO"}`, `"project"`},
		{"ref on create", "create_issue", `{"project":"VELO","title":"T","ref":"VELO-1"}`, `"ref"`},
		{"unknown and missing ref", "update_issue", `{"title":"x","prio":1}`, `"prio"`},
		{"unknown on missing issue", "update_issue", `{"ref":"VELO-999","prio":1}`, `"prio"`},
		{"unknown with bad priority", "create_issue", `{"project":"VELO","title":"T","priority":2.5,"prio":1}`, `"prio"`},
		{"unknown with bad type", "update_issue", `{"ref":"VELO-1","title":42,"prio":1}`, `"prio"`},
		{"500 unknown create", "create_issue", string(manyJSON), `"x499"`},
		{"500 unknown null update", "update_issue", string(manyUpdJSON), `"y000"`},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := qaUASnap(t, e.st)
			e.reset()
			r := qaUAServe(t, e.api, true, qaUACall(i+1, c.tool, c.args))[0]
			if r.Error != nil || !r.isError() {
				t.Fatalf("not refused as a tool error: error=%v result=%q", r.Error, r.text())
			}
			text := r.text()
			if !strings.Contains(text, c.want) || !strings.Contains(text, c.tool) || !strings.Contains(text, "valid arguments:") {
				t.Errorf("message %q does not name %s for %s", text, c.want, c.tool)
			}
			if strings.ContainsAny(text, "\x00\x1b") {
				t.Errorf("message holds a raw control character: %q", text)
			}
			if reqs := e.requests(); len(reqs) != 0 {
				t.Errorf("refused call still made HTTP requests: %v", reqs)
			}
			if after := qaUASnap(t, e.st); !qaUASame(before, after) {
				t.Errorf("state changed:\nbefore %+v\nafter  %+v", before, after)
			}
		})
	}
}

// The message names every unknown key once, sorted, and lists exactly the
// schema's properties; it is the same on every call.
func TestQAUnknownArgsMessageExact(t *testing.T) {
	e := qaUASetup(t)
	line := qaUACall(1, "update_issue", `{"ref":"VELO-1","zeta":1,"Alpha":2,"mid":null,"state":"Done"}`)
	var first string
	for i := 0; i < 20; i++ {
		r := qaUAServe(t, e.api, true, line)[0]
		if i == 0 {
			first = r.text()
		} else if r.text() != first {
			t.Fatalf("message changes between calls:\n%q\n%q", first, r.text())
		}
	}
	want := `unknown arguments "Alpha", "mid", "zeta" for update_issue; valid arguments: ` +
		`assignee, cycle, description, due_date, labels, parent, priority, ref, start_date, state, title`
	if first != want {
		t.Errorf("message\n got %q\nwant %q", first, want)
	}
	r := qaUAServe(t, e.api, true, qaUACall(2, "create_issue", `{"project":"VELO","title":"T","prio":1}`))[0]
	want = `unknown argument "prio" for create_issue; valid arguments: ` +
		`assignee, cycle, description, due_date, labels, parent, priority, project, start_date, state, title`
	if r.text() != want {
		t.Errorf("message\n got %q\nwant %q", r.text(), want)
	}
	if iss, _ := e.st.GetIssue("VELO-1"); iss.StateName == "Done" {
		t.Error("state changed despite the unknown arguments")
	}
}

// No arguments, null arguments and {} keep their old errors (missing
// project/title/ref), not an unknown-argument one; a non-object is -32602.
func TestQAUnknownArgsMissingOrNullArguments(t *testing.T) {
	e := qaUASetup(t)
	before := qaUASnap(t, e.st)
	rs := qaUAServe(t, e.api, true,
		qaUACall(1, "create_issue", ""),
		qaUACall(2, "create_issue", "null"),
		qaUACall(3, "create_issue", "{}"),
		qaUACall(4, "update_issue", ""),
		qaUACall(5, "update_issue", "null"),
		qaUACall(6, "update_issue", "{}"),
		qaUACall(7, "update_issue", `["ref","VELO-1"]`),
		qaUACall(8, "create_issue", `"project=VELO"`),
	)
	for i, r := range rs[:6] {
		if r.Error != nil || !r.isError() {
			t.Errorf("call %d: want a tool error, got error=%v text=%q", i+1, r.Error, r.text())
		}
		if strings.Contains(r.text(), "unknown argument") {
			t.Errorf("call %d: missing arguments reported as unknown: %q", i+1, r.text())
		}
	}
	for i, r := range rs[6:] {
		if r.Error == nil || r.Error.Code != -32602 {
			t.Errorf("call %d: non-object arguments: want -32602, got %+v text=%q", i+7, r.Error, r.text())
		}
	}
	if after := qaUASnap(t, e.st); !qaUASame(before, after) {
		t.Errorf("state changed:\nbefore %+v\nafter  %+v", before, after)
	}
}

// A JSON-escaped spelling of a known key is that key; a duplicate key is
// accepted (Go keeps the last value).
func TestQAUnknownArgsEscapedAndDuplicateKnownKeys(t *testing.T) {
	e := qaUASetup(t)
	rs := qaUAServe(t, e.api, true,
		qaUACall(1, "update_issue", `{"ref":"VELO-1","\u0074itle":"Escaped"}`),
		qaUACall(2, "update_issue", `{"ref":"VELO-2","title":"a","title":"Last"}`),
	)
	for i, r := range rs {
		if r.Error != nil || r.isError() {
			t.Errorf("call %d refused: %v %q", i+1, r.Error, r.text())
		}
	}
	if iss, _ := e.st.GetIssue("VELO-1"); iss.Title != "Escaped" {
		t.Errorf("VELO-1 title %q", iss.Title)
	}
	if iss, _ := e.st.GetIssue("VELO-2"); iss.Title != "Last" {
		t.Errorf("VELO-2 title %q", iss.Title)
	}
}

// Every documented argument of both tools is accepted and takes effect; all
// known arguments null on update is still a no-op.
func TestQAUnknownArgsEveryDocumentedArgument(t *testing.T) {
	e := qaUASetup(t)
	createArgs := map[string]any{
		"project": "VELO", "title": "Full", "description": "d", "state": "In Progress",
		"priority": 3, "parent": "VELO-1", "assignee": "me", "cycle": "C1",
		"start_date": "2030-01-01", "due_date": "2030-01-02", "labels": []string{"bug"},
	}
	updateArgs := map[string]any{
		"ref": "VELO-2", "title": "Upd", "description": "dd", "state": "Done",
		"priority": 1, "parent": "VELO-1", "assignee": "agent@velo.dev", "cycle": "C1",
		"start_date": "2031-02-01", "due_date": "2031-02-03", "labels": []string{"bug"},
	}
	nullArgs := map[string]any{"ref": "VELO-1"}
	// The test covers exactly the schema's properties, so a new property
	// without a test case shows up here.
	for _, tool := range toolList() {
		var args map[string]any
		switch tool["name"] {
		case "create_issue":
			args = createArgs
		case "update_issue":
			args = updateArgs
		default:
			continue
		}
		props := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
		var have, want []string
		for k := range args {
			have = append(have, k)
		}
		for k := range props {
			want = append(want, k)
			if tool["name"] == "update_issue" && k != "ref" {
				nullArgs[k] = nil
			}
		}
		slices.Sort(have)
		slices.Sort(want)
		if !slices.Equal(have, want) {
			t.Fatalf("%s: test args %v, schema %v", tool["name"], have, want)
		}
	}
	cj, _ := json.Marshal(createArgs)
	uj, _ := json.Marshal(updateArgs)
	nj, _ := json.Marshal(nullArgs)
	before := qaUASnap(t, e.st)
	rs := qaUAServe(t, e.api, true,
		qaUACall(1, "create_issue", string(cj)),
		qaUACall(2, "update_issue", string(uj)),
		qaUACall(3, "update_issue", string(nj)),
	)
	for i, r := range rs {
		if r.Error != nil || r.isError() {
			t.Fatalf("call %d refused: %v %q", i+1, r.Error, r.text())
		}
	}
	c, err := e.st.GetIssue("VELO-3")
	if err != nil {
		t.Fatal(err)
	}
	if c.Title != "Full" || c.Description != "d" || c.StateName != "In Progress" || c.Priority != 3 ||
		c.ParentIdentifier != "VELO-1" || c.AssigneeID == "" || c.CycleName != "C1" ||
		c.DueDate != "2030-01-02" || len(c.Labels) != 1 {
		t.Errorf("create_issue did not apply every argument: %+v", c)
	}
	u, _ := e.st.GetIssue("VELO-2")
	if u.Title != "Upd" || u.Description != "dd" || u.StateName != "Done" || u.Priority != 1 ||
		u.ParentIdentifier != "VELO-1" || u.AssigneeID == "" || u.CycleName != "C1" ||
		u.DueDate != "2031-02-03" || len(u.Labels) != 1 {
		t.Errorf("update_issue did not apply every argument: %+v", u)
	}
	after := qaUASnap(t, e.st)
	if !qaNullSame(before.one, after.one) || before.one.DueDate != after.one.DueDate {
		t.Errorf("all-null update changed VELO-1:\nbefore %+v\nafter  %+v", before.one, after.one)
	}
}

// tools/list says additionalProperties false for exactly create_issue and
// update_issue, with or without --allow-delete, and every required name is a
// property.
func TestQAUnknownArgsToolsListSchema(t *testing.T) {
	e := qaUASetup(t)
	for _, allow := range []bool{false, true} {
		r := qaUAServe(t, e.api, allow, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)[0]
		if r.Result == nil || len(r.Result.Tools) == 0 {
			t.Fatalf("allowDelete=%v: no tools", allow)
		}
		var strict []string
		for _, tool := range r.Result.Tools {
			name := tool["name"].(string)
			schema := tool["inputSchema"].(map[string]any)
			if v, ok := schema["additionalProperties"]; ok {
				if v != false {
					t.Errorf("%s: additionalProperties = %v", name, v)
				}
				strict = append(strict, name)
			}
			props, _ := schema["properties"].(map[string]any)
			req, _ := schema["required"].([]any)
			for _, k := range req {
				if _, ok := props[k.(string)]; !ok {
					t.Errorf("%s: required %v is not a property", name, k)
				}
			}
		}
		slices.Sort(strict)
		if !slices.Equal(strict, []string{"create_issue", "update_issue"}) {
			t.Errorf("allowDelete=%v: tools with additionalProperties: %v", allow, strict)
		}
	}
}

// Other tools still ignore extra arguments; delete_issue gating is unchanged.
func TestQAUnknownArgsOtherToolsIgnoreExtras(t *testing.T) {
	e := qaUASetup(t)
	rs := qaUAServe(t, e.api, false,
		qaUACall(1, "get_issue", `{"ref":"VELO-1","bogus":1,"":null}`),
		qaUACall(2, "list_issues", `{"project":"VELO","bogus":"x"}`),
		qaUACall(3, "add_comment", `{"ref":"VELO-1","body":"hi","status":"Done"}`),
		qaUACall(4, "create_label", `{"project":"VELO","name":"feat","Title":"x"}`),
		qaUACall(5, "update_cycle", `{"project":"VELO","cycle":"C1","description":"d","prio":1}`),
		qaUACall(6, "list_projects", `{"anything":true}`),
		qaUACall(7, "delete_issue", `{"ref":"VELO-2","bogus":1}`),
	)
	for i, r := range rs[:6] {
		if r.Error != nil || r.isError() {
			t.Errorf("call %d refused extras: %v %q", i+1, r.Error, r.text())
		}
	}
	if r := rs[6]; r.Error == nil || r.Error.Code != -32602 || !strings.Contains(r.Error.Message, "--allow-delete") {
		t.Errorf("delete_issue without --allow-delete: %+v %q", r.Error, r.text())
	}
	if _, err := e.st.GetIssue("VELO-2"); err != nil {
		t.Errorf("VELO-2 gone: %v", err)
	}
	r := qaUAServe(t, e.api, true, qaUACall(8, "delete_issue", `{"ref":"VELO-2","bogus":1}`))[0]
	if r.Error != nil || r.isError() {
		t.Errorf("delete_issue with --allow-delete refused extras: %v %q", r.Error, r.text())
	}
	if _, err := e.st.GetIssue("VELO-2"); err == nil {
		t.Error("VELO-2 not deleted")
	}
}

// Parallel valid and invalid calls: invalid ones never write, valid ones all
// land. Run with -race.
func TestQAUnknownArgsParallel(t *testing.T) {
	e := qaUASetup(t)
	var wg sync.WaitGroup
	errs := make(chan string, 64)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			args := map[string]any{"project": "VELO", "title": fmt.Sprintf("P%d", i)}
			if i%2 == 1 {
				args["prio"] = i
			}
			_, err := dispatchTool(e.api, "create_issue", args)
			if (err != nil) != (i%2 == 1) {
				errs <- fmt.Sprintf("create %d: err=%v", i, err)
			}
			up := map[string]any{"ref": "VELO-1", "priority": i % 5}
			if i%2 == 1 {
				up["status"] = "Done"
			}
			_, err = dispatchTool(e.api, "update_issue", up)
			if (err != nil) != (i%2 == 1) {
				errs <- fmt.Sprintf("update %d: err=%v", i, err)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for s := range errs {
		t.Error(s)
	}
	all, err := e.st.ListIssues(db.IssueFilter{ProjectRef: "VELO"})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2+8 {
		t.Errorf("%d issues, want 10", len(all))
	}
	if iss, _ := e.st.GetIssue("VELO-1"); iss.StateName == "Done" {
		t.Error("a refused update moved VELO-1 to Done")
	}
}
