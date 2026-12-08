package mcp

import (
	"strings"
	"testing"
)

// A misspelled argument to create_issue or update_issue is an error that
// names it and lists the valid ones, and nothing is written.
func TestCreateIssueUnknownArgument(t *testing.T) {
	api, st := newMCPTestAPI(t)
	r := qaLabelServe(t, api,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_issue","arguments":{"project":"VELO","title":"T","prio":3}}}`)[0]
	if !r.Result.IsError {
		t.Fatalf("prio was accepted: %s", qaText(r))
	}
	text := qaText(r)
	for _, want := range []string{`"prio"`, "create_issue", "priority", "title", "labels"} {
		if !strings.Contains(text, want) {
			t.Errorf("error %q does not mention %s", text, want)
		}
	}
	if _, err := st.GetIssue("VELO-1"); err == nil {
		t.Error("an issue was created")
	}
}

func TestUpdateIssueUnknownArgument(t *testing.T) {
	api, st := newMCPTestAPI(t, "One")
	r := qaLabelServe(t, api,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"update_issue","arguments":{"ref":"VELO-1","status":"Done","title":"Changed"}}}`)[0]
	if !r.Result.IsError {
		t.Fatalf("status was accepted: %s", qaText(r))
	}
	text := qaText(r)
	for _, want := range []string{`"status"`, "update_issue", "state", "ref"} {
		if !strings.Contains(text, want) {
			t.Errorf("error %q does not mention %s", text, want)
		}
	}
	iss, err := st.GetIssue("VELO-1")
	if err != nil {
		t.Fatal(err)
	}
	if iss.Title != "One" {
		t.Errorf("the issue changed: title %q", iss.Title)
	}
}

// Every known argument is still accepted.
func TestCreateIssueKnownArguments(t *testing.T) {
	api, _ := newMCPTestAPI(t)
	r := qaLabelServe(t, api,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_issue","arguments":{"project":"VELO","title":"T","description":"d","state":"Todo","priority":2,"parent":"","assignee":"me","cycle":"","due_date":"2030-01-02","labels":[]}}}`)[0]
	if r.Result.IsError {
		t.Fatalf("known arguments refused: %s", qaText(r))
	}
}

func TestIssueToolSchemasRefuseExtraProperties(t *testing.T) {
	for _, tool := range toolList() {
		name := tool["name"].(string)
		if name != "create_issue" && name != "update_issue" {
			continue
		}
		schema := tool["inputSchema"].(map[string]any)
		if v, ok := schema["additionalProperties"]; !ok || v != false {
			t.Errorf("%s: additionalProperties = %v, want false", name, v)
		}
	}
}

// An unknown argument is refused even when null, all unknown ones are named,
// and the name check comes before the type check.
func TestUnknownArgumentEdgeCases(t *testing.T) {
	api, _ := newMCPTestAPI(t, "One")
	rs := qaLabelServe(t, api,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"update_issue","arguments":{"ref":"VELO-1","status":null}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"create_issue","arguments":{"project":"VELO","title":"T","prio":1,"status":"Done"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"create_issue","arguments":{"project":"VELO","title":"T","limit":"x"}}}`)
	for i, want := range []string{
		`unknown argument "status" for update_issue`,
		`unknown arguments "prio", "status" for create_issue`,
		`unknown argument "limit" for create_issue`,
	} {
		if !rs[i].Result.IsError || !strings.Contains(qaText(rs[i]), want) {
			t.Errorf("call %d: got %q (isError %v), want it to contain %q", i+1, qaText(rs[i]), rs[i].Result.IsError, want)
		}
	}
}
