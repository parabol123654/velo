package mcp

import (
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// next_issue through ServeStdio picks by the SQL order (urgent first, then
// position, then number), honors project in any case and label, and an
// unknown project is an error result.
func TestQANextIssueToolOrder(t *testing.T) {
	e := qaUASetup(t) // VELO-1 "One", VELO-2 "Two", both priority 0
	admin := &db.User{}
	if err := e.st.DB().QueryRow(`SELECT id FROM users LIMIT 1`).Scan(&admin.ID); err != nil {
		t.Fatal(err)
	}
	for _, in := range []db.CreateIssueInput{
		{ProjectRef: "VELO", Title: "Low", Priority: 1},                                   // VELO-3
		{ProjectRef: "VELO", Title: "Urgent bug", Priority: 4, LabelIDs: []string{"bug"}}, // VELO-4
		{ProjectRef: "VELO", Title: "Urgent", Priority: 4},                                // VELO-5
	} {
		if _, err := e.st.CreateIssue(admin.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	// VELO-5 sits above VELO-4 on the board.
	if _, err := e.st.DB().Exec(`UPDATE issues SET position = -1 WHERE identifier = 'VELO-5'`); err != nil {
		t.Fatal(err)
	}
	rs := qaUAServe(t, e.api, false,
		qaUACall(1, "next_issue", `{}`),
		qaUACall(2, "next_issue", `{"project":"velo"}`),
		qaUACall(3, "next_issue", `{"project":"VELO","label":"bug"}`),
		qaUACall(4, "next_issue", `{"label":"feature"}`),
		qaUACall(5, "next_issue", `{"project":"NOPE"}`),
	)
	for i, want := range []string{`"VELO-5"`, `"VELO-5"`, `"VELO-4"`, "No issue is waiting"} {
		if rs[i].isError() || !strings.Contains(rs[i].text(), want) {
			t.Fatalf("call %d: %v %s, want %s", i+1, rs[i].isError(), rs[i].text(), want)
		}
	}
	if !rs[4].isError() {
		t.Fatalf("unknown project: %s, want an error result", rs[4].text())
	}
}
