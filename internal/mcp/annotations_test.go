package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// Every tool declares all four MCP tool hints as booleans, and they match
// what the tool does: reads are read-only, only overwrites and deletions are
// destructive, and no tool reaches outside Velo.
func TestEveryToolHasAllFourHints(t *testing.T) {
	readOnly := map[string]bool{"list_projects": true, "get_project": true, "list_users": true, "list_issues": true,
		"get_issue": true, "search_issues": true, "next_issue": true, "export_project": true,
		"list_notifications": true}
	destructive := map[string]bool{"update_issue": true, "update_cycle": true, "delete_issue": true, "unlink_issues": true}
	nonIdempotent := map[string]bool{"create_issue": true, "add_comment": true, "create_label": true, "create_cycle": true}
	tools := toolDefinitions()
	if len(tools) != 20 {
		t.Fatalf("%d tools; update this test when adding one", len(tools))
	}
	for _, tool := range tools {
		name := tool["name"].(string)
		a, ok := tool["annotations"].(map[string]any)
		if !ok {
			t.Errorf("%s: no annotations", name)
			continue
		}
		want := map[string]bool{
			"readOnlyHint":    readOnly[name],
			"destructiveHint": destructive[name],
			"idempotentHint":  !nonIdempotent[name],
			"openWorldHint":   false,
		}
		for hint, w := range want {
			got, ok := a[hint].(bool)
			if !ok || got != w {
				t.Errorf("%s: %s = %v, want %v", name, hint, a[hint], w)
			}
		}
	}
}

// Every tool has an entry in toolHints and every entry names a tool, so a
// new or renamed tool cannot go out with made-up hints.
func TestToolHintsMatchTheTools(t *testing.T) {
	names := map[string]bool{}
	for _, tool := range toolList() {
		name := tool["name"].(string)
		names[name] = true
		if _, ok := toolHints[name]; !ok {
			t.Errorf("tool %s has no entry in toolHints", name)
		}
	}
	for name := range toolHints {
		if !names[name] {
			t.Errorf("toolHints has %s, which is not a tool", name)
		}
	}
}

// initialize answers with the version the client asked for when Velo
// supports it, and otherwise with Velo's latest.
func TestInitializeNegotiatesTheProtocolVersion(t *testing.T) {
	for asked, want := range map[string]string{
		"2025-06-18": "2025-06-18",
		"2024-11-05": "2024-11-05",
		"2025-03-26": "2024-11-05", // needs batching, which Velo does not do; such a client may know no later version
		"2099-01-01": "2025-06-18",
		"":           "2025-06-18",
	} {
		params := `{}`
		if asked != "" {
			params = `{"protocolVersion":"` + asked + `"}`
		}
		var out bytes.Buffer
		in := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":` + params + "}\n"
		if err := ServeStdio(strings.NewReader(in), &out, nil, true); err != nil {
			t.Fatal(err)
		}
		var r struct {
			Result struct {
				ProtocolVersion string `json:"protocolVersion"`
			} `json:"result"`
		}
		if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Result.ProtocolVersion != want {
			t.Errorf("asked %q: got %q (%v), want %q", asked, r.Result.ProtocolVersion, err, want)
		}
	}
}

// MCP 2025-06-18: calling a tool that does not exist is a protocol error.
func TestUnknownToolIsAProtocolError(t *testing.T) {
	var out bytes.Buffer
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"no_such_tool","arguments":{"priority":"x"}}}` + "\n"
	if err := ServeStdio(strings.NewReader(in), &out, nil, true); err != nil {
		t.Fatal(err)
	}
	var r struct {
		Error *struct {
			Code int `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Error == nil || r.Error.Code != -32602 {
		t.Errorf("unknown tool: %s", out.String())
	}
}
