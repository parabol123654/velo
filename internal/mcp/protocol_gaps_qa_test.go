package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
	"github.com/parabol123654/velo/internal/server"
	"github.com/parabol123654/velo/web"
)

// serveRaw feeds input as is and returns the raw response lines.
func serveRaw(t *testing.T, api *client.Client, input string) ([]rawResp, error) {
	t.Helper()
	var out bytes.Buffer
	err := ServeStdio(strings.NewReader(input), &out, api, true)
	var rs []rawResp
	for _, l := range strings.Split(out.String(), "\n") {
		if l == "" {
			continue
		}
		var r rawResp
		if e := json.Unmarshal([]byte(l), &r); e != nil {
			t.Fatalf("bad response line %q", l)
		}
		rs = append(rs, r)
	}
	return rs, err
}

// QA: notifications (no id, or a null id) still get no reply, whatever the
// method, while a broken line between them is answered.
func TestQANotificationsGetNoReply(t *testing.T) {
	api, _ := newMCPTestAPI(t)
	rs := serveLines(t, api,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"ping","id":null}`,
		`{"jsonrpc":"2.0","method":"tools/call","params":"broken"}`,
		`{"jsonrpc":"2.0","method":"nosuch/method"}`,
		`{}`,
		`{"jsonrpc":"2.0","id":9,"method":"ping"}`,
	)
	if len(rs) != 1 || string(rs[0].ID) != "9" || rs[0].Error != nil {
		t.Fatalf("want only the ping reply, got %+v", rs)
	}
}

// QA: a request with an id and params of the wrong shape gets -32602 with
// its own id; serving continues.
func TestQAMalformedParams(t *testing.T) {
	api, _ := newMCPTestAPI(t)
	lines := []string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":"x"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":[1,2]}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"check_item","arguments":[]}}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":5}}`,
		`{"jsonrpc":"2.0","id":5,"method":"resources/read"}`,
		`{"jsonrpc":"2.0","id":"s6","method":"prompts/get","params":{"name":"work_on_issue","arguments":{"ref":1}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"ping"}`,
	}
	rs := serveLines(t, api, lines...)
	if len(rs) != len(lines) {
		t.Fatalf("want %d replies, got %d: %+v", len(lines), len(rs), rs)
	}
	for i, id := range []string{"1", "2", "3", "4", "5", `"s6"`} {
		if string(rs[i].ID) != id || rs[i].Error == nil || rs[i].Error.Code != -32602 {
			t.Errorf("line %d: id=%s error=%+v, want -32602 with id %s", i, rs[i].ID, rs[i].Error, id)
		}
	}
	if string(rs[6].ID) != "7" || rs[6].Error != nil {
		t.Errorf("ping after bad params: %+v", rs[6])
	}
}

// QA: more lines that are not requests, each answered once with a null id,
// and the server keeps serving.
func TestQAInvalidRequestShapes(t *testing.T) {
	api, _ := newMCPTestAPI(t)
	cases := []struct {
		line string
		code int
	}{
		{`"just a string"`, -32600},
		{`true`, -32600},
		{`[]`, -32600},
		{`[1,2,3]`, -32600},
		{`{"jsonrpc":"2.0","id":1,"method":"ping","params":` + strings.Repeat("[", 20000) + strings.Repeat("]", 20000) + `}`, -32700},
		{`{"jsonrpc":"2.0","id":1,"method":["ping"]}`, -32600},
		{`{"jsonrpc":2,"id":1,"method":"ping"}`, -32600},
		{`{"jsonrpc":"2.0","id":1,"method":"ping"} {"jsonrpc":"2.0","id":2,"method":"ping"}`, -32700},
		{`{"jsonrpc":"2.0","id":1,"method":"ping"`, -32700},
		{`{'jsonrpc':'2.0'}`, -32700},
		{"\x00\x01", -32700},
	}
	for _, c := range cases {
		rs := serveLines(t, api, c.line, `{"jsonrpc":"2.0","id":"after","method":"ping"}`)
		short := c.line
		if len(short) > 60 {
			short = short[:60] + "..."
		}
		if len(rs) != 2 {
			t.Errorf("%q: want 2 replies, got %+v", short, rs)
			continue
		}
		if rs[0].Error == nil || rs[0].Error.Code != c.code || string(rs[0].ID) != "null" {
			t.Errorf("%q: id=%s error=%+v, want %d with a null id", short, rs[0].ID, rs[0].Error, c.code)
		}
		if string(rs[1].ID) != `"after"` || rs[1].Error != nil {
			t.Errorf("%q: next line not served: %+v", short, rs[1])
		}
	}
}

