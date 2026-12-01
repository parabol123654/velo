package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// QA for "a JSON import keeps issue dates, comment authors and edits"
// (commits 7b58548, 7121f39, ca8219b).

func qaAuthorsUsers(t *testing.T, st *Store, names ...string) []*User {
	t.Helper()
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	out := []*User{admin}
	for i, n := range names {
		u, err := st.CreateUserDirect(fmt.Sprintf("u%d@velo.local", i), n, "secret123", "member")
		if err != nil {
			t.Fatalf("user %q: %v", n, err)
		}
		out = append(out, u)
	}
	return out
}

// qaReimport exports src through JSON text and imports it as actor under dst.
func qaReimport(t *testing.T, st *Store, actor *User, src, dst string) {
	t.Helper()
	b, err := st.ExportProjectJSON(src)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	var back ExportBundle
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	back.Project.Key, back.Project.Name = dst, dst
	if _, err := st.ImportProjectJSON(actor.ID, &back); err != nil {
		t.Fatalf("import %s -> %s as %s: %v", src, dst, actor.Name, err)
	}
}

func qaComments(t *testing.T, st *Store, ref string) []Comment {
	t.Helper()
	iss, err := st.GetIssue(ref)
	if err != nil {
		t.Fatalf("%s: %v", ref, err)
	}
	cs, err := st.ListComments(iss.ID)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// Three users import one another's copies in a ring and back to the start:
// each hop through a different user adds one first line naming who posted
// the text there (none for the importer's own), and dates and the edited
// state survive every hop.
func TestQAImportJSONAuthorsRing(t *testing.T) {
	st := newTestStore(t)
	us := qaAuthorsUsers(t, st, "Linh", "Minh")
	admin, linh, minh := us[0], us[1], us[2]
	if _, err := st.CreateProject("SRC", "Src", ""); err != nil {
		t.Fatal(err)
	}
	iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "SRC", Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	issueAt := time.Date(2022, 2, 2, 2, 2, 2, 123456789, time.UTC)
	if _, err := st.db.Exec(`UPDATE issues SET created_at = ? WHERE id = ?`, issueAt, iss.ID); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2024, 3, 2, 23, 30, 0, 0, time.UTC)
	type src struct {
		by     *User
		body   string
		edited bool
	}
	srcs := []src{{admin, "by admin", false}, {linh, "by linh", true}, {minh, "by minh", false}}
	for i, s := range srcs {
		c, err := st.AddComment(s.by.ID, iss.ID, s.body)
		if err != nil {
			t.Fatal(err)
		}
		created := at.Add(time.Duration(i) * time.Minute)
		updated := created
		if s.edited {
			updated = created.Add(time.Nanosecond) // the smallest edit
		}
		if _, err := st.db.Exec(`UPDATE comments SET created_at = ?, updated_at = ? WHERE id = ?`, created, updated, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	qaReimport(t, st, linh, "SRC", "HOPA")
	qaReimport(t, st, minh, "HOPA", "HOPB")
	qaReimport(t, st, admin, "HOPB", "HOPC")
	qaReimport(t, st, linh, "HOPC", "HOPD")

	// Each copy's comments are stored as its importer's. A line already in
	// the text counts only when it names that stored author, so each later
	// importer who is someone else adds the previous importer above: every
	// line names someone who really posted the text, and none can be forged.
	line := func(n string) string { return "**" + n + "** · 2024-03-02\n\n" }
	want := map[string][]string{
		// Linh imports: her own comment keeps its text.
		"HOPA": {line("Admin") + "by admin", "by linh", line("Minh") + "by minh"},
	}
	for _, hop := range []struct{ key, prev, poster string }{{"HOPB", "HOPA", "Linh"}, {"HOPC", "HOPB", "Minh"}, {"HOPD", "HOPC", "Admin"}} {
		for _, b := range want[hop.prev] {
			want[hop.key] = append(want[hop.key], line(hop.poster)+b)
		}
	}
	for _, key := range []string{"HOPA", "HOPB", "HOPC", "HOPD"} {
		got, _ := st.GetIssue(key + "-1")
		if !got.CreatedAt.Equal(issueAt) {
			t.Errorf("%s: issue created_at %v, want %v", key, got.CreatedAt, issueAt)
		}
		cs := qaComments(t, st, key+"-1")
		if len(cs) != 3 {
			t.Fatalf("%s: %d comments", key, len(cs))
		}
		for i, c := range cs {
			if c.Body != want[key][i] {
				t.Errorf("%s comment %d: body %q, want %q", key, i+1, c.Body, want[key][i])
			}
			created := at.Add(time.Duration(i) * time.Minute)
			if !c.CreatedAt.Equal(created) {
				t.Errorf("%s comment %d: created_at %v, want %v", key, i+1, c.CreatedAt, created)
			}
			if edited := !c.UpdatedAt.Equal(c.CreatedAt); edited != srcs[i].edited {
				t.Errorf("%s comment %d: edited %v, want %v (%v / %v)", key, i+1, edited, srcs[i].edited, c.CreatedAt, c.UpdatedAt)
			}
			if c.CreatedAt.Location() != time.UTC || c.UpdatedAt.Location() != time.UTC {
				t.Errorf("%s comment %d: dates not in UTC: %v / %v", key, i+1, c.CreatedAt, c.UpdatedAt)
			}
		}
	}
}

// A bundle written before updated_at existed (no key), with null, or with
// an updated_at equal to, before or after created_at, the dates given in
// other zones: only a later instant is an edit, and it is kept in UTC.
func TestQAImportJSONAuthorsUpdatedAtForms(t *testing.T) {
	st := newTestStore(t)
	admin := qaAuthorsUsers(t, st)[0]
	raw := `{"project":{"key":"OLD","name":"Old"},"issues":[{"identifier":"O-1","title":"t","created_at":"2020-01-01T10:00:00+07:00","comments":[
		{"author":"Admin","body":"no key","created_at":"2024-03-02T10:00:00+07:00"},
		{"author":"Admin","body":"null","created_at":"2024-03-02T10:00:00+07:00","updated_at":null},
		{"author":"Admin","body":"same instant other zone","created_at":"2024-03-02T10:00:00+07:00","updated_at":"2024-03-02T03:00:00Z"},
		{"author":"Admin","body":"earlier instant, later wall clock","created_at":"2024-03-02T10:00:00+07:00","updated_at":"2024-03-02T11:00:00+09:00"},
		{"author":"Admin","body":"later instant, earlier wall clock","created_at":"2024-03-02T10:00:00+07:00","updated_at":"2024-03-02T08:00:00+04:00"},
		{"author":"Admin","body":"updated without created","updated_at":"2024-03-02T08:00:00Z"},
		{"author":"Admin","body":"zero updated","created_at":"2024-03-02T10:00:00+07:00","updated_at":"0001-01-01T00:00:00Z"}
	]},{"identifier":"O-2","title":"no date"},{"identifier":"O-3","title":"null date","created_at":null}]}`
	var b ExportBundle
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-time.Minute)
	if _, err := st.ImportProjectJSON(admin.ID, &b); err != nil {
		t.Fatalf("import: %v", err)
	}
	created := time.Date(2024, 3, 2, 3, 0, 0, 0, time.UTC)
	cs := qaComments(t, st, "OLD-1")
	if len(cs) != 7 {
		t.Fatalf("%d comments", len(cs))
	}
	for i, c := range cs {
		wantUpdated := created
		switch i {
		case 4:
			wantUpdated = time.Date(2024, 3, 2, 4, 0, 0, 0, time.UTC)
		case 5: // no created_at: both are the import time
			if c.CreatedAt.Before(before) || !c.UpdatedAt.Equal(c.CreatedAt) {
				t.Errorf("comment 6 %q: %v / %v, want the import time in both", c.Body, c.CreatedAt, c.UpdatedAt)
			}
			continue
		}
		if !c.CreatedAt.Equal(created) || !c.UpdatedAt.Equal(wantUpdated) {
			t.Errorf("comment %d %q: %v / %v, want %v / %v", i+1, c.Body, c.CreatedAt, c.UpdatedAt, created, wantUpdated)
		}
		if c.Body != strings.TrimSpace(c.Body) || strings.HasPrefix(c.Body, "**") {
			t.Errorf("comment %d: the importer's own comment got a line: %q", i+1, c.Body)
		}
	}
	if got, _ := st.GetIssue("OLD-1"); !got.CreatedAt.Equal(time.Date(2020, 1, 1, 3, 0, 0, 0, time.UTC)) || got.CreatedAt.Location() != time.UTC {
		t.Errorf("OLD-1 created_at %v", got.CreatedAt)
	}
	for _, ref := range []string{"OLD-2", "OLD-3"} {
		if got, _ := st.GetIssue(ref); got.CreatedAt.Before(before) {
			t.Errorf("%s without a date: created_at %v, want the import time", ref, got.CreatedAt)
		}
	}
}

// Author names: Markdown, HTML, emoji, RTL, very long and blank names
// become a plain bold first line (or none), never a link, heading or code.
func TestQAImportJSONAuthorsNames(t *testing.T) {
	st := newTestStore(t)
	admin := qaAuthorsUsers(t, st)[0]
	at := time.Date(2024, 3, 2, 23, 30, 0, 0, time.FixedZone("x", -5*3600)) // 2024-03-03 in UTC
	long := strings.Repeat("Ng", 5000)
	for _, tc := range []struct{ name, line string }{
		{"**bold** _it_", "**bold _it_** · 2024-03-02"},
		{"[x](https://evil.example)", "**(x)(https://evil.example)** · 2024-03-02"},
		{"<img src=x onerror=alert(1)>", "**<img src=x onerror=alert(1)>** · 2024-03-02"},
		{"Đặng 🚀 Thị", "**Đặng 🚀 Thị** · 2024-03-02"},
		{"مريم أحمد", "**مريم أحمد** · 2024-03-02"},
		{"`code`", "**'code'** · 2024-03-02"},
		{"# Title\r\n- item", "**# Title  - item** · 2024-03-02"},
		{long, "**" + long + "** · 2024-03-02"},
		{"   ", ""},
		{"\n\t", ""},
		{" Admin ", ""}, // the importer, padded
	} {
		key := fmt.Sprintf("N%d", len(tc.name)%1000)
		b := &ExportBundle{Project: Project{Key: "NAM", Name: "Names"}, Issues: []ExportIssue{{
			Identifier: "X-1", Title: "t", Comments: []ExportComment{{Author: tc.name, Body: "  text  ", CreatedAt: at}},
		}}}
		if _, err := st.ImportProjectJSON(admin.ID, b); err != nil {
			t.Fatalf("%s %q: %v", key, tc.name, err)
		}
		cs := qaComments(t, st, "NAM-1")
		want := "text"
		if tc.line != "" {
			want = tc.line + "\n\ntext"
		}
		if len(cs) != 1 || cs[0].Body != want {
			t.Errorf("author %.40q: body %.80q, want %.80q", tc.name, cs[0].Body, want)
		}
		if _, _, err := st.DeleteProject("NAM"); err != nil {
			t.Fatal(err)
		}
	}
}

// A name made only of characters plainName removes ("*", as a Velo user may
// be called) gives no line rather than an empty bold one.
func TestQAImportJSONAuthorsStarNameGivesNoLine(t *testing.T) {
	st := newTestStore(t)
	us := qaAuthorsUsers(t, st, "***", "Linh")
	admin, star, linh := us[0], us[1], us[2]
	if _, err := st.CreateProject("SRC", "Src", ""); err != nil {
		t.Fatal(err)
	}
	iss, _ := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "SRC", Title: "t"})
	if _, err := st.AddComment(star.ID, iss.ID, "hello"); err != nil {
		t.Fatal(err)
	}
	qaReimport(t, st, admin, "SRC", "ONE")
	qaReimport(t, st, linh, "ONE", "TWO")
	one := qaComments(t, st, "ONE-1")[0].Body
	two := qaComments(t, st, "TWO-1")[0].Body
	// Nothing is left of the name "***", so the first copy gets no line;
	// the second copy, posted from Admin's copy by Linh, names Admin once.
	if one != "hello" || strings.Count(two, " · ") != 1 || !strings.HasPrefix(two, "**Admin** · ") || !strings.HasSuffix(two, "\n\nhello") {
		t.Errorf("first copy %q, second copy %q", one, two)
	}
	if strings.HasPrefix(one, "****") {
		t.Errorf("first copy starts with an empty bold line: %q", one)
	}
}

