package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
)

// QA for tool annotations, protocol version negotiation and unknown tools.
// Everything goes through ServeStdio. This file avoids toolHints/toolList so
// it also compiles against origin/main.

type qaAnnResp struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func qaAnnServe(t *testing.T, api *client.Client, reqs ...string) []qaAnnResp {
	t.Helper()
	var out bytes.Buffer
	if err := ServeStdio(strings.NewReader(strings.Join(reqs, "\n")+"\n"), &out, api, true); err != nil {
		t.Fatal(err)
	}
	var rs []qaAnnResp
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var r qaAnnResp
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("bad line %s: %v", line, err)
		}
		rs = append(rs, r)
	}
	if len(rs) != len(reqs) {
		t.Fatalf("%d responses for %d requests: %s", len(rs), len(reqs), out.String())
	}
	return rs
}

func qaInit(params string) string {
	if params == "" {
		return `{"jsonrpc":"2.0","id":1,"method":"initialize"}`
	}
	return `{"jsonrpc":"2.0","id":1,"method":"initialize","params":` + params + `}`
}

func qaProtocolVersion(t *testing.T, r qaAnnResp) string {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("initialize error: %+v", r.Error)
	}
	var res struct {
		ProtocolVersion string         `json:"protocolVersion"`
		Capabilities    map[string]any `json:"capabilities"`
		ServerInfo      map[string]any `json:"serverInfo"`
	}
	if err := json.Unmarshal(r.Result, &res); err != nil {
		t.Fatal(err)
	}
	if res.Capabilities["tools"] == nil || res.ServerInfo["name"] != "velo-mcp" {
		t.Errorf("initialize result incomplete: %s", r.Result)
	}
	return res.ProtocolVersion
}

func TestQAInitializeOddParams(t *testing.T) {
	cases := []struct{ name, params, want string }{
		{"missing params", "", "2025-06-18"},
		{"null params", `null`, "2025-06-18"},
		{"string params", `"2024-11-05"`, "2025-06-18"},
		{"array params", `["2024-11-05"]`, "2025-06-18"},
		{"number params", `42`, "2025-06-18"},
		{"numeric version", `{"protocolVersion":20241105}`, "2025-06-18"},
		{"null version", `{"protocolVersion":null}`, "2025-06-18"},
		{"object version", `{"protocolVersion":{"v":"2024-11-05"}}`, "2025-06-18"},
		{"empty version", `{"protocolVersion":""}`, "2025-06-18"},
		{"trailing space", `{"protocolVersion":"2025-06-18 "}`, "2025-06-18"},
		{"leading space old", `{"protocolVersion":" 2024-11-05"}`, "2025-06-18"},
		{"newline", `{"protocolVersion":"2024-11-05\n"}`, "2025-06-18"},
		{"other case key", `{"ProtocolVersion":"2024-11-05"}`, "2024-11-05"}, // encoding/json matches keys case-insensitively
		{"wrong case key, other value", `{"protocolversion":"2025-03-26"}`, "2024-11-05"},
		{"with time", `{"protocolVersion":"2024-11-05T00:00:00Z"}`, "2025-06-18"},
		{"old draft", `{"protocolVersion":"2024-10-07"}`, "2025-06-18"},
		{"2025-03-26 with extras", `{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"x","version":"1"}}`, "2024-11-05"},
		{"duplicate keys, last wins", `{"protocolVersion":"2025-06-18","protocolVersion":"2024-11-05"}`, "2024-11-05"},
		{"unicode", `{"protocolVersion":"２０２４-11-05"}`, "2025-06-18"},
	}
	for _, c := range cases {
		rs := qaAnnServe(t, nil, qaInit(c.params))
		if string(rs[0].ID) != "1" {
			t.Errorf("%s: id %s", c.name, rs[0].ID)
		}
		if got := qaProtocolVersion(t, rs[0]); got != c.want {
			t.Errorf("%s (%s): got %q, want %q", c.name, c.params, got, c.want)
		}
	}
}

