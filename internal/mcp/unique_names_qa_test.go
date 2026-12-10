package mcp

import (
	"strings"
	"testing"
)

// QA (gap 21): create_cycle and update_cycle through ServeStdio report a
// taken name as a tool error naming the cycle, and write nothing.
func TestQAMCPUniqueCycleNames(t *testing.T) {
	api, st := newMCPTestAPI(t)
	rs := qaLabelServe(t, api,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_cycle","arguments":{"project":"VELO","name":"Đợt Một"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"create_cycle","arguments":{"project":"VELO","name":" ĐỢT MỘT "}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"create_cycle","arguments":{"project":"VELO","name":"Two"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"update_cycle","arguments":{"project":"VELO","cycle":"two","name":"đợt một","status":"completed"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"update_cycle","arguments":{"project":"VELO","cycle":"two","name":"TWO","status":"completed"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"create_cycle","arguments":{"project":"VELO","name":42}}}`,
	)
	if len(rs) != 6 {
		t.Fatalf("%d responses", len(rs))
	}
	if rs[0].Result.IsError || rs[2].Result.IsError {
		t.Fatalf("creates: %q %q", qaText(rs[0]), qaText(rs[2]))
	}
	for _, i := range []int{1, 3} {
		if !rs[i].Result.IsError || !strings.Contains(qaText(rs[i]), "409") || !strings.Contains(qaText(rs[i]), "Đợt Một") {
			t.Errorf("call %d: want a 409 naming Đợt Một, got %v %q", i+1, rs[i].Result.IsError, qaText(rs[i]))
		}
	}
	if rs[4].Result.IsError || !strings.Contains(qaText(rs[4]), `"name": "TWO"`) || !strings.Contains(qaText(rs[4]), "completed") {
		t.Errorf("own name with status: %q", qaText(rs[4]))
	}
	// A number is taken as its text, as create_label does.
	if rs[5].Result.IsError || !strings.Contains(qaText(rs[5]), `"name": "42"`) {
		t.Errorf("numeric name: %q", qaText(rs[5]))
	}
	p, _ := st.GetProject("VELO")
	cycles, _ := st.ListCycles(p.ID)
	if len(cycles) != 3 {
		t.Errorf("cycles: %+v", cycles)
	}
}