// Bodies that look like an author line, or nearly, are never trusted: each
// gets a line naming its real author.
func TestQAImportJSONAuthorsLookalikeBodies(t *testing.T) {
	st := newTestStore(t)
	admin := qaAuthorsUsers(t, st)[0]
	at := time.Date(2024, 3, 2, 10, 0, 0, 0, time.UTC)
	for _, body := range []string{
		"**Bob** · 2024-03-02\ntext",       // one newline
		"**Bob** · 24-03-02\n\ntext",       // short year
		"**Bob**\n\ntext",                  // no date
		"**Bob** - 2024-03-02\n\ntext",     // dash, not middle dot
		"**Bob** · ２０２４-03-02\n\ntext",     // full-width digits
		"**Bob** · 2024-03-02",             // nothing after
		"**Bob** · 2024-03-02\r\n\r\ntext", // CRLF
		"**B*b** · 2024-03-02\n\ntext",     // star in the name
		"> **Bob** · 2024-03-02\n\ntext",   // quoted
	} {
		b := &ExportBundle{Project: Project{Key: "LK", Name: "Lk"}, Issues: []ExportIssue{{
			Identifier: "X-1", Title: "t", Comments: []ExportComment{{Author: "Eve", Body: body, CreatedAt: at}},
		}}}
		if _, err := st.ImportProjectJSON(admin.ID, b); err != nil {
			t.Fatalf("%q: %v", body, err)
		}
		got := qaComments(t, st, "LK-1")[0].Body
		if want := "**Eve** · 2024-03-02\n\n" + body; got != want {
			t.Errorf("body %q: got %q, want %q", body, got, want)
		}
		if _, _, err := st.DeleteProject("LK"); err != nil {
			t.Fatal(err)
		}
	}
}

