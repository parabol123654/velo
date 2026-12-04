package mcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/client"
	"github.com/parabol123654/velo/internal/db"
)

type rawResp struct {
	ID    json.RawMessage `json:"id"`
	Error *rpcError       `json:"error"`
}

func serveLines(t *testing.T, api *client.Client, lines ...string) []rawResp {
	t.Helper()
	var out bytes.Buffer
	if err := ServeStdio(strings.NewReader(strings.Join(lines, "\n")+"\n"), &out, api, true); err != nil {
		t.Fatal(err)
	}
	var rs []rawResp
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if l == "" {
			continue
		}
		var r rawResp
		if err := json.Unmarshal([]byte(l), &r); err != nil {
			t.Fatalf("bad response line %q", l)
		}
		rs = append(rs, r)
	}
	return rs
}

// A line that is not JSON gets a -32700 reply with a null id, JSON that is
// not a request object gets -32600, and the next line is still served.
func TestStdioParseErrorReply(t *testing.T) {
	api, _ := newMCPTestAPI(t)
	rs := serveLines(t, api, `{not json`, `{"jsonrpc":"2.0","id":7,"method":"ping"}`)
	if len(rs) != 2 {
		t.Fatalf("want 2 responses, got %d: %+v", len(rs), rs)
	}
	if rs[0].Error == nil || rs[0].Error.Code != -32700 || string(rs[0].ID) != "null" {
		t.Errorf("parse error reply: id=%s error=%+v", rs[0].ID, rs[0].Error)
	}
	if rs[1].Error != nil || string(rs[1].ID) != "7" {
		t.Errorf("next line: id=%s error=%+v", rs[1].ID, rs[1].Error)
	}
	for _, line := range []string{`123`, `null`, `[{"jsonrpc":"2.0","id":1,"method":"ping"}]`, `{"jsonrpc":"2.0","id":3,"method":5}`} {
		rs := serveLines(t, api, line)
		if len(rs) != 1 || rs[0].Error == nil || rs[0].Error.Code != -32600 || string(rs[0].ID) != "null" {
			t.Errorf("%s: %+v, want one -32600 reply with a null id", line, rs)
		}
	}
}

// resources/read answers -32002 only when the resource does not exist, and
// -32603 for any other API error.
func TestResourceReadErrorCodes(t *testing.T) {
	failing := func(status int) *client.Client {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"nope"}`))
		}))
		t.Cleanup(ts.Close)
		return client.New(ts.URL, "velo_x")
	}
	read := func(api *client.Client, uri string) *rpcError {
		rs := serveLines(t, api, `{"jsonrpc":"2.0","id":1,"method":"resources/read","params":{"uri":"`+uri+`"}}`)
		if len(rs) != 1 {
			t.Fatalf("want 1 response, got %d", len(rs))
		}
		return rs[0].Error
	}
	for _, c := range []struct {
		status int
		want   int
	}{{500, -32603}, {403, -32603}, {401, -32603}, {404, -32002}} {
		if e := read(failing(c.status), "velo://issue/VELO-1"); e == nil || e.Code != c.want {
			t.Errorf("API %d: got %+v, want code %d", c.status, e, c.want)
		}
	}
	api, _ := newMCPTestAPI(t)
	if e := read(api, "velo://issue/VELO-999"); e == nil || e.Code != -32002 {
		t.Errorf("missing issue: got %+v, want -32002", e)
	}
	if e := read(api, "velo://nosuch/x"); e == nil || e.Code != -32002 {
		t.Errorf("unknown uri: got %+v, want -32002", e)
	}
}

// check_item passes expect through: with index, the item must still have
// that text, else nothing is ticked.
func TestCheckItemExpect(t *testing.T) {
	api, st := newMCPTestAPI(t)
	admin, _ := st.AuthenticatePassword("agent@velo.dev", "secret123")
	if _, err := st.CreateIssue(admin.ID, db.CreateIssueInput{ProjectRef: "VELO", Title: "T", Description: "- [ ] first\n- [ ] second"}); err != nil {
		t.Fatal(err)
	}
	if _, err := dispatchTool(api, "check_item", map[string]any{"ref": "VELO-1", "index": 1, "expect": "second"}); err == nil {
		t.Errorf("a wrong expect was accepted")
	}
	if iss, _ := st.GetIssue("VELO-1"); strings.Contains(iss.Description, "[x]") {
		t.Fatalf("a wrong expect ticked an item: %q", iss.Description)
	}
	text, err := dispatchTool(api, "check_item", map[string]any{"ref": "VELO-1", "index": 1, "expect": "First"})
	if err != nil || !strings.Contains(text, "- [x] first") {
		t.Errorf("matching expect: %v %q", err, text)
	}
	var props map[string]any
	for _, tool := range toolDefinitions() {
		if tool["name"] == "check_item" {
			props = tool["inputSchema"].(map[string]any)["properties"].(map[string]any)
		}
	}
	if _, ok := props["expect"]; !ok {
		t.Errorf("check_item schema lacks expect")
	}
}