// QA: JSON-RPC allows only a string, number or null as id; an object or
// boolean id is an invalid request, not something to echo back.
func TestQAWrongIDType(t *testing.T) {
	api, _ := newMCPTestAPI(t)
	for _, line := range []string{
		`{"jsonrpc":"2.0","id":{"a":1},"method":"ping"}`,
		`{"jsonrpc":"2.0","id":[1],"method":"ping"}`,
		`{"jsonrpc":"2.0","id":true,"method":"ping"}`,
	} {
		rs := serveLines(t, api, line)
		if len(rs) != 1 || rs[0].Error == nil || rs[0].Error.Code != -32600 || string(rs[0].ID) != "null" {
			t.Errorf("%s: got %+v, want one -32600 reply with a null id", line, rs)
		}
	}
}

// QA: leading and trailing whitespace, CRLF line ends and a final line with
// no newline are served; a UTF-8 BOM before the JSON is not JSON (-32700)
// and does not stop the server.
func TestQAWhitespaceCRLFAndBOM(t *testing.T) {
	api, _ := newMCPTestAPI(t)
	input := "  \t{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"ping\"}  \r\n" +
		"\r\n" +
		"{\"jsonrpc\":\"2.0\",\"id\":2,\"method\":\"ping\"}\r\n" +
		"\ufeff{\"jsonrpc\":\"2.0\",\"id\":3,\"method\":\"ping\"}\n" +
		"\r\n   \n" +
		"{\"jsonrpc\":\"2.0\",\"id\":4,\"method\":\"ping\"}"
	rs, err := serveRaw(t, api, input)
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 4 {
		t.Fatalf("want 4 replies, got %+v", rs)
	}
	for i, want := range []string{"1", "2", "null", "4"} {
		if string(rs[i].ID) != want {
			t.Errorf("reply %d: id %s, want %s", i, rs[i].ID, want)
		}
	}
	if rs[2].Error == nil || rs[2].Error.Code != -32700 {
		t.Errorf("BOM line: %+v, want -32700", rs[2].Error)
	}
}

// QA: a request line just under the 4 MB scanner limit is served.
func TestQALongLineUnderLimit(t *testing.T) {
	api, _ := newMCPTestAPI(t)
	prefix := `{"jsonrpc":"2.0","id":1,"method":"ping","pad":"`
	pad := strings.Repeat("a", 4*1024*1024-len(prefix)-2-16)
	rs, err := serveRaw(t, api, prefix+pad+`"}`+"\n"+`{"jsonrpc":"2.0","id":2,"method":"ping"}`+"\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 || string(rs[0].ID) != "1" || rs[0].Error != nil || string(rs[1].ID) != "2" {
		t.Fatalf("got %+v", rs)
	}
	// A broken line of the same size gets one -32700, not a crash.
	rs, err = serveRaw(t, api, "{"+pad+"\n"+`{"jsonrpc":"2.0","id":2,"method":"ping"}`+"\n")
	if err != nil || len(rs) != 2 || rs[0].Error == nil || rs[0].Error.Code != -32700 || string(rs[1].ID) != "2" {
		t.Fatalf("long broken line: %v %+v", err, rs)
	}
}

// QA: a line over the 4 MB limit ends ServeStdio with bufio.ErrTooLong
// (documented behavior check: no hang, no partial reply, no panic).
func TestQALongLineOverLimit(t *testing.T) {
	api, _ := newMCPTestAPI(t)
	line := `{"jsonrpc":"2.0","id":1,"method":"ping","pad":"` + strings.Repeat("a", 4*1024*1024) + `"}`
	rs, err := serveRaw(t, api, line+"\n"+`{"jsonrpc":"2.0","id":2,"method":"ping"}`+"\n")
	if !errors.Is(err, bufio.ErrTooLong) {
		t.Fatalf("err %v, want bufio.ErrTooLong", err)
	}
	if len(rs) != 0 {
		t.Errorf("replies before the error: %+v", rs)
	}
}