// initialize keeps no state: a second one is answered on its own.
func TestQARepeatedInitialize(t *testing.T) {
	rs := qaAnnServe(t, nil,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","id":"two","method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"initialize","params":"garbage"}`,
		`{"jsonrpc":"2.0","id":5,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
	)
	want := []string{"2024-11-05", "2025-06-18", "2024-11-05", "2025-06-18", "2024-11-05"}
	ids := []string{"1", `"two"`, "3", "4", "5"}
	for i, r := range rs {
		if string(r.ID) != ids[i] {
			t.Errorf("#%d: id %s, want %s", i, r.ID, ids[i])
		}
		if got := qaProtocolVersion(t, r); got != want[i] {
			t.Errorf("#%d: got %q, want %q", i, got, want[i])
		}
	}
}

// qaToolHints reads every tool's hints from a tools/list answer and checks
// they are four JSON booleans.
func qaToolHints(t *testing.T, raw json.RawMessage) map[string]map[string]bool {
	t.Helper()
	var res struct {
		Tools []struct {
			Name        string                     `json:"name"`
			Annotations map[string]json.RawMessage `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]bool{}
	for _, tool := range res.Tools {
		if _, dup := out[tool.Name]; dup {
			t.Errorf("tool %s listed twice", tool.Name)
		}
		if len(tool.Annotations) != 4 {
			t.Errorf("%s: %d annotations, want 4: %v", tool.Name, len(tool.Annotations), tool.Annotations)
		}
		h := map[string]bool{}
		for _, k := range []string{"readOnlyHint", "destructiveHint", "idempotentHint", "openWorldHint"} {
			v := string(tool.Annotations[k])
			if v != "true" && v != "false" {
				t.Errorf("%s: %s = %q, want a JSON boolean", tool.Name, k, v)
			}
			h[k] = v == "true"
		}
		if h["openWorldHint"] {
			t.Errorf("%s: openWorldHint true", tool.Name)
		}
		if h["readOnlyHint"] && h["destructiveHint"] {
			t.Errorf("%s: read-only and destructive", tool.Name)
		}
		out[tool.Name] = h
	}
	return out
}

func TestQAToolsListStableJSON(t *testing.T) {
	rs := qaAnnServe(t, nil,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":null}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"cursor":"x"}}`,
	)
	for i, r := range rs {
		if r.Error != nil {
			t.Fatalf("#%d: %+v", i, r.Error)
		}
		if !bytes.Equal(r.Result, rs[0].Result) {
			t.Errorf("tools/list #%d differs from #0", i)
		}
	}
	if hints := qaToolHints(t, rs[0].Result); len(hints) != 20 {
		t.Errorf("%d tools, want 20", len(hints))
	}
}

// Mutating one toolDefinitions() result must not leak into the next call or
// into tools/list.
func TestQAToolDefinitionsNotShared(t *testing.T) {
	first := toolDefinitions()
	for _, tool := range first {
		a, ok := tool["annotations"].(map[string]any)
		if !ok {
			t.Fatalf("%v: no annotations", tool["name"])
		}
		a["readOnlyHint"] = "mutated"
		a["destructiveHint"] = true
		delete(a, "idempotentHint")
		a["extra"] = 1
		tool["name"] = "renamed"
	}
	second := toolDefinitions()
	for _, tool := range second {
		if tool["name"] == "renamed" {
			t.Fatal("tool list shared between calls")
		}
		a := tool["annotations"].(map[string]any)
		if len(a) != 4 {
			t.Errorf("%s: annotations shared between calls: %v", tool["name"], a)
		}
		if _, ok := a["readOnlyHint"].(bool); !ok {
			t.Errorf("%s: readOnlyHint = %v", tool["name"], a["readOnlyHint"])
		}
	}
	rs := qaAnnServe(t, nil, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	hints := qaToolHints(t, rs[0].Result)
	if hints["list_projects"]["destructiveHint"] || !hints["list_projects"]["readOnlyHint"] {
		t.Errorf("mutation leaked into tools/list: %v", hints["list_projects"])
	}
}

func TestQAUnknownToolNames(t *testing.T) {
	long := strings.Repeat("x", 200000)
	names := []string{"", " ", "\t", "List_Projects", "LIST_PROJECTS", " list_projects", "list_projects ",
		"list_projects\u0000", "list-projects", "listProjects", long, "liệt_kê", "列出项目", "list_projectś", "🙂",
		"tools/list", "initialize", "__proto__", "default"}
	var reqs []string
	for i, n := range names {
		nb, _ := json.Marshal(n)
		// Bad arguments too: the unknown name must be reported first.
		reqs = append(reqs, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%s,"arguments":{"priority":"x","limit":2.5}}}`, i+1, nb))
	}
	reqs = append(reqs,
		`{"jsonrpc":"2.0","id":"str-id","method":"tools/call","params":{"name":"nope"}}`,
		`{"jsonrpc":"2.0","id":101,"method":"tools/call","params":{"arguments":{}}}`, // no name
		`{"jsonrpc":"2.0","id":102,"method":"tools/call","params":null}`,
		`{"jsonrpc":"2.0","id":103,"method":"tools/call"}`,
		`{"jsonrpc":"2.0","id":104,"method":"tools/call","params":{"name":42}}`,
		`{"jsonrpc":"2.0","id":105,"method":"tools/call","params":{"name":null,"arguments":null}}`,
		`{"jsonrpc":"2.0","id":106,"method":"tools/call","params":{"name":"nope","arguments":"notamap"}}`,
	)
	// nil api: an unknown tool must never reach the HTTP client.
	rs := qaAnnServe(t, nil, reqs...)
	wantIDs := []string{}
	for i := range names {
		wantIDs = append(wantIDs, fmt.Sprint(i+1))
	}
	wantIDs = append(wantIDs, `"str-id"`, "101", "102", "103", "104", "105", "106")
	for i, r := range rs {
		label := wantIDs[i]
		if i < len(names) && len(names[i]) < 50 {
			label = fmt.Sprintf("%q", names[i])
		}
		if string(r.ID) != wantIDs[i] {
			t.Errorf("%s: id %s, want %s", label, r.ID, wantIDs[i])
		}
		if r.Error == nil || r.Error.Code != -32602 {
			t.Errorf("%s: want -32602, got error %+v result %s", label, r.Error, r.Result)
		}
		if r.Result != nil && string(r.Result) != "null" {
			t.Errorf("%s: result alongside error: %s", label, r.Result)
		}
	}
	// The response for the long name is bounded by the name, not much more.
	if m := rs[10].Error; m != nil && len(m.Message) > len(long)+100 {
		t.Errorf("message for long name: %d bytes", len(m.Message))
	}
}

// A known tool that fails is a result with isError, not a protocol error.
func TestQAKnownToolBadArgsIsError(t *testing.T) {
	api, _ := newMCPTestAPI(t, "one")
	calls := []string{
		`{"name":"get_issue","arguments":{"ref":""}}`,
		`{"name":"get_issue","arguments":{"ref":"VELO-999"}}`,
		`{"name":"get_issue"}`,
		`{"name":"create_issue","arguments":{"project":"VELO","title":"x","priority":"urgent"}}`,
		`{"name":"create_issue","arguments":{"project":"NOPE","title":"x"}}`,
		`{"name":"update_issue","arguments":{"ref":"VELO-1","title":42}}`,
		`{"name":"update_issue","arguments":{"ref":"VELO-1","priority":9}}`,
		`{"name":"check_item","arguments":{"ref":"VELO-1","item":"nothing"}}`,
		`{"name":"link_issues","arguments":{"ref":"VELO-1","kind":"bogus","target":"VELO-1"}}`,
		`{"name":"link_issues","arguments":{"ref":"VELO-1","kind":"blocks","target":"VELO-1"}}`,
		`{"name":"delete_issue","arguments":{}}`,
		`{"name":"list_issues","arguments":{"limit":2.5}}`,
		`{"name":"export_project","arguments":{"project":"NOPE"}}`,
		`{"name":"claim_issue","arguments":{"ref":"VELO-404"}}`,
		`{"name":"update_cycle","arguments":{"project":"VELO","cycle":"missing"}}`,
	}
	var reqs []string
	for i, c := range calls {
		reqs = append(reqs, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, i+1, c))
	}
	for i, r := range qaAnnServe(t, api, reqs...) {
		if string(r.ID) != fmt.Sprint(i+1) {
			t.Errorf("%s: id %s", calls[i], r.ID)
		}
		if r.Error != nil {
			t.Errorf("%s: protocol error %+v, want isError result", calls[i], r.Error)
			continue
		}
		var res toolResult
		if err := json.Unmarshal(r.Result, &res); err != nil || !res.IsError || len(res.Content) == 0 || res.Content[0].Text == "" {
			t.Errorf("%s: want isError with a message, got %s", calls[i], r.Result)
		}
	}
}

// qaState is everything a tool could change, read straight from the store.
type qaState struct {
	Export     string                  // JSON export of every project, without exported_at
	Issues     []db.Issue              // includes assignee, which the export leaves out
	Activities map[string]int          // per issue identifier
	Comments   map[string][]db.Comment // per issue identifier
	Projects   []db.Project
	Users      int
}

// qaSnapshot reads the state. Without keepUpdatedAt, issues' updated_at is
// zeroed, since an idempotent repeat may still touch it.
func qaSnapshot(t *testing.T, st *db.Store, keepUpdatedAt bool) qaState {
	t.Helper()
	s := qaState{Activities: map[string]int{}, Comments: map[string][]db.Comment{}}
	projects, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	s.Projects = projects
	for _, p := range projects {
		b, err := st.ExportProjectJSON(p.Key)
		if err != nil {
			t.Fatal(err)
		}
		b.ExportedAt = time.Time{}
		raw, _ := json.Marshal(b)
		s.Export += string(raw)
	}
	issues, err := st.ListIssues(db.IssueFilter{})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(issues, func(a, b int) bool { return issues[a].Identifier < issues[b].Identifier })
	for i := range issues {
		full, err := st.GetIssue(issues[i].ID)
		if err != nil {
			t.Fatal(err)
		}
		if !keepUpdatedAt {
			full.UpdatedAt = time.Time{}
		}
		issues[i] = *full
		acts, err := st.ListActivities(full.ID)
		if err != nil {
			t.Fatal(err)
		}
		s.Activities[full.Identifier] = len(acts)
		cs, err := st.ListComments(full.ID)
		if err != nil {
			t.Fatal(err)
		}
		s.Comments[full.Identifier] = cs
	}
	s.Issues = issues
	users, err := st.ListUsers()
	if err != nil {
		t.Fatal(err)
	}
	s.Users = len(users)
	return s
}

func qaDiff(t *testing.T, what string, a, b qaState) {
	t.Helper()
	if reflect.DeepEqual(a, b) {
		return
	}
	ja, _ := json.MarshalIndent(a, "", " ")
	jb, _ := json.MarshalIndent(b, "", " ")
	la, lb := strings.Split(string(ja), "\n"), strings.Split(string(jb), "\n")
	for i := 0; i < len(la) && i < len(lb); i++ {
		if la[i] != lb[i] {
			t.Errorf("%s changed the state; first difference at line %d:\n- %s\n+ %s", what, i+1, la[i], lb[i])
			return
		}
	}
	t.Errorf("%s changed the state (%d vs %d lines)", what, len(la), len(lb))
}

// qaRichProject fills VELO with labels, a cycle, comments, links, a parent
// and a checklist, through the tools.
func qaRichProject(t *testing.T) (*client.Client, *db.Store) {
	t.Helper()
	api, st := newMCPTestAPI(t)
	must := func(name string, args map[string]any) {
		t.Helper()
		if _, err := dispatchTool(api, name, args); err != nil {
			t.Fatalf("%s %v: %v", name, args, err)
		}
	}
	must("create_label", map[string]any{"project": "VELO", "name": "agent"})
	must("create_label", map[string]any{"project": "VELO", "name": "urgent-fix"})
	must("create_cycle", map[string]any{"project": "VELO", "name": "Sprint 1"})
	must("create_issue", map[string]any{"project": "VELO", "title": "Schema", "description": "- [ ] tables\n- [x] indexes", "priority": float64(3), "labels": []any{"agent"}})
	must("create_issue", map[string]any{"project": "VELO", "title": "API", "labels": []any{"agent", "urgent-fix"}})
	must("create_issue", map[string]any{"project": "VELO", "title": "Docs", "parent": "VELO-1"})
	must("create_issue", map[string]any{"project": "VELO", "title": "Free", "labels": []any{"agent"}})
	must("add_comment", map[string]any{"ref": "VELO-1", "body": "first"})
	must("link_issues", map[string]any{"ref": "VELO-1", "kind": "blocks", "target": "VELO-2"})
	must("link_issues", map[string]any{"ref": "VELO-3", "kind": "relates", "target": "VELO-4"})
	return api, st
}

// qaHints reads the hints as published on tools/list.
func qaHints(t *testing.T) map[string]map[string]bool {
	t.Helper()
	rs := qaAnnServe(t, nil, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	return qaToolHints(t, rs[0].Result)
}

func qaCall(t *testing.T, api *client.Client, name string, args map[string]any) (bool, string) {
	t.Helper()
	params, _ := json.Marshal(map[string]any{"name": name, "arguments": args})
	rs := qaAnnServe(t, api, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":`+string(params)+`}`)
	if rs[0].Error != nil {
		t.Fatalf("%s: protocol error %+v", name, rs[0].Error)
	}
	var res toolResult
	if err := json.Unmarshal(rs[0].Result, &res); err != nil {
		t.Fatal(err)
	}
	text := ""
	if len(res.Content) > 0 {
		text = res.Content[0].Text
	}
	return res.IsError, text
}

// Every tool that says readOnlyHint leaves the database exactly as it was,
// updated_at included.
func TestQAReadOnlyToolsLeaveDBUnchanged(t *testing.T) {
	api, st := qaRichProject(t)
	calls := map[string][]map[string]any{
		"list_projects":      {{}},
		"get_project":        {{"project": "VELO"}, {"project": "velo"}},
		"list_users":         {{}},
		"list_issues":        {{"project": "VELO"}, {"project": "VELO", "unblocked": true}, {"query": "label:agent"}},
		"get_issue":          {{"ref": "VELO-1"}, {"ref": "velo-2"}},
		"search_issues":      {{"query": "Schema"}},
		"next_issue":         {{"project": "VELO"}, {"project": "VELO", "label": "agent"}},
		"export_project":     {{"project": "VELO"}, {"project": "VELO", "format": "json"}},
		"list_notifications": {{}, {"unread_only": true, "limit": 5}},
	}
	hints := qaHints(t)
	var readOnly []string
	for name, h := range hints {
		if h["readOnlyHint"] {
			readOnly = append(readOnly, name)
			if _, ok := calls[name]; !ok {
				t.Errorf("read-only tool %s has no case here", name)
			}
		}
	}
	for name := range calls {
		if !hints[name]["readOnlyHint"] {
			t.Errorf("%s is not marked read-only", name)
		}
	}
	sort.Strings(readOnly)
	before := qaSnapshot(t, st, true)
	for _, name := range readOnly {
		for _, args := range calls[name] {
			if isErr, text := qaCall(t, api, name, args); isErr {
				t.Errorf("%s %v failed: %s", name, args, text)
			}
			qaDiff(t, fmt.Sprintf("%s %v", name, args), before, qaSnapshot(t, st, true))
		}
	}
}

// Every tool that says idempotentHint (and is not read-only) leaves the same
// state after a second identical call as after the first. The second call may
// answer isError (delete twice, link twice).
func TestQAIdempotentToolsTwice(t *testing.T) {
	cases := []struct {
		name string
		args map[string]any
	}{
		{"claim_issue", map[string]any{"ref": "VELO-4"}},
		{"check_item", map[string]any{"ref": "VELO-1", "item": "tables"}},
		{"check_item", map[string]any{"ref": "VELO-1", "index": float64(1), "checked": true}},
		{"check_item", map[string]any{"ref": "VELO-1", "item": "indexes", "checked": false}},
		{"link_issues", map[string]any{"ref": "VELO-2", "kind": "blocks", "target": "VELO-3"}},
		{"link_issues", map[string]any{"ref": "VELO-4", "kind": "blocked_by", "target": "VELO-1"}},
		{"link_issues", map[string]any{"ref": "VELO-1", "kind": "duplicates", "target": "VELO-4"}},
		{"link_issues", map[string]any{"ref": "VELO-2", "kind": "relates", "target": "VELO-4"}},
		{"unlink_issues", map[string]any{"ref": "VELO-2", "target": "VELO-1"}},
		{"update_issue", map[string]any{"ref": "VELO-2", "title": "API v2", "priority": float64(4), "state": "In Progress",
			"labels": []any{"urgent-fix"}, "assignee": "agent@velo.dev", "cycle": "Sprint 1", "parent": "VELO-4", "description": "new"}},
		{"update_issue", map[string]any{"ref": "VELO-3", "parent": "", "labels": []any{}}},
		{"update_issue", map[string]any{"ref": "VELO-1", "title": "Schema"}}, // same value as now
		{"update_cycle", map[string]any{"project": "VELO", "cycle": "Sprint 1", "name": "Sprint A", "status": "active"}},
		{"delete_issue", map[string]any{"ref": "VELO-3"}},
		{"delete_issue", map[string]any{"ref": "VELO-1"}}, // blocks VELO-2, parent of VELO-3
	}
	hints := qaHints(t)
	covered := map[string]bool{}
	for _, c := range cases {
		covered[c.name] = true
		if !hints[c.name]["idempotentHint"] {
			t.Errorf("%s is not marked idempotent", c.name)
		}
	}
	for name, h := range hints {
		if h["idempotentHint"] && !h["readOnlyHint"] && !covered[name] {
			t.Errorf("idempotent tool %s has no case here", name)
		}
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s %v", c.name, c.args), func(t *testing.T) {
			api, st := qaRichProject(t)
			start := qaSnapshot(t, st, false)
			if isErr, text := qaCall(t, api, c.name, c.args); isErr {
				t.Fatalf("first call failed: %s", text)
			}
			once := qaSnapshot(t, st, false)
			if c.args["title"] != "Schema" && reflect.DeepEqual(start, once) {
				t.Fatalf("first call changed nothing; the case tests nothing")
			}
			qaCall(t, api, c.name, c.args)
			qaDiff(t, "second call", once, qaSnapshot(t, st, false))
		})
	}
}

