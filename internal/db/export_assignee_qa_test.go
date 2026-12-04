package db

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// QA: JSON export and import of issue assignees (the "JSON export leaves out
// assignees" gap).

func qaAssigneeOf(t *testing.T, st *Store, ident string) string {
	t.Helper()
	iss, err := st.GetIssue(ident)
	if err != nil {
		t.Fatalf("GetIssue %s: %v", ident, err)
	}
	return iss.AssigneeID
}

func qaBundle(t *testing.T, raw string) *ExportBundle {
	t.Helper()
	var b ExportBundle
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatalf("bundle: %v", err)
	}
	return &b
}

// Whitespace and ASCII case around an email are ignored; "me", a user ID, an
// empty or blank assignee and a disabled user's email do not assign anyone.
// "me" and the ID are listed (they name nobody by email), blanks are not.
// The importer's own email assigns the importer; one email on many issues
// assigns them all.
func TestQAImportAssigneeForms(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	bob, _ := st.CreateUserDirect("bob@velo.local", "Bob", "secret123", "member")
	off, _ := st.CreateUserDirect("off@velo.local", "Off", "secret123", "member")
	yes := true
	if _, err := st.UpdateUser(admin.ID, off.ID, UpdateUserInput{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		assignee string
		want     string // user ID
		listed   string // "" for not listed
	}{
		{"  BOB@Velo.Local\t", bob.ID, ""},
		{"bob@velo.local", bob.ID, ""},
		{"\nbob@velo.local\n", bob.ID, ""},
		{"admin@velo.local", admin.ID, ""},
		{"ADMIN@VELO.LOCAL", admin.ID, ""},
		{"me", "", "me"},
		{"ME", "", "ME"},
		{bob.ID, "", bob.ID},
		{"", "", ""},
		{"   ", "", ""},
		{"off@velo.local", "", "off@velo.local"},
		{"bob@velo.local.evil", "", "bob@velo.local.evil"},
		{"%@velo.local", "", "%@velo.local"},
		{"bob@velo.loca_", "", "bob@velo.loca_"},
	}
	b := &ExportBundle{Project: Project{Key: "NEW", Name: "New"}}
	for i, c := range cases {
		b.Issues = append(b.Issues, ExportIssue{Identifier: fmt.Sprintf("OLD-%d", i+1), Title: "t", Assignee: c.assignee})
	}
	res, err := st.ImportProjectBundle(admin.ID, b)
	if err != nil {
		t.Fatal(err)
	}
	var wantListed []string
	for i, c := range cases {
		ident := fmt.Sprintf("NEW-%d", i+1)
		if got := qaAssigneeOf(t, st, ident); got != c.want {
			t.Errorf("%s (assignee %q): assigned %q, want %q", ident, c.assignee, got, c.want)
		}
		if c.listed != "" {
			wantListed = append(wantListed, ident+": "+c.listed)
		}
	}
	if !slices.Equal(res.Unassigned, wantListed) {
		t.Errorf("unassigned\n got %q\nwant %q", res.Unassigned, wantListed)
	}
}

// Emails are stored lower-cased with strings.ToLower (Unicode), and SPEC says
// import matches the email "ignoring case"; a hand-written bundle naming the
// same user in upper case with a non-ASCII letter should find them.
func TestQAImportAssigneeUnicodeCase(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	anne, err := st.CreateUserDirect("ÄNNE@velo.local", "Änne", "secret123", "member")
	if err != nil {
		t.Fatal(err)
	}
	if anne.Email != "änne@velo.local" {
		t.Fatalf("stored email %q", anne.Email)
	}
	b := &ExportBundle{Project: Project{Key: "UNI", Name: "Uni"}, Issues: []ExportIssue{
		{Identifier: "O-1", Title: "lower", Assignee: "änne@velo.local"},
		{Identifier: "O-2", Title: "upper", Assignee: "ÄNNE@VELO.LOCAL"},
	}}
	res, err := st.ImportProjectBundle(admin.ID, b)
	if err != nil {
		t.Fatal(err)
	}
	if got := qaAssigneeOf(t, st, "UNI-1"); got != anne.ID {
		t.Errorf("UNI-1 (exact email) assigned %q, want %q", got, anne.ID)
	}
	if got := qaAssigneeOf(t, st, "UNI-2"); got != anne.ID {
		t.Errorf("UNI-2 (ÄNNE@VELO.LOCAL) assigned %q, want Änne %q; unassigned %q", got, anne.ID, res.Unassigned)
	}
}

// A bundle with only a project and issues (no states, labels, cycles) keeps
// assignees; "assignee": null is no assignee; a bundle from before assignees
// were exported imports with everyone unassigned and nothing listed.
func TestQAImportAssigneeMinimalAndOldBundles(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	min := qaBundle(t, `{"project":{"key":"MIN","name":"Min"},"issues":[
		{"identifier":"X-1","title":"a","assignee":"admin@velo.local"},
		{"identifier":"X-2","title":"b","assignee":null},
		{"identifier":"X-3","title":"c","assignee":"ghost@velo.local","parent_identifier":"X-1"}]}`)
	res, err := st.ImportProjectBundle(admin.ID, min)
	if err != nil {
		t.Fatal(err)
	}
	if got := []string{qaAssigneeOf(t, st, "MIN-1"), qaAssigneeOf(t, st, "MIN-2"), qaAssigneeOf(t, st, "MIN-3")}; !slices.Equal(got, []string{admin.ID, "", ""}) {
		t.Errorf("MIN assignees %q", got)
	}
	if !slices.Equal(res.Unassigned, []string{"MIN-3: ghost@velo.local"}) {
		t.Errorf("MIN unassigned %q", res.Unassigned)
	}

	old := qaBundle(t, `{"version":1,"project":{"key":"OLD","name":"Old"},"states":[{"name":"Todo","category":"unstarted"}],
		"labels":[],"cycles":[],"issues":[{"identifier":"Y-1","number":1,"title":"a","state_name":"Todo","state_category":"unstarted","priority":2}]}`)
	res, err = st.ImportProjectBundle(admin.ID, old)
	if err != nil {
		t.Fatal(err)
	}
	if res.Unassigned != nil || qaAssigneeOf(t, st, "OLD-1") != "" {
		t.Errorf("old bundle: unassigned %q, OLD-1 assignee %q", res.Unassigned, qaAssigneeOf(t, st, "OLD-1"))
	}
	// The answer has no "unassigned" key when nothing was left unassigned.
	raw, _ := json.Marshal(res)
	if strings.Contains(string(raw), "unassigned") || !strings.Contains(string(raw), `"key":"OLD"`) {
		t.Errorf("answer JSON %s", raw)
	}

	// The wrapper still answers the plain project.
	p, err := st.ImportProjectJSON(admin.ID, qaBundle(t, `{"project":{"key":"WRP","name":"Wrp"},"issues":[{"identifier":"Z-1","title":"a","assignee":"nobody@x.y"}]}`))
	if err != nil || p.Key != "WRP" {
		t.Fatalf("ImportProjectJSON: %+v %v", p, err)
	}
}

// Export writes no "assignee" key for unassigned issues, and the email of a
// disabled assignee; a deleted assignee leaves the issue unassigned.
func TestQAExportAssigneeKeys(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	off, _ := st.CreateUserDirect("off@velo.local", "Off", "secret123", "member")
	del, _ := st.CreateUserDirect("del@velo.local", "Del", "secret123", "member")
	if _, err := st.CreateProject("EXP", "Exp", ""); err != nil {
		t.Fatal(err)
	}
	for _, in := range []CreateIssueInput{
		{ProjectRef: "EXP", Title: "none"},
		{ProjectRef: "EXP", Title: "off", AssigneeID: off.ID},
		{ProjectRef: "EXP", Title: "del", AssigneeID: del.ID},
		{ProjectRef: "EXP", Title: "me", AssigneeID: "me"},
	} {
		if _, err := st.CreateIssue(admin.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	yes := true
	if _, err := st.UpdateUser(admin.ID, off.ID, UpdateUserInput{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(admin.ID, del.ID); err != nil {
		t.Fatal(err)
	}
	b, err := st.ExportProjectJSON("EXP")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, ei := range b.Issues {
		got[ei.Title] = ei.Assignee
	}
	want := map[string]string{"none": "", "off": "off@velo.local", "del": "", "me": "admin@velo.local"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("exported assignee of %q = %q, want %q", k, got[k], v)
		}
	}
	raw, _ := json.Marshal(b.Issues[0])
	if strings.Contains(string(raw), "assignee") {
		t.Errorf("unassigned issue exports an assignee key: %s", raw)
	}
}

// Export from one server, import into another where only some users exist
// (one is disabled there): assignees match by email, others are listed in
// issue order, and parents, links, labels and comments still round-trip.
func TestQAExportImportAcrossStoresMixedAssignees(t *testing.T) {
	src := newTestStore(t)
	sAdmin, _ := src.CreateFirstAdmin("root@src.dev", "Root", "secret123")
	sAlice, _ := src.CreateUserDirect("alice@team.dev", "Alice", "secret123", "member")
	sBob, _ := src.CreateUserDirect("bob@team.dev", "Bob", "secret123", "member")
	sCarol, _ := src.CreateUserDirect("carol@team.dev", "Carol", "secret123", "member")
	if _, err := src.CreateProject("SRC", "Src", ""); err != nil {
		t.Fatal(err)
	}
	assignees := []string{sAlice.ID, sBob.ID, "", sCarol.ID, sAdmin.ID, sAlice.ID, sBob.ID}
	for i, a := range assignees {
		in := CreateIssueInput{ProjectRef: "SRC", Title: fmt.Sprintf("issue %d", i+1), AssigneeID: a, LabelIDs: []string{"Bug"}}
		if i > 0 {
			in.ParentRef = "SRC-1"
		}
		if _, err := src.CreateIssue(sAdmin.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := src.AddComment(sAdmin.ID, "SRC-2", "hello"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := src.LinkIssues(sAdmin.ID, "SRC-2", "blocks", "SRC-3"); err != nil {
		t.Fatal(err)
	}
	b, err := src.ExportProjectJSON("SRC")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}

	dst := newTestStore(t)
	dAdmin, _ := dst.CreateFirstAdmin("ops@dst.dev", "Ops", "secret123")
	dAlice, _ := dst.CreateUserDirect("ALICE@team.dev", "Alice D", "secret123", "member")
	dCarol, _ := dst.CreateUserDirect("carol@team.dev", "Carol D", "secret123", "member")
	dBob, _ := dst.CreateUserDirect("bob@team.dev", "Bob D", "secret123", "member")
	yes := true
	if _, err := dst.UpdateUser(dAdmin.ID, dBob.ID, UpdateUserInput{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	res, err := dst.ImportProjectBundle(dAdmin.ID, qaBundle(t, string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{dAlice.ID, "", "", dCarol.ID, "", dAlice.ID, ""}
	for i, w := range want {
		ident := fmt.Sprintf("SRC-%d", i+1)
		if got := qaAssigneeOf(t, dst, ident); got != w {
			t.Errorf("%s assigned %q, want %q", ident, got, w)
		}
	}
	wantListed := []string{"SRC-2: bob@team.dev", "SRC-5: root@src.dev", "SRC-7: bob@team.dev"}
	if !slices.Equal(res.Unassigned, wantListed) {
		t.Errorf("unassigned %q, want %q", res.Unassigned, wantListed)
	}
	iss, err := dst.GetIssue("SRC-3")
	if err != nil || iss.ParentIdentifier != "SRC-1" || iss.BlockedByCount != 1 || len(iss.Labels) != 1 {
		t.Errorf("SRC-3 after import: %+v %v", iss, err)
	}
	// Exporting the copy again writes the emails as the destination has them.
	b2, err := dst.ExportProjectJSON("SRC")
	if err != nil {
		t.Fatal(err)
	}
	if b2.Issues[0].Assignee != "alice@team.dev" || b2.Issues[1].Assignee != "" {
		t.Errorf("re-export assignees %q %q", b2.Issues[0].Assignee, b2.Issues[1].Assignee)
	}
}

// A failed import (a parent loop, found after issues are created) deletes the
// project and reports nothing; the fixed bundle then imports under the same
// key and lists each unassigned issue once.
func TestQAImportAssigneeFailedImportReportsNothing(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	loop := qaBundle(t, `{"project":{"key":"LOOP","name":"Loop"},"issues":[
		{"identifier":"A-1","title":"a","assignee":"ghost@velo.local","parent_identifier":"A-2"},
		{"identifier":"A-2","title":"b","assignee":"admin@velo.local","parent_identifier":"A-1"}]}`)
	res, err := st.ImportProjectBundle(admin.ID, loop)
	if err == nil || res != nil {
		t.Fatalf("parent loop imported: %+v %v", res, err)
	}
	if _, err := st.GetProject("LOOP"); err == nil {
		t.Fatal("half-imported project LOOP still exists")
	}
	loop.Issues[1].ParentIdent = ""
	res, err = st.ImportProjectBundle(admin.ID, loop)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(res.Unassigned, []string{"LOOP-1: ghost@velo.local"}) || qaAssigneeOf(t, st, "LOOP-2") != admin.ID {
		t.Errorf("fixed import: unassigned %q, LOOP-2 %q", res.Unassigned, qaAssigneeOf(t, st, "LOOP-2"))
	}
}

// Many issues, alternating a known and an unknown assignee: all known ones
// are assigned, every unknown one is listed once, in issue order.
func TestQAImportAssigneeManyIssues(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	const n = 1000
	b := &ExportBundle{Project: Project{Key: "BIG", Name: "Big"}}
	for i := 1; i <= n; i++ {
		a := "admin@velo.local"
		if i%2 == 0 {
			a = fmt.Sprintf("u%d@gone.dev", i)
		}
		b.Issues = append(b.Issues, ExportIssue{Identifier: fmt.Sprintf("O-%d", i), Title: "t", Assignee: a})
	}
	res, err := st.ImportProjectBundle(admin.ID, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Unassigned) != n/2 {
		t.Fatalf("%d unassigned, want %d", len(res.Unassigned), n/2)
	}
	for k, u := range res.Unassigned {
		i := 2 * (k + 1)
		if want := fmt.Sprintf("BIG-%d: u%d@gone.dev", i, i); u != want {
			t.Fatalf("unassigned[%d] = %q, want %q", k, u, want)
		}
	}
	for _, ident := range []string{"BIG-1", "BIG-999"} {
		if qaAssigneeOf(t, st, ident) != admin.ID {
			t.Errorf("%s not assigned to admin", ident)
		}
	}
}