// qaScopedAPI starts a server with projects VELO and OPS and returns an
// admin client and a client whose token is restricted to VELO.
func qaScopedAPI(t *testing.T) (admin, veloOnly *client.Client, st *db.Store) {
	t.Helper()
	tmp := t.TempDir()
	st, err := db.Open(filepath.Join(tmp, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	u, err := st.CreateFirstAdmin("agent@velo.dev", "Agent", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"VELO", "OPS"} {
		if _, err := st.CreateProject(k, k, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := st.CreateIssue(u.ID, db.CreateIssueInput{ProjectRef: k, Title: k + " secret", Description: "- [ ] a\n- [ ] b"}); err != nil {
			t.Fatal(err)
		}
	}
	full, _, err := st.CreateAPIToken(u.ID, "full", db.TokenScope{})
	if err != nil {
		t.Fatal(err)
	}
	scoped, _, err := st.CreateAPIToken(u.ID, "velo", db.TokenScope{Projects: []string{"VELO"}})
	if err != nil {
		t.Fatal(err)
	}
	distFS, _ := web.DistFS()
	srv, _ := server.New(st, tmp, distFS)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return client.New(ts.URL, full), client.New(ts.URL, scoped), st
}

func qaRead(t *testing.T, api *client.Client, uri string) rawResp {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "resources/read", "params": map[string]string{"uri": uri}})
	rs := serveLines(t, api, string(b))
	if len(rs) != 1 {
		t.Fatalf("%s: want 1 reply, got %+v", uri, rs)
	}
	return rs[0]
}

// QA: resources/read against a real server: missing projects and issues are
// -32002, a project outside the token's scope is -32603 with the 403 text,
// and readable resources still work.
func TestQAResourceReadRealServer(t *testing.T) {
	admin, scoped, _ := qaScopedAPI(t)
	for _, c := range []struct {
		api  *client.Client
		uri  string
		code int
	}{
		{admin, "velo://project/NOPE", -32002},
		{admin, "velo://project/", -32002},
		{admin, "velo://issue/NOPE-1", -32002},
		{admin, "velo://issue/VELO-0", -32002},
		{admin, "velo://issue/", -32002},
		{admin, "VELO://issue/VELO-1", -32002},
		{admin, "velo://issue/VELO-1/../../projects", -32002},
		{scoped, "velo://project/NOPE", -32002},
		{scoped, "velo://issue/OPS-1", -32603},
		{scoped, "velo://project/OPS", -32603},
	} {
		r := qaRead(t, c.api, c.uri)
		if r.Error == nil || r.Error.Code != c.code {
			t.Errorf("%s: %+v, want code %d", c.uri, r.Error, c.code)
			continue
		}
		if c.code == -32603 && !strings.Contains(r.Error.Message, "API 403") {
			t.Errorf("%s: message %q lacks the 403", c.uri, r.Error.Message)
		}
		if strings.Contains(r.Error.Message, "OPS secret") {
			t.Errorf("%s: error leaks the other project's issue: %q", c.uri, r.Error.Message)
		}
	}
	for _, uri := range []string{"velo://issue/VELO-1", "velo://project/VELO", "velo://project/velo"} {
		if r := qaRead(t, scoped, uri); r.Error != nil {
			t.Errorf("%s: %+v", uri, r.Error)
		}
	}
}

// QA: a token that is not accepted (401) is -32603, not "not found".
func TestQAResourceReadBadToken(t *testing.T) {
	tmp := t.TempDir()
	st, err := db.Open(filepath.Join(tmp, "velo.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if _, err := st.CreateFirstAdmin("a@velo.dev", "A", "secret123"); err != nil {
		t.Fatal(err)
	}
	distFS, _ := web.DistFS()
	srv, _ := server.New(st, tmp, distFS)
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	for _, tok := range []string{"velo_wrong", ""} {
		if r := qaRead(t, client.New(ts.URL, tok), "velo://issue/VELO-1"); r.Error == nil || r.Error.Code != -32603 {
			t.Errorf("token %q: %+v, want -32603", tok, r.Error)
		}
	}
}

// QA: check_item with expect through ServeStdio, the way an agent calls it.
func TestQACheckItemExpectStdio(t *testing.T) {
	admin, scoped, st := qaScopedAPI(t)
	call := func(api *client.Client, args map[string]any) (string, bool) {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": "check_item", "arguments": args}})
		var out bytes.Buffer
		if err := ServeStdio(strings.NewReader(string(b)+"\n"), &out, api, true); err != nil {
			t.Fatal(err)
		}
		var resp struct {
			Result toolResult `json:"result"`
		}
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil || len(resp.Result.Content) != 1 {
			t.Fatalf("reply %q: %v", out.String(), err)
		}
		return resp.Result.Content[0].Text, resp.Result.IsError
	}
	desc := func(ref string) string {
		iss, err := st.GetIssue(ref)
		if err != nil {
			t.Fatal(err)
		}
		return iss.Description
	}
	u, err := st.AuthenticatePassword("agent@velo.dev", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateIssue(u.ID, "VELO-1", db.UpdateIssueInput{Description: ptr("- [ ] Ünïcode Straße ✓\n- [ ] second\n- [ ] Second")}); err != nil {
		t.Fatal(err)
	}
	before := desc("VELO-1")

	// expect without index is refused (400) and nothing changes.
	if text, isErr := call(admin, map[string]any{"ref": "VELO-1", "item": "second", "expect": "second"}); !isErr || !strings.Contains(text, "API 400") || !strings.Contains(text, "expect needs an index") {
		t.Errorf("expect without index: %v %q", isErr, text)
	}
	// index 0 counts as no index.
	if text, isErr := call(admin, map[string]any{"ref": "VELO-1", "index": 0, "expect": "second"}); !isErr || !strings.Contains(text, "API 400") {
		t.Errorf("expect with index 0: %v %q", isErr, text)
	}
	// out-of-range index with expect.
	if text, isErr := call(admin, map[string]any{"ref": "VELO-1", "index": 4, "expect": "second"}); !isErr || !strings.Contains(text, "API 400") || !strings.Contains(text, "no item 4") {
		t.Errorf("expect with index 4: %v %q", isErr, text)
	}
	// a wrong expect says what is there now.
	if text, isErr := call(admin, map[string]any{"ref": "VELO-1", "index": 2, "expect": "first"}); !isErr || !strings.Contains(text, `"second"`) {
		t.Errorf("wrong expect: %v %q", isErr, text)
	}
	// a substring is not enough for expect.
	if _, isErr := call(admin, map[string]any{"ref": "VELO-1", "index": 1, "expect": "Ünïcode"}); !isErr {
		t.Errorf("partial expect accepted")
	}
	// a number where a string belongs is not the item's text.
	if _, isErr := call(admin, map[string]any{"ref": "VELO-1", "index": 2, "expect": 2}); !isErr {
		t.Errorf("numeric expect accepted")
	}
	if got := desc("VELO-1"); got != before {
		t.Fatalf("a refused call changed the description: %q", got)
	}

	// case-insensitive, unicode, surrounding spaces ignored.
	text, isErr := call(admin, map[string]any{"ref": "VELO-1", "index": 1, "expect": "  ünÏcode straße ✓ "})
	if isErr || !strings.Contains(text, "- [x] Ünïcode Straße ✓") {
		t.Errorf("unicode case-insensitive expect: %v %q", isErr, text)
	}
	// "second" and "Second" differ only in case: index picks exactly one.
	text, isErr = call(admin, map[string]any{"ref": "VELO-1", "index": 3, "expect": "SECOND"})
	if isErr || !strings.Contains(text, "- [ ] second\n- [x] Second") {
		t.Errorf("index 3 with expect: %v %q", isErr, text)
	}
	// unticking with expect, then idempotent repeat.
	for i := 0; i < 2; i++ {
		text, isErr = call(admin, map[string]any{"ref": "VELO-1", "index": 3, "expect": "second", "checked": false})
		if isErr || !strings.Contains(text, "- [ ] Second") {
			t.Errorf("untick %d: %v %q", i, isErr, text)
		}
	}
	// whitespace-only expect is no expect.
	if text, isErr := call(admin, map[string]any{"ref": "VELO-1", "index": 2, "expect": "   "}); isErr {
		t.Errorf("blank expect: %q", text)
	}

	// a token for another project cannot tick there, even with the right expect.
	opsBefore := desc("OPS-1")
	if text, isErr := call(scoped, map[string]any{"ref": "OPS-1", "index": 1, "expect": "a"}); !isErr || !strings.Contains(text, "API 403") {
		t.Errorf("other project: %v %q", isErr, text)
	}
	if desc("OPS-1") != opsBefore {
		t.Errorf("scoped token ticked OPS-1")
	}
	if text, isErr := call(scoped, map[string]any{"ref": "VELO-9", "index": 1, "expect": "a"}); !isErr || !strings.Contains(text, "API 404") {
		t.Errorf("missing issue: %v %q", isErr, text)
	}
}

func ptr[T any](v T) *T { return &v }
