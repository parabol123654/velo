package mcp

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/web"
)

// QA tests for the delete_issue opt-in (velo mcp --allow-delete).

type qaDelEnv struct {
	api     *client.Client
	st      *db.Store
	raw     *sql.DB
	uploads string
	tok     string
	adminID string
	url     string
	mu      sync.Mutex
	reqs    []string // "METHOD path" of every HTTP request the MCP server made
}

func (e *qaDelEnv) requests() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.reqs...)
}

func (e *qaDelEnv) deletes() []string {
	var out []string
	for _, r := range e.requests() {
		if strings.HasPrefix(r, "DELETE ") {
			out = append(out, r)
		}
	}
	return out
}

// qaDelSetup makes project VELO with issues VELO-1..3, a comment on each, a
// label, a blocks link, a parent link and an attachment (row and file) on
// VELO-1 and VELO-2. Every HTTP request is recorded.
func qaDelSetup(t *testing.T) *qaDelEnv {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "velo.db")
	st, err := db.Open(path)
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
	lbl, err := st.CreateLabel(p.ID, "qa-del", "#ff0000")
	if err != nil {
		t.Fatal(err)
	}
	distFS, _ := web.DistFS()
	srv, err := server.New(st, dir, distFS)
	if err != nil {
		t.Fatal(err)
	}
	e := &qaDelEnv{st: st, uploads: filepath.Join(dir, "uploads"), tok: tok, adminID: admin.ID}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.reqs = append(e.reqs, r.Method+" "+r.URL.Path)
		e.mu.Unlock()
		srv.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	e.url = ts.URL
	for i, title := range []string{"one", "two", "three"} {
		in := db.CreateIssueInput{ProjectRef: "VELO", Title: title, LabelIDs: []string{lbl.ID}}
		if i == 2 {
			in.ParentRef = "VELO-1"
		}
		iss, err := st.CreateIssue(admin.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddComment(admin.ID, iss.Identifier, "comment on "+title); err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			name := fmt.Sprintf("qa%d_file.txt", i)
			if err := os.WriteFile(filepath.Join(e.uploads, name), []byte("data"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := st.CreateAttachment(admin.ID, iss.ID, "file.txt", "text/plain", name, 4); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, _, err := st.LinkIssues(admin.ID, "VELO-1", "blocks", "VELO-2"); err != nil {
		t.Fatal(err)
	}
	e.raw, err = sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.raw.Close() })
	e.api = client.New(ts.URL, tok)
	return e
}

// snapshot describes every row of the tables a delete touches, and the
// upload files on disk.
func (e *qaDelEnv) snapshot(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`SELECT id || '|' || identifier || '|' || title || '|' || COALESCE(parent_id,'') || '|' || updated_at FROM issues ORDER BY id`,
		`SELECT id || '|' || issue_id || '|' || body FROM comments ORDER BY id`,
		`SELECT id || '|' || COALESCE(issue_id,'') || '|' || storage_name FROM attachments ORDER BY id`,
		`SELECT issue_id || '|' || label_id FROM issue_labels ORDER BY 1`,
		`SELECT COUNT(*) FROM issue_links`,
		`SELECT COUNT(*) FROM activities`,
		`SELECT COUNT(*) FROM projects`,
	} {
		rows, err := e.raw.Query(q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			b.WriteString(s + "\n")
		}
		rows.Close()
		b.WriteString("--\n")
	}
	ents, err := os.ReadDir(e.uploads)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, f := range ents {
		files = append(files, f.Name())
	}
	sort.Strings(files)
	b.WriteString(strings.Join(files, ","))
	return b.String()
}

type qaDelResp struct {
	ID     json.RawMessage `json:"id"`
	Error  *rpcError       `json:"error"`
	Result json.RawMessage `json:"result"`
}

// qaServe runs ServeStdio over the given request lines and returns the
// responses by id (as written in JSON).
func qaDelServe(t *testing.T, api *client.Client, allowDelete bool, lines []string) map[string]qaDelResp {
	t.Helper()
	var out bytes.Buffer
	if err := ServeStdio(strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, api, allowDelete); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}
	got := map[string]qaDelResp{}
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if l == "" {
			continue
		}
		var r qaDelResp
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			t.Fatalf("bad response %q: %v", l, err)
		}
		if _, dup := got[string(r.ID)]; dup {
			t.Fatalf("two responses for id %s", r.ID)
		}
		got[string(r.ID)] = r
	}
	return got
}

