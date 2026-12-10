package mcp

import (
	"strings"
	"testing"
)

// QA for start_date through ServeStdio: valid values, wrong JSON types and
// bad dates are tool errors that change nothing, null keeps the date.
func TestQAStartDateServeStdio(t *testing.T) {
	e := qaUASetup(t)
	rs := qaUAServe(t, e.api, false,
		qaUACall(1, "create_issue", `{"project":"VELO","title":"num","start_date":20261201}`),
		qaUACall(2, "create_issue", `{"project":"VELO","title":"late","start_date":"2026-12-02","due_date":"2026-12-01"}`),
		qaUACall(3, "update_issue", `{"ref":"VELO-1","start_date":20261201}`),
		qaUACall(4, "update_issue", `{"ref":"VELO-1","start_date":{"d":"2026-12-01"}}`),
		qaUACall(5, "update_issue", `{"ref":"VELO-1","start_date":"2026-12-01","due_date":"2026-12-31"}`),
		qaUACall(6, "update_issue", `{"ref":"VELO-1","start_date":null,"title":"kept"}`),
		qaUACall(7, "update_issue", `{"ref":"VELO-1","due_date":"2026-11-30"}`),
		qaUACall(8, "update_issue", `{"ref":"VELO-1","start_date":"2026-12-31"}`),
		qaUACall(9, "create_issue", `{"project":"VELO","title":"ok","start_date":"2026-12-05"}`),
	)
	for i, wantErr := range []bool{true, true, true, true, false, false, true, false, false} {
		if rs[i].isError() != wantErr {
			t.Errorf("call %d: isError = %v, want %v: %s", i+1, rs[i].isError(), wantErr, rs[i].text())
		}
	}
	if !strings.Contains(rs[2].text(), "start_date must be a string") {
		t.Errorf("numeric start on update: %q", rs[2].text())
	}
	iss, err := e.st.GetIssue("VELO-1")
	if err != nil || iss.StartDate != "2026-12-31" || iss.DueDate != "2026-12-31" || iss.Title != "kept" {
		t.Fatalf("VELO-1: %+v %v", iss, err)
	}
	if got, err := e.st.GetIssue("VELO-3"); err != nil || got.Title != "ok" || got.StartDate != "2026-12-05" {
		t.Fatalf("only the valid create should make VELO-3: %+v %v", got, err)
	}
	if _, err := e.st.GetIssue("VELO-4"); err == nil {
		t.Fatal("a refused create_issue made an issue")
	}
}
