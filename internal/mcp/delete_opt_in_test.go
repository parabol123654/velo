package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/client"
)

// serveDelete runs tools/list then tools/call delete_issue VELO-1 and returns
// the tool names listed, the call's protocol error (nil if none) and its text.
func serveDelete(t *testing.T, api *client.Client, allowDelete bool) ([]string, *rpcError, string) {
	t.Helper()
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"delete_issue","arguments":{"ref":"VELO-1"}}}` + "\n"
	var out bytes.Buffer
	if err := ServeStdio(strings.NewReader(in), &out, api, allowDelete); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 responses, got %q", out.String())
	}
	var list struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &list); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Result.Tools {
		names = append(names, tool.Name)
	}
	var call struct {
		Error  *rpcError  `json:"error"`
		Result toolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &call); err != nil {
		t.Fatal(err)
	}
	text := ""
	if len(call.Result.Content) > 0 {
		text = call.Result.Content[0].Text
	}
	return names, call.Error, text
}

func has(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

// By default an MCP client cannot delete issues: delete_issue is not listed
// and calling it is refused as an unknown tool, leaving the issue in place.
func TestDeleteIssueOffByDefault(t *testing.T) {
	api, st := newMCPTestAPI(t, "keep me")
	names, rpcErr, _ := serveDelete(t, api, false)
	if has(names, "delete_issue") {
		t.Error("delete_issue is listed without --allow-delete")
	}
	if !has(names, "update_issue") {
		t.Errorf("other tools missing: %v", names)
	}
	if rpcErr == nil || rpcErr.Code != -32602 {
		t.Errorf("delete_issue call: want -32602 error, got %+v", rpcErr)
	}
	if _, err := st.GetIssue("VELO-1"); err != nil {
		t.Errorf("issue was deleted: %v", err)
	}
}

func TestDeleteIssueAllowed(t *testing.T) {
	api, st := newMCPTestAPI(t, "delete me")
	names, rpcErr, text := serveDelete(t, api, true)
	if !has(names, "delete_issue") {
		t.Error("delete_issue is not listed with --allow-delete")
	}
	if rpcErr != nil || !strings.Contains(text, "Deleted VELO-1") {
		t.Errorf("delete_issue call: error=%+v text=%q", rpcErr, text)
	}
	if _, err := st.GetIssue("VELO-1"); err == nil {
		t.Error("issue still exists")
	}
}