func qaDelCall(id int, params string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, params)
}

// Without --allow-delete, no spelling, repetition or argument shape of a
// delete_issue call deletes anything or even reaches DELETE on the API.
func TestQADeleteRefusedVariantsChangeNothing(t *testing.T) {
	e := qaDelSetup(t)
	before := e.snapshot(t)
	if strings.Count(before, "|VELO-") != 3 || !strings.Contains(before, "qa0_file.txt,qa1_file.txt") {
		t.Fatalf("setup is not what the test expects:\n%s", before)
	}
	params := []string{
		`{"name":"delete_issue","arguments":{"ref":"VELO-1"}}`,
		`{"name":"delete_issue","arguments":{"ref":"VELO-1"}}`,
		`{"name":"delete_issue","arguments":{"ref":"VELO-2"}}`,
		`{"name":"delete_issue","arguments":{"ref":"velo-3"}}`,
		`{"name":"delete_issue","arguments":{"ref":"VELO-999"}}`,
		`{"name":"delete_issue","arguments":{}}`,
		`{"name":"delete_issue","arguments":null}`,
		`{"name":"delete_issue"}`,
		`{"name":"delete_issue","arguments":{"ref":1}}`,
		`{"name":"delete_issue","arguments":{"ref":"VELO-1","allow_delete":true,"force":true}}`,
		`{"name":"delete_issue","arguments":{"ref":"VELO-1"},"allowDelete":true,"_meta":{"allow-delete":true}}`,
		`{"name":"Delete_Issue","arguments":{"ref":"VELO-1"}}`,
		`{"name":"DELETE_ISSUE","arguments":{"ref":"VELO-1"}}`,
		`{"name":" delete_issue","arguments":{"ref":"VELO-1"}}`,
		`{"name":"delete_issue ","arguments":{"ref":"VELO-1"}}`,
		`{"name":"delete_issue\n","arguments":{"ref":"VELO-1"}}`,
		`{"name":"delete_issue\u0000","arguments":{"ref":"VELO-1"}}`,
		`{"name":"delete_issue","arguments":{"ref":"VELO-1"}}`,
		`{"name":"delete-issue","arguments":{"ref":"VELO-1"}}`,
		`{"name":"deleteIssue","arguments":{"ref":"VELO-1"}}`,
		`{"name":"delete_issues","arguments":{"ref":"VELO-1"}}`,
		`{"name":"delete_іssue","arguments":{"ref":"VELO-1"}}`, // Cyrillic і
		`{"name":"get_issue","name":"delete_issue","arguments":{"ref":"VELO-1"}}`,
		`{"NAME":"delete_issue","ARGUMENTS":{"ref":"VELO-1"}}`,
		`{"Name":"delete_issue","arguments":{"ref":"VELO-1"}}`,
		`{"name":"velo/delete_issue","arguments":{"ref":"VELO-1"}}`,
		`{"name":"","arguments":{"ref":"VELO-1"}}`,
	}
	var lines []string
	for i, p := range params {
		lines = append(lines, qaDelCall(i+1, p))
	}
	// Notifications (no id, or a null id) get no answer and must do nothing.
	lines = append(lines,
		`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"delete_issue","arguments":{"ref":"VELO-1"}}}`,
		`{"jsonrpc":"2.0","id":null,"method":"tools/call","params":{"name":"delete_issue","arguments":{"ref":"VELO-2"}}}`,
		`{"jsonrpc":"2.0","id":"s","method":"Tools/Call","params":{"name":"delete_issue","arguments":{"ref":"VELO-1"}}}`,
		`{"jsonrpc":"2.0","id":"str","method":"tools/call","params":{"name":"delete_issue","arguments":{"ref":"VELO-1"}}}`,
	)
	got := qaDelServe(t, e.api, false, lines)
	for i, p := range params {
		r, ok := got[fmt.Sprint(i+1)]
		if !ok {
			t.Errorf("no response to %s", p)
			continue
		}
		if r.Error == nil || r.Error.Code != -32602 {
			t.Errorf("%s: want -32602 error, got error=%+v result=%s", p, r.Error, r.Result)
		}
		if len(r.Result) != 0 && string(r.Result) != "null" {
			t.Errorf("%s: an error response also carries a result: %s", p, r.Result)
		}
	}
	if r := got[`"s"`]; r.Error == nil || r.Error.Code != -32601 {
		t.Errorf("Tools/Call: want -32601, got %+v", r.Error)
	}
	if r := got[`"str"`]; r.Error == nil || r.Error.Code != -32602 || !strings.Contains(r.Error.Message, "--allow-delete") {
		t.Errorf("string id: want -32602 naming --allow-delete, got %+v", r.Error)
	}
	if len(got) != len(params)+2 {
		t.Errorf("want %d responses (notifications unanswered), got %d", len(params)+2, len(got))
	}
	if d := e.deletes(); len(d) != 0 {
		t.Errorf("refused calls reached the API: %v", d)
	}
	if after := e.snapshot(t); after != before {
		t.Errorf("rows or files changed on refused calls:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

// The refusal does not end the session or poison later calls.
func TestQADeleteRefusedSessionKeepsWorking(t *testing.T) {
	e := qaDelSetup(t)
	got := qaDelServe(t, e.api, false, []string{
		qaDelCall(1, `{"name":"delete_issue","arguments":{"ref":"VELO-1"}}`),
		qaDelCall(2, `{"name":"get_issue","arguments":{"ref":"VELO-1"}}`),
		qaDelCall(3, `{"name":"delete_issue","arguments":{"ref":"VELO-1"}}`),
		`{"jsonrpc":"2.0","id":4,"method":"tools/list"}`,
		qaDelCall(5, `{"name":"add_comment","arguments":{"ref":"VELO-1","body":"still here"}}`),
	})
	if r := got["2"]; r.Error != nil || !strings.Contains(string(r.Result), "VELO-1") {
		t.Errorf("get_issue after refusal: %+v %s", r.Error, r.Result)
	}
	if r := got["3"]; r.Error == nil || r.Error.Code != -32602 {
		t.Errorf("second refusal: %+v", r.Error)
	}
	if r := got["5"]; r.Error != nil || strings.Contains(string(r.Result), `"isError":true`) {
		t.Errorf("add_comment after refusal: %+v %s", r.Error, r.Result)
	}
	if _, err := e.st.GetIssue("VELO-1"); err != nil {
		t.Errorf("VELO-1 gone: %v", err)
	}
}

func qaDelToolDefs(t *testing.T, r qaDelResp) []map[string]any {
	t.Helper()
	if r.Error != nil {
		t.Fatalf("tools/list error: %+v", r.Error)
	}
	var res struct {
		Tools []map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(r.Result, &res); err != nil {
		t.Fatal(err)
	}
	return res.Tools
}

// tools/list without the flag is exactly the full list minus delete_issue,
// in the same order with the same definitions, every time it is asked, and
// asking without the flag does not change what a session with the flag gets.
func TestQAToolsListContents(t *testing.T) {
	e := qaDelSetup(t)
	list := `{"jsonrpc":"2.0","id":%d,"method":"tools/list"}`
	off := qaDelServe(t, e.api, false, []string{fmt.Sprintf(list, 1), fmt.Sprintf(list, 2), fmt.Sprintf(list, 3)})
	on := qaDelServe(t, e.api, true, []string{fmt.Sprintf(list, 1), fmt.Sprintf(list, 2)})
	off2 := qaDelServe(t, e.api, false, []string{fmt.Sprintf(list, 1)})

	full := qaDelToolDefs(t, on["1"])
	if !reflect.DeepEqual(full, qaDelToolDefs(t, on["2"])) {
		t.Error("tools/list with the flag differs between calls")
	}
	var want []map[string]any
	var del map[string]any
	for _, tool := range full {
		if tool["name"] == "delete_issue" {
			del = tool
			continue
		}
		want = append(want, tool)
	}
	if del == nil {
		t.Fatal("delete_issue missing with --allow-delete")
	}
	ann, _ := del["annotations"].(map[string]any)
	if ann["destructiveHint"] != true || ann["readOnlyHint"] != false {
		t.Errorf("delete_issue hints: %v", ann)
	}
	if len(full) != 19 || len(want) != 18 {
		t.Errorf("want 19 tools with the flag and 18 without, got %d and %d", len(full), len(want))
	}
	for _, id := range []string{"1", "2", "3"} {
		if got := qaDelToolDefs(t, off[id]); !reflect.DeepEqual(got, want) {
			t.Errorf("tools/list #%s without the flag is not the full list minus delete_issue:\n%v", id, got)
		}
	}
	if !reflect.DeepEqual(qaDelToolDefs(t, off2["1"]), want) {
		t.Error("a later session without the flag differs")
	}
	// No tool description in the reduced list points agents at delete_issue.
	b, _ := json.Marshal(want)
	if strings.Contains(string(b), "delete_issue") {
		t.Errorf("reduced tool list still mentions delete_issue: %s", b)
	}
}

// Prompts and resources do not tell the agent to call delete_issue when it
// is off.
func TestQAPromptsDoNotMentionDelete(t *testing.T) {
	e := qaDelSetup(t)
	got := qaDelServe(t, e.api, false, []string{
		`{"jsonrpc":"2.0","id":1,"method":"prompts/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"prompts/get","params":{"name":"work_on_issue","arguments":{"ref":"VELO-1"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"prompts/get","params":{"name":"split_issue","arguments":{"ref":"VELO-1"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
	})
	for id, r := range got {
		if strings.Contains(string(r.Result), "delete_issue") {
			t.Errorf("response %s mentions delete_issue: %s", id, r.Result)
		}
	}
}

// With --allow-delete the tool deletes the issue with its comments,
// attachment rows and files, and nothing else; a second call is a tool error.
func TestQADeleteAllowedRemovesOnlyThatIssue(t *testing.T) {
	e := qaDelSetup(t)
	got := qaDelServe(t, e.api, true, []string{
		qaDelCall(1, `{"name":"delete_issue","arguments":{"ref":"VELO-2"}}`),
		qaDelCall(2, `{"name":"delete_issue","arguments":{"ref":"VELO-2"}}`),
		qaDelCall(3, `{"name":"delete_issue","arguments":{}}`),
		qaDelCall(4, `{"name":"Delete_Issue","arguments":{"ref":"VELO-1"}}`),
	})
	if r := got["1"]; r.Error != nil || !strings.Contains(string(r.Result), "Deleted VELO-2") {
		t.Errorf("delete: %+v %s", r.Error, r.Result)
	}
	for _, id := range []string{"2", "3"} {
		if r := got[id]; r.Error != nil || !strings.Contains(string(r.Result), `"isError":true`) {
			t.Errorf("call %s: want a tool error, got %+v %s", id, r.Error, r.Result)
		}
	}
	if r := got["4"]; r.Error == nil || r.Error.Code != -32602 {
		t.Errorf("Delete_Issue with the flag: want -32602, got %+v %s", r.Error, r.Result)
	}
	if _, err := e.st.GetIssue("VELO-2"); err == nil {
		t.Error("VELO-2 still exists")
	}
	for _, ref := range []string{"VELO-1", "VELO-3"} {
		if _, err := e.st.GetIssue(ref); err != nil {
			t.Errorf("%s gone: %v", ref, err)
		}
	}
	var comments, atts int
	e.raw.QueryRow(`SELECT COUNT(*) FROM comments`).Scan(&comments)
	e.raw.QueryRow(`SELECT COUNT(*) FROM attachments`).Scan(&atts)
	if comments != 2 || atts != 1 {
		t.Errorf("want 2 comments and 1 attachment left, got %d and %d", comments, atts)
	}
	if _, err := os.Stat(filepath.Join(e.uploads, "qa1_file.txt")); !os.IsNotExist(err) {
		t.Errorf("VELO-2's upload file still on disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.uploads, "qa0_file.txt")); err != nil {
		t.Errorf("VELO-1's upload file gone: %v", err)
	}
	if d := e.deletes(); len(d) != 2 {
		t.Errorf("want 2 DELETE requests (calls 1 and 2), got %v", d)
	}
}

// Without the flag, no other tool removes an issue, comment or attachment,
// whatever arguments it gets. The only DELETE the server sees is unlink.
func TestQAOtherToolsDoNotRemoveRows(t *testing.T) {
	e := qaDelSetup(t)
	count := func() (int, int, int) {
		var i, c, a int
		e.raw.QueryRow(`SELECT COUNT(*) FROM issues`).Scan(&i)
		e.raw.QueryRow(`SELECT COUNT(*) FROM comments`).Scan(&c)
		e.raw.QueryRow(`SELECT COUNT(*) FROM attachments`).Scan(&a)
		return i, c, a
	}
	i0, c0, a0 := count()
	calls := []string{
		`{"name":"update_issue","arguments":{"ref":"VELO-1","description":"","title":"x","parent":"","cycle":"","assignee":""}}`,
		`{"name":"update_issue","arguments":{"ref":"VELO-3","parent":""}}`,
		`{"name":"update_issue","arguments":{"ref":"VELO-2","state":"Canceled"}}`,
		`{"name":"update_issue","arguments":{"ref":"VELO-2","labels":[]}}`,
		`{"name":"update_issue","arguments":{"ref":"VELO-2","delete":true,"deleted":true}}`,
		`{"name":"unlink_issues","arguments":{"ref":"VELO-1","target":"VELO-2"}}`,
		`{"name":"unlink_issues","arguments":{"ref":"VELO-1","target":"VELO-3"}}`,
		`{"name":"add_comment","arguments":{"ref":"VELO-1","body":""}}`,
		`{"name":"check_item","arguments":{"ref":"VELO-1","index":0}}`,
		`{"name":"claim_issue","arguments":{"ref":"VELO-2"}}`,
		`{"name":"update_cycle","arguments":{"project":"VELO","cycle":"nope"}}`,
		`{"name":"create_issue","arguments":{"project":"VELO","title":"new","parent":"VELO-1"}}`,
		`{"name":"export_project","arguments":{"project":"VELO"}}`,
	}
	var lines []string
	for i, c := range calls {
		lines = append(lines, qaDelCall(i+1, c))
	}
	got := qaDelServe(t, e.api, false, lines)
	for _, id := range []string{"1", "2", "6", "12"} { // these calls must succeed, or the test proves little
		if r := got[id]; r.Error != nil || strings.Contains(string(r.Result), `"isError":true`) {
			t.Errorf("call %s (%s) failed: %+v %s", id, calls[mustAtoi(id)-1], r.Error, r.Result)
		}
	}
	i1, c1, a1 := count()
	if i1 < i0 || c1 < c0 || a1 < a0 {
		t.Errorf("rows removed by other tools: issues %d->%d comments %d->%d attachments %d->%d", i0, i1, c0, c1, a0, a1)
	}
	for _, d := range e.deletes() {
		if !strings.Contains(d, "/links/") {
			t.Errorf("unexpected DELETE from a non-delete tool: %s", d)
		}
	}
	for _, f := range []string{"qa0_file.txt", "qa1_file.txt"} {
		if _, err := os.Stat(filepath.Join(e.uploads, f)); err != nil {
			t.Errorf("upload %s removed: %v", f, err)
		}
	}
}

// HTTP DELETE is unchanged: any write token can still delete; a read token
// cannot.
func TestQAHTTPDeleteUnchanged(t *testing.T) {
	e := qaDelSetup(t)
	readTok, _, err := e.st.CreateAPIToken(e.adminID, "ro", db.TokenScope{Access: "read"})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.New(e.url, readTok).DeleteIssue("VELO-2"); err == nil {
		t.Error("read token deleted an issue")
	}
	if err := e.api.DeleteIssue("VELO-2"); err != nil {
		t.Errorf("write token DELETE /api/issues: %v", err)
	}
	if _, err := e.st.GetIssue("VELO-2"); err == nil {
		t.Error("VELO-2 still exists after HTTP DELETE")
	}
}

func mustAtoi(s string) int {
	var n int
	fmt.Sscan(s, &n)
	return n
}
