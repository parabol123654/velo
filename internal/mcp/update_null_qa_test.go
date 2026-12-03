package mcp

import (
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// qaNullSnapshot is every field update_issue can change, for comparing.
func qaNullSnapshot(t *testing.T, st *db.Store) db.Issue {
	t.Helper()
	iss, err := st.GetIssue("VELO-2")
	if err != nil {
		t.Fatal(err)
	}
	return *iss
}

func qaNullSame(a, b db.Issue) bool {
	return a.Title == b.Title && a.Description == b.Description && a.StateID == b.StateID &&
		a.Priority == b.Priority && a.ParentID == b.ParentID && a.AssigneeID == b.AssigneeID &&
		a.CycleID == b.CycleID && labelIDs(&a) == labelIDs(&b)
}

func qaActivityCount(t *testing.T, st *db.Store, ref string) int {
	t.Helper()
	iss, err := st.GetIssue(ref)
	if err != nil {
		t.Fatal(err)
	}
	acts, err := st.ListActivities(iss.ID)
	if err != nil {
		t.Fatal(err)
	}
	return len(acts)
}

// Every field null at once is a no-op: no error, nothing changed, no activity.
func TestQAUpdateIssueAllNull(t *testing.T) {
	st, update := nullTestIssue(t)
	before := qaNullSnapshot(t, st)
	acts := qaActivityCount(t, st, "VELO-2")
	r := update(`"title":null,"description":null,"state":null,"priority":null,"parent":null,"assignee":null,"cycle":null,"labels":null`)
	if r.Result.IsError {
		t.Fatalf("all null gave an error: %s", qaText(r))
	}
	if after := qaNullSnapshot(t, st); !qaNullSame(before, after) {
		t.Errorf("all null changed the issue:\nbefore %+v\nafter  %+v", before, after)
	}
	if n := qaActivityCount(t, st, "VELO-2"); n != acts {
		t.Errorf("all null logged %d activities", n-acts)
	}
}

// Null and real values in one call: the real ones apply, the null ones keep.
func TestQAUpdateIssueMixNullAndValues(t *testing.T) {
	st, update := nullTestIssue(t)
	before := qaNullSnapshot(t, st)
	r := update(`"title":"New title","description":null,"state":"In Progress","priority":null,"parent":null,"assignee":"","cycle":null,"labels":[]`)
	if r.Result.IsError {
		t.Fatalf("mixed call gave an error: %s", qaText(r))
	}
	after := qaNullSnapshot(t, st)
	if after.Title != "New title" {
		t.Errorf("title = %q", after.Title)
	}
	if after.StateName != "In Progress" {
		t.Errorf("state = %q", after.StateName)
	}
	if after.AssigneeID != "" {
		t.Errorf("assignee not cleared: %q", after.AssigneeID)
	}
	if len(after.Labels) != 0 {
		t.Errorf("labels [] did not clear: %v", after.Labels)
	}
	if after.Description != before.Description || after.Priority != before.Priority ||
		after.ParentID != before.ParentID || after.CycleID != before.CycleID {
		t.Errorf("a null field changed:\nbefore %+v\nafter  %+v", before, after)
	}
}

// title "" is refused, as over HTTP, and changes nothing.
func TestQAUpdateIssueEmptyTitleRefused(t *testing.T) {
	st, update := nullTestIssue(t)
	before := qaNullSnapshot(t, st)
	r := update(`"title":"","priority":1`)
	if !r.Result.IsError || !strings.Contains(qaText(r), "title") {
		t.Fatalf("title \"\" should be refused, got isError=%v %s", r.Result.IsError, qaText(r))
	}
	if after := qaNullSnapshot(t, st); !qaNullSame(before, after) {
		t.Errorf("refused call changed the issue:\nbefore %+v\nafter  %+v", before, after)
	}
	// Whitespace only is empty too.
	if r := update(`"title":"   "`); !r.Result.IsError {
		t.Errorf("blank title accepted: %s", qaText(r))
	}
}

// description "" clears it; state "" is refused (no state has an empty name).
func TestQAUpdateIssueEmptyDescriptionAndState(t *testing.T) {
	st, update := nullTestIssue(t)
	if r := update(`"description":""`); r.Result.IsError {
		t.Fatalf("description \"\": %s", qaText(r))
	}
	if d := qaNullSnapshot(t, st).Description; d != "" {
		t.Errorf("description not cleared: %q", d)
	}
	before := qaNullSnapshot(t, st)
	if r := update(`"state":""`); !r.Result.IsError {
		t.Errorf("state \"\" accepted: %s", qaText(r))
	}
	if after := qaNullSnapshot(t, st); !qaNullSame(before, after) {
		t.Errorf("state \"\" changed the issue")
	}
}

// labels [] clears; labels null keeps (covered alone in update_null_test.go,
// here after a clear to be sure null does not restore or clear again).
func TestQAUpdateIssueLabelsEmptyVsNull(t *testing.T) {
	st, update := nullTestIssue(t)
	if r := update(`"labels":null`); r.Result.IsError {
		t.Fatal(qaText(r))
	}
	if n := len(qaNullSnapshot(t, st).Labels); n != 1 {
		t.Fatalf("labels null: want 1 label, got %d", n)
	}
	if r := update(`"labels":[]`); r.Result.IsError {
		t.Fatal(qaText(r))
	}
	if n := len(qaNullSnapshot(t, st).Labels); n != 0 {
		t.Fatalf("labels []: want 0 labels, got %d", n)
	}
	if r := update(`"labels":["keep-label"]`); r.Result.IsError {
		t.Fatal(qaText(r))
	}
	if n := len(qaNullSnapshot(t, st).Labels); n != 1 {
		t.Fatalf("labels [keep-label]: want 1 label, got %d", n)
	}
}

// priority null keeps, 0 sets "none", out of range and non-integers are refused.
func TestQAUpdateIssuePriority(t *testing.T) {
	st, update := nullTestIssue(t)
	if r := update(`"priority":null`); r.Result.IsError || qaNullSnapshot(t, st).Priority != 3 {
		t.Fatalf("priority null: err=%v priority=%d", r.Result.IsError, qaNullSnapshot(t, st).Priority)
	}
	if r := update(`"priority":0`); r.Result.IsError || qaNullSnapshot(t, st).Priority != 0 {
		t.Fatalf("priority 0: err=%v %s priority=%d", r.Result.IsError, qaText(r), qaNullSnapshot(t, st).Priority)
	}
	for _, bad := range []string{`5`, `-1`, `2.5`, `"3"`, `true`, `{}`, `[]`} {
		before := qaNullSnapshot(t, st)
		if r := update(`"priority":` + bad); !r.Result.IsError {
			t.Errorf("priority %s accepted: %s", bad, qaText(r))
		}
		if after := qaNullSnapshot(t, st); !qaNullSame(before, after) {
			t.Errorf("priority %s changed the issue", bad)
		}
	}
}

// A ref that does not exist is an error, also when every field is null.
func TestQAUpdateIssueUnknownRef(t *testing.T) {
	api, _ := newMCPTestAPI(t)
	for _, args := range []string{
		`"ref":"VELO-999","title":"x"`,
		`"ref":"VELO-999","title":null`,
		`"ref":"NOPE-1"`,
		`"ref":null`,
		`"ref":""`,
	} {
		r := qaLabelServe(t, api,
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"update_issue","arguments":{`+args+`}}}`)[0]
		if !r.Result.IsError {
			t.Errorf("%s: want an error, got %s", args, qaText(r))
		}
	}
}

// Unknown parent, assignee, cycle or label is refused and changes nothing.
func TestQAUpdateIssueUnknownReferences(t *testing.T) {
	st, update := nullTestIssue(t)
	before := qaNullSnapshot(t, st)
	for _, args := range []string{
		`"parent":"VELO-999"`,
		`"parent":"VELO-2"`,
		`"assignee":"nobody@velo.dev"`,
		`"cycle":"No such cycle"`,
		`"labels":["no-such-label"]`,
		`"state":"No such state"`,
	} {
		if r := update(args); !r.Result.IsError {
			t.Errorf("%s accepted: %s", args, qaText(r))
		}
		if after := qaNullSnapshot(t, st); !qaNullSame(before, after) {
			t.Errorf("%s changed the issue:\nbefore %+v\nafter  %+v", args, before, after)
		}
	}
}

// A value of the wrong JSON type for a string or array field must be refused,
// as HTTP PATCH refuses it (400 from the JSON decoder), not turned into text
// ("42", "true", "map[]") or silently dropped.
func TestQAUpdateIssueWrongTypes(t *testing.T) {
	for _, args := range []string{
		`"title":42`,
		`"title":true`,
		`"title":{}`,
		`"description":["a"]`,
		`"assignee":false`,
		`"labels":"keep-label"`,
		`"labels":{"a":1}`,
	} {
		t.Run(args, func(t *testing.T) {
			st, update := nullTestIssue(t)
			before := qaNullSnapshot(t, st)
			r := update(args)
			after := qaNullSnapshot(t, st)
			if !r.Result.IsError {
				t.Errorf("wrong type accepted (isError=false): %s", qaText(r))
			}
			if !qaNullSame(before, after) {
				t.Errorf("wrong type changed the issue:\nbefore %+v\nafter  %+v", before, after)
			}
		})
	}
}

// Several calls on one stdio stream: a null in a later call does not undo an
// earlier change, and a later "" clears what an earlier call set.
func TestQAUpdateIssueStdioSequence(t *testing.T) {
	api, st := newMCPTestAPI(t)
	if _, err := st.CreateIssue(mustAdminID(t, st), db.CreateIssueInput{ProjectRef: "VELO", Title: "Parent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(mustAdminID(t, st), db.CreateIssueInput{ProjectRef: "VELO", Title: "Child"}); err != nil {
		t.Fatal(err)
	}
	call := func(id int, args string) string {
		return `{"jsonrpc":"2.0","id":` + string(rune('0'+id)) + `,"method":"tools/call","params":{"name":"update_issue","arguments":{"ref":"VELO-2",` + args + `}}}`
	}
	rs := qaLabelServe(t, api,
		call(1, `"parent":"VELO-1","assignee":"me","priority":2`),
		call(2, `"parent":null,"assignee":null,"priority":null,"title":null`),
		call(3, `"parent":"","assignee":null`),
	)
	if len(rs) != 3 {
		t.Fatalf("want 3 responses, got %d", len(rs))
	}
	for i, r := range rs {
		if r.ID != i+1 || r.Result.IsError {
			t.Errorf("response %d: id=%d isError=%v %s", i, r.ID, r.Result.IsError, qaText(r))
		}
	}
	iss, err := st.GetIssue("VELO-2")
	if err != nil {
		t.Fatal(err)
	}
	if iss.ParentID != "" {
		t.Errorf("parent not cleared by the third call: %q", iss.ParentID)
	}
	if iss.AssigneeID == "" || iss.Priority != 2 || iss.Title != "Child" {
		t.Errorf("null in the second/third call undid a change: assignee=%q priority=%d title=%q",
			iss.AssigneeID, iss.Priority, iss.Title)
	}
}

func mustAdminID(t *testing.T, st *db.Store) string {
	t.Helper()
	u, err := st.AuthenticatePassword("agent@velo.dev", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}