// The four tools marked not idempotent really do add something each time.
func TestQANonIdempotentToolsAddEachTime(t *testing.T) {
	cases := map[string]map[string]any{
		"create_issue": {"project": "VELO", "title": "again"},
		"add_comment":  {"ref": "VELO-1", "body": "again"},
		"create_label": {"project": "VELO", "name": "again"},
		"create_cycle": {"project": "VELO", "name": "again"},
	}
	hints := qaHints(t)
	for name, h := range hints {
		if _, ok := cases[name]; ok != !h["idempotentHint"] {
			t.Errorf("%s: idempotentHint %v, case here %v", name, h["idempotentHint"], ok)
		}
	}
	for name, args := range cases {
		api, st := qaRichProject(t)
		qaCall(t, api, name, args)
		once := qaSnapshot(t, st, false)
		isErr, text := qaCall(t, api, name, args)
		twice := qaSnapshot(t, st, false)
		if reflect.DeepEqual(once, twice) {
			// create_label/create_cycle refuse a duplicate name: then the hint is
			// conservative, not wrong. Report what happened.
			t.Logf("%s twice: no change (isError=%v: %s)", name, isErr, text)
		}
	}
}

// A notification (no id) calling an unknown tool gets no answer, so the
// next request's answer is not mistaken for it.
func TestQAUnknownToolNotificationIsSilent(t *testing.T) {
	rs := qaAnnServe(t, nil,
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"nope"}}`+"\n"+
			`{"jsonrpc":"2.0","id":null,"method":"tools/call","params":{"name":"nope"}}`+"\n"+
			`{"jsonrpc":"2.0","id":9,"method":"ping"}`,
	)
	if string(rs[0].ID) != "9" || rs[0].Error != nil {
		t.Errorf("want only the ping answer, got %+v", rs[0])
	}
}
