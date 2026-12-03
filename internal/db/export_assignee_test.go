package db

import (
	"slices"
	"testing"
)

// A JSON export carries each issue's assignee by email, and import assigns
// the enabled user with that email; otherwise the issue stays unassigned and
// the result names it.
func TestJSONExportImportKeepsAssignees(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("Bob@Velo.local", "Bob", "secret123", "member")
	gone, _ := st.CreateUserDirect("gone@velo.local", "Gone", "secret123", "member")
	if _, err := st.CreateProject("OLD", "Old", ""); err != nil {
		t.Fatal(err)
	}
	for _, in := range []CreateIssueInput{
		{ProjectRef: "OLD", Title: "Bob's", AssigneeID: bob.ID},
		{ProjectRef: "OLD", Title: "Gone's", AssigneeID: gone.ID},
		{ProjectRef: "OLD", Title: "Nobody's"},
	} {
		if _, err := st.CreateIssue(admin.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	b, err := st.ExportProjectJSON("OLD")
	if err != nil {
		t.Fatal(err)
	}
	if got := []string{b.Issues[0].Assignee, b.Issues[1].Assignee, b.Issues[2].Assignee}; !slices.Equal(got, []string{"bob@velo.local", "gone@velo.local", ""}) {
		t.Fatalf("exported assignees %q", got)
	}

	yes := true
	if _, err := st.UpdateUser(admin.ID, gone.ID, UpdateUserInput{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	b.Project.Key, b.Project.Name = "NEW", "New"
	b.Issues[2].Assignee = "stranger@elsewhere.dev"
	res, err := st.ImportProjectBundle(admin.ID, b)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"NEW-1": bob.ID, "NEW-2": "", "NEW-3": ""}
	for ident, id := range want {
		iss, err := st.GetIssue(ident)
		if err != nil {
			t.Fatal(err)
		}
		if iss.AssigneeID != id {
			t.Errorf("%s assignee %q, want %q", ident, iss.AssigneeID, id)
		}
	}
	if !slices.Equal(res.Unassigned, []string{"NEW-2: gone@velo.local", "NEW-3: stranger@elsewhere.dev"}) {
		t.Errorf("unassigned %q", res.Unassigned)
	}
	if res.Key != "NEW" {
		t.Errorf("project %+v", res.Project)
	}
}

// Assigning by email ignores case beyond ASCII too, as emails are stored
// lower-cased with strings.ToLower.
func TestAssignByEmailIgnoresUnicodeCase(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	anne, _ := st.CreateUserDirect("änne@velo.local", "Änne", "secret123", "member")
	if _, err := st.CreateProject("UNI", "Uni", ""); err != nil {
		t.Fatal(err)
	}
	iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "UNI", Title: "t", AssigneeID: "ÄNNE@VELO.LOCAL"})
	if err != nil || iss.AssigneeID != anne.ID {
		t.Fatalf("assignee %q (%v), want Änne", iss.AssigneeID, err)
	}
	found, err := st.ListIssues(IssueFilter{ProjectRef: "UNI", AssigneeID: "ÄNNE@VELO.LOCAL"})
	if err != nil || len(found) != 1 {
		t.Fatalf("filter by assignee email: %d issues (%v), want 1", len(found), err)
	}
}
