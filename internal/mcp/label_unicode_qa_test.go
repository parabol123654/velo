package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/client"
)

// QA: create_label through ServeStdio surfaces the Unicode-case 409.

type qaLabelResp struct {
	ID     int `json:"id"`
	Result struct {
		IsError bool `json:"isError"`
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	} `json:"result"`
}

func qaLabelServe(t *testing.T, api *client.Client, reqs ...string) []qaLabelResp {
	t.Helper()
	var out bytes.Buffer
	if err := ServeStdio(strings.NewReader(strings.Join(reqs, "\n")+"\n"), &out, api, true); err != nil {
		t.Fatal(err)
	}
	var rs []qaLabelResp
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var r qaLabelResp
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("bad line %s", line)
		}
		rs = append(rs, r)
	}
	return rs
}

func qaText(r qaLabelResp) string {
	if len(r.Result.Content) == 0 {
		return ""
	}
	return r.Result.Content[0].Text
}

func TestQAMCPCreateLabelUnicodeCase(t *testing.T) {
	api, st := newMCPTestAPI(t)
	rs := qaLabelServe(t, api,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_label","arguments":{"project":"VELO","name":"lỗi"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"create_label","arguments":{"project":"VELO","name":"LỖI"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"create_label","arguments":{"project":"VELO","name":" Lỗi "}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"create_label","arguments":{"project":"VELO","name":""}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"create_label","arguments":{"project":"VELO","name":42}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"create_label","arguments":{"project":"NOPE","name":"LỖI"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"create_label","arguments":{"project":"VELO","name":"ОШИБКА"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"create_label","arguments":{"project":"VELO","name":"ошибка"}}}`,
	)
	if len(rs) != 8 {
		t.Fatalf("want 8 responses, got %d", len(rs))
	}
	if rs[0].Result.IsError || !strings.Contains(qaText(rs[0]), "lỗi") {
		t.Errorf("create lỗi: %+v", rs[0].Result)
	}
	for _, i := range []int{1, 2} {
		if !rs[i].Result.IsError || !strings.Contains(qaText(rs[i]), `lỗi`) || !strings.Contains(strings.ToLower(qaText(rs[i])), "exist") {
			t.Errorf("variant %d: want an error result naming lỗi, got %+v", i+1, rs[i].Result)
		}
	}
	for _, i := range []int{3, 5} {
		if !rs[i].Result.IsError {
			t.Errorf("bad input %d: want an error result, got %+v", i+1, rs[i].Result)
		}
	}
	// strArg turns a number into its text, so 42 makes label "42" (existing behavior).
	if rs[4].Result.IsError || !strings.Contains(qaText(rs[4]), `"42"`) {
		t.Errorf("numeric name: %+v", rs[4].Result)
	}
	if rs[6].Result.IsError || !rs[7].Result.IsError || !strings.Contains(qaText(rs[7]), "ОШИБКА") {
		t.Errorf("Cyrillic: %+v / %+v", rs[6].Result, rs[7].Result)
	}
	p, _ := st.GetProject("VELO")
	labels, _ := st.ListLabels(p.ID)
	if len(labels) != 7 {
		t.Errorf("labels: %+v, want 4 defaults + lỗi + 42 + ОШИБКА", labels)
	}
}

// The agent loop: create_label says lỗi exists, so the agent uses "LỖI" on
// create_issue, which says the label does not exist and to create it first.
func TestQAMCPLabelExistsButUnknown(t *testing.T) {
	api, _ := newMCPTestAPI(t)
	rs := qaLabelServe(t, api,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_label","arguments":{"project":"VELO","name":"lỗi"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"create_label","arguments":{"project":"VELO","name":"LỖI"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"create_issue","arguments":{"project":"VELO","title":"t","labels":["LỖI"]}}}`,
	)
	if len(rs) != 3 || !rs[1].Result.IsError {
		t.Fatalf("setup: %+v", rs)
	}
	if rs[2].Result.IsError {
		t.Fatalf("create_issue with LỖI after create_label said lỗi exists: %s", qaText(rs[2]))
	}
}