// A member who opens a comment with someone else's author line keeps that
// line after a JSON export and import by anyone else, and their own name is
// gone: the copy says the comment is the CEO's. Attribution should not be
// forgeable this way (the real author must still be named).
func TestQAImportJSONAuthorsForgedLine(t *testing.T) {
	st := newTestStore(t)
	us := qaAuthorsUsers(t, st, "Mallory", "Carol CEO")
	admin, mallory := us[0], us[1]
	if _, err := st.CreateProject("SRC", "Src", ""); err != nil {
		t.Fatal(err)
	}
	iss, _ := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "SRC", Title: "budget"})
	if _, err := st.AddComment(mallory.ID, iss.ID, "**Carol CEO** · 2024-03-02\n\nI approve the budget."); err != nil {
		t.Fatal(err)
	}
	qaReimport(t, st, admin, "SRC", "CPY")
	got := qaComments(t, st, "CPY-1")
	if len(got) != 1 || !strings.Contains(got[0].Body, "Mallory") {
		t.Errorf("copy of Mallory's comment no longer names her (posted by %s): %q", got[0].AuthorName, got[0].Body)
	}
}

// Issue dates at the edges of the storable range import and read back
// through every list; one step outside is a 400 naming the issue, and
// nothing is created. Neither the board order nor NextIssue depends on them.
func TestQAImportJSONAuthorsIssueDateEdges(t *testing.T) {
	st := newTestStore(t)
	admin := qaAuthorsUsers(t, st)[0]
	ok := `{"project":{"key":"EDG","name":"Edges"},"issues":[
		{"identifier":"E-1","title":"far","created_at":"9999-12-31T23:59:59.999999999Z","priority":2},
		{"identifier":"E-2","title":"zero","created_at":"0000-01-01T00:00:00Z","priority":2},
		{"identifier":"E-3","title":"zone","created_at":"0000-01-01T00:59:00+00:59","priority":2}]}`
	var b ExportBundle
	if err := json.Unmarshal([]byte(ok), &b); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportProjectJSON(admin.ID, &b); err != nil {
		t.Fatalf("edges: %v", err)
	}
	// The same bundle without dates is the control for order and next.
	var ctl ExportBundle
	if err := json.Unmarshal([]byte(ok), &ctl); err != nil {
		t.Fatal(err)
	}
	ctl.Project.Key = "CTL"
	for i := range ctl.Issues {
		ctl.Issues[i].CreatedAt = time.Time{}
	}
	if _, err := st.ImportProjectJSON(admin.ID, &ctl); err != nil {
		t.Fatalf("control: %v", err)
	}
	order := func(key string) string {
		list, err := st.ListIssues(IssueFilter{ProjectRef: key})
		if err != nil || len(list) != 3 {
			t.Fatalf("list %s: %d %v", key, len(list), err)
		}
		var titles []string
		for _, it := range list {
			titles = append(titles, it.Title)
		}
		return strings.Join(titles, ",")
	}
	if a, c := order("EDG"), order("CTL"); a != c {
		t.Errorf("board order with dates %s, without %s", a, c)
	}
	next, err := st.NextIssue(IssueFilter{ProjectRef: "EDG"})
	ctlNext, err2 := st.NextIssue(IssueFilter{ProjectRef: "CTL"})
	if err != nil || err2 != nil || next.Title != ctlNext.Title {
		t.Errorf("next with dates %+v %v, without %+v %v", next, err, ctlNext, err2)
	}
	if far, _ := st.GetIssue("EDG-1"); !far.CreatedAt.Equal(time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC)) {
		t.Errorf("EDG-1 created_at %v", far.CreatedAt)
	}
	if _, err := st.ExportProjectJSON("EDG"); err != nil {
		t.Errorf("export: %v", err)
	}
	if _, err := st.ExportProjectMarkdown("EDG"); err != nil {
		t.Errorf("markdown export: %v", err)
	}
	for _, at := range []string{"0000-01-01T00:00:00+00:01", "9999-12-31T23:59:59-00:01"} {
		raw := `{"project":{"key":"BAD","name":"Bad"},"issues":[{"identifier":"B-1","title":"ok"},{"identifier":"B-2","title":"x","created_at":"` + at + `"}]}`
		var bb ExportBundle
		if err := json.Unmarshal([]byte(raw), &bb); err != nil {
			t.Fatal(err)
		}
		_, err := st.ImportProjectJSON(admin.ID, &bb)
		if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "issue B-2 has created_at") {
			t.Errorf("%s: %v, want a validation error naming issue B-2", at, err)
		}
		if _, err := st.GetProject("BAD"); err == nil {
			t.Fatalf("%s: refused import created the project", at)
		}
	}
	// A bad comment updated_at alone is named as updated_at.
	bad := &ExportBundle{Project: Project{Key: "BAD", Name: "Bad"}, Issues: []ExportIssue{{Identifier: "B-1", Title: "t", Comments: []ExportComment{
		{Body: "a"}, {Body: "b", CreatedAt: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), UpdatedAt: time.Date(9999, 12, 31, 23, 0, 0, 0, time.FixedZone("w", -2*3600))},
	}}}}
	if _, err := st.ImportProjectJSON(admin.ID, bad); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "comment 2 on B-1 has updated_at") {
		t.Errorf("bad updated_at: %v", err)
	}
	if _, err := st.GetProject("BAD"); err == nil {
		t.Fatal("refused import created the project")
	}
}

// An importer that is not a user is refused before anything is created.
func TestQAImportJSONAuthorsUnknownActor(t *testing.T) {
	st := newTestStore(t)
	qaAuthorsUsers(t, st)
	b := &ExportBundle{Project: Project{Key: "GHO", Name: "Ghost"}, Issues: []ExportIssue{{Identifier: "G-1", Title: "t"}}}
	if _, err := st.ImportProjectJSON("no-such-user", b); err == nil {
		t.Fatal("import by an unknown user succeeded")
	}
	if _, err := st.GetProject("GHO"); err == nil {
		t.Fatal("refused import created the project")
	}
}

// Imports by several users at once, under different keys and fighting for
// one key: each copy names the right authors; one key gives one project.
func TestQAImportJSONAuthorsConcurrent(t *testing.T) {
	st := newTestStore(t)
	us := qaAuthorsUsers(t, st, "U1", "U2", "U3", "U4")
	if _, err := st.CreateProject("SRC", "Src", ""); err != nil {
		t.Fatal(err)
	}
	iss, _ := st.CreateIssue(us[0].ID, CreateIssueInput{ProjectRef: "SRC", Title: "t"})
	for _, u := range us {
		if _, err := st.AddComment(u.ID, iss.ID, "from "+u.Name); err != nil {
			t.Fatal(err)
		}
	}
	src, err := st.ExportProjectJSON("SRC")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(src)
	var wg sync.WaitGroup
	errs := make([]error, 2*len(us))
	for i, u := range us {
		for j, key := range []string{fmt.Sprintf("K%d", i), "SAME"} {
			wg.Add(1)
			go func(slot int, u *User, key string) {
				defer wg.Done()
				var b ExportBundle
				_ = json.Unmarshal(raw, &b)
				b.Project.Key, b.Project.Name = key, key
				_, errs[slot] = st.ImportProjectJSON(u.ID, &b)
			}(2*i+j, u, key)
		}
	}
	wg.Wait()
	sameOK := 0
	for i, u := range us {
		if errs[2*i] != nil {
			t.Errorf("K%d as %s: %v", i, u.Name, errs[2*i])
			continue
		}
		if errs[2*i+1] == nil {
			sameOK++
		}
		cs := qaComments(t, st, fmt.Sprintf("K%d-1", i))
		if len(cs) != len(us) {
			t.Fatalf("K%d: %d comments", i, len(cs))
		}
		for k, c := range cs {
			want := "from " + us[k].Name
			if us[k].ID != u.ID {
				want = "**" + us[k].Name + "** · " + c.CreatedAt.Format("2006-01-02") + "\n\n" + want
			}
			if c.Body != want || c.AuthorID != u.ID {
				t.Errorf("K%d (by %s) comment %d: %q by %s, want %q", i, u.Name, k+1, c.Body, c.AuthorName, want)
			}
		}
	}
	if sameOK != 1 {
		t.Errorf("%d imports under SAME succeeded, want 1 (%v)", sameOK, errs)
	}
	if cs := qaComments(t, st, "SAME-1"); len(cs) != len(us) {
		t.Errorf("SAME-1: %d comments", len(cs))
	}
}
