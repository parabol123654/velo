package db

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// QA for fix/timeline-order: comments, activities and an issue's links are
// listed in write order (rowid), not by created_at.

type qaTimeline struct {
	st    *Store
	admin *User
}

func newQATimeline(t *testing.T) *qaTimeline {
	t.Helper()
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	return &qaTimeline{st: st, admin: admin}
}

func (q *qaTimeline) issue(t *testing.T, title, desc string) *Issue {
	t.Helper()
	iss, err := q.st.CreateIssue(q.admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: title, Description: desc})
	if err != nil {
		t.Fatal(err)
	}
	return iss
}

// reverseClock rewrites created_at of every comment, activity and link so
// that the later a row was written, the earlier its timestamp: the worst
// case of a clock stepping back.
func reverseClock(t *testing.T, st *Store) {
	t.Helper()
	base := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, table := range []string{"comments", "activities", "issue_links"} {
		rows, err := st.db.Query(`SELECT rowid FROM ` + table + ` ORDER BY rowid`)
		if err != nil {
			t.Fatal(err)
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		rows.Close()
		for i, id := range ids {
			if _, err := st.db.Exec(`UPDATE `+table+` SET created_at = ? WHERE rowid = ?`, base.Add(-time.Duration(i)*time.Second), id); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// sameSecond sets every created_at to one value, as many writes within one
// second produce (timestamps are truncated to the second).
func sameSecond(t *testing.T, st *Store) {
	t.Helper()
	ts := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, table := range []string{"comments", "activities", "issue_links"} {
		if _, err := st.db.Exec(`UPDATE `+table+` SET created_at = ?`, ts); err != nil {
			t.Fatal(err)
		}
	}
}

func actKeys(t *testing.T, st *Store, issueID string) []string {
	t.Helper()
	acts, err := st.ListActivities(issueID)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(acts))
	for i, a := range acts {
		out[i] = a.ID + "|" + a.Action + "|" + a.Field + "|" + a.OldValue + "->" + a.NewValue
	}
	return out
}

func commentBodies(t *testing.T, st *Store, issueID string) []string {
	t.Helper()
	cs, err := st.ListComments(issueID)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Body
	}
	return out
}

func linkKeys(t *testing.T, st *Store, issueID string) []string {
	t.Helper()
	ls, err := st.issueLinks(issueID)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.Kind + " " + l.Issue.Identifier
	}
	return out
}

// Every kind of write that logs an activity, done back to back (well within
// a second): each step only appends to the list, and the list does not
// change when the timestamps tie or run backwards.
func TestQATimelineRapidActivitiesListInWriteOrder(t *testing.T) {
	q := newQATimeline(t)
	st := q.st
	a := q.issue(t, "A", "- [ ] schema\n- [ ] api")
	b := q.issue(t, "B", "")
	lbl, err := st.CreateLabel(a.ProjectID, "qa-order", "#ff0000")
	if err != nil {
		t.Fatal(err)
	}
	cyc, err := st.CreateCycle(a.ProjectID, "S1", "", "", "", "active")
	if err != nil {
		t.Fatal(err)
	}

	prev := actKeys(t, st, a.ID)
	if len(prev) != 1 || !strings.Contains(prev[0], "|created|") {
		t.Fatalf("first activity should be created: %v", prev)
	}
	str := func(s string) *string { return &s }
	steps := []struct {
		name string
		do   func() error
	}{
		{"title", func() error {
			_, err := st.UpdateIssue(q.admin.ID, a.Identifier, UpdateIssueInput{Title: str("A2")})
			return err
		}},
		{"priority", func() error {
			p := 4
			_, err := st.UpdateIssue(q.admin.ID, a.Identifier, UpdateIssueInput{Priority: &p})
			return err
		}},
		{"link", func() error { _, _, err := st.LinkIssues(q.admin.ID, a.Identifier, "blocks", b.Identifier); return err }},
		{"checklist", func() error { _, err := st.CheckItem(q.admin.ID, a.Identifier, "api", 0, "", true); return err }},
		{"claim", func() error { _, err := st.ClaimIssue(q.admin.ID, a.Identifier); return err }},
		{"labels", func() error {
			ids := []string{lbl.ID}
			_, err := st.UpdateIssue(q.admin.ID, a.Identifier, UpdateIssueInput{LabelIDs: &ids})
			return err
		}},
		{"cycle", func() error {
			_, err := st.UpdateIssue(q.admin.ID, a.Identifier, UpdateIssueInput{CycleID: str(cyc.ID)})
			return err
		}},
		{"unlink", func() error { _, _, err := st.UnlinkIssues(q.admin.ID, a.Identifier, b.Identifier); return err }},
		{"parent", func() error {
			_, err := st.UpdateIssue(q.admin.ID, a.Identifier, UpdateIssueInput{ParentID: str(b.Identifier)})
			return err
		}},
		{"description", func() error {
			_, err := st.UpdateIssue(q.admin.ID, a.Identifier, UpdateIssueInput{Description: str("new")})
			return err
		}},
		{"relink", func() error {
			_, _, err := st.LinkIssues(q.admin.ID, b.Identifier, "relates", a.Identifier)
			return err
		}},
		{"title again", func() error {
			_, err := st.UpdateIssue(q.admin.ID, a.Identifier, UpdateIssueInput{Title: str("A3")})
			return err
		}},
	}
	for _, s := range steps {
		if err := s.do(); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		cur := actKeys(t, st, a.ID)
		if len(cur) <= len(prev) || !slices.Equal(cur[:len(prev)], prev) {
			t.Fatalf("after %s the list is not the old list plus new rows:\nold %v\nnew %v", s.name, prev, cur)
		}
		prev = cur
	}
	last := prev[len(prev)-1]
	if !strings.Contains(last, "|title|A2->A3") {
		t.Fatalf("last activity should be the last title change: %s", last)
	}
	bActs := actKeys(t, st, b.ID)

	sameSecond(t, st)
	if got := actKeys(t, st, a.ID); !slices.Equal(got, prev) {
		t.Fatalf("same-second timestamps reorder activities:\nwant %v\ngot  %v", prev, got)
	}
	reverseClock(t, st)
	if got := actKeys(t, st, a.ID); !slices.Equal(got, prev) {
		t.Fatalf("backward timestamps reorder activities:\nwant %v\ngot  %v", prev, got)
	}
	if got := actKeys(t, st, b.ID); !slices.Equal(got, bActs) {
		t.Fatalf("backward timestamps reorder the other side's activities:\nwant %v\ngot  %v", bActs, got)
	}
}

// Comments: rapid adds, an edit keeps its place, a deleted newest comment's
// rowid is reused by the next one and that one is still last, deleting a
// middle comment leaves the rest in order.
func TestQATimelineCommentsEditDeleteRowidReuse(t *testing.T) {
	q := newQATimeline(t)
	st := q.st
	a := q.issue(t, "A", "")
	other := q.issue(t, "Other", "")

	var want []string
	var ids []string
	for i := range 20 {
		body := fmt.Sprintf("c%02d", i)
		cm, err := st.AddComment(q.admin.ID, a.Identifier, body)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, body)
		ids = append(ids, cm.ID)
		if i%5 == 0 { // interleave writes to another issue
			if _, err := st.AddComment(q.admin.ID, other.Identifier, "o"+body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if got := commentBodies(t, st, a.ID); !slices.Equal(got, want) {
		t.Fatalf("rapid comments out of order:\nwant %v\ngot  %v", want, got)
	}

	// Edit c05: keeps its place.
	if _, err := st.UpdateComment(q.admin, ids[5], "c05 edited"); err != nil {
		t.Fatal(err)
	}
	want[5] = "c05 edited"

	// Delete the newest comment of the whole table, then add one: SQLite
	// reuses that rowid (max+1), the new comment must still list last.
	var maxBefore int64
	if err := st.db.QueryRow(`SELECT MAX(rowid) FROM comments`).Scan(&maxBefore); err != nil {
		t.Fatal(err)
	}
	var lastRow int64
	if err := st.db.QueryRow(`SELECT rowid FROM comments WHERE id = ?`, ids[19]).Scan(&lastRow); err != nil {
		t.Fatal(err)
	}
	if lastRow != maxBefore {
		t.Fatalf("setup: c19 should be the newest row (%d vs %d)", lastRow, maxBefore)
	}
	if _, err := st.DeleteComment(q.admin, ids[19]); err != nil {
		t.Fatal(err)
	}
	want = want[:19]
	cm, err := st.AddComment(q.admin.ID, a.Identifier, "after delete")
	if err != nil {
		t.Fatal(err)
	}
	var newRow int64
	if err := st.db.QueryRow(`SELECT rowid FROM comments WHERE id = ?`, cm.ID).Scan(&newRow); err != nil {
		t.Fatal(err)
	}
	t.Logf("deleted rowid %d, new comment rowid %d", lastRow, newRow)
	want = append(want, "after delete")

	// Delete a middle one, then add again.
	if _, err := st.DeleteComment(q.admin, ids[10]); err != nil {
		t.Fatal(err)
	}
	want = slices.Delete(want, 10, 11)
	if _, err := st.AddComment(q.admin.ID, a.Identifier, "final"); err != nil {
		t.Fatal(err)
	}
	want = append(want, "final")

	if got := commentBodies(t, st, a.ID); !slices.Equal(got, want) {
		t.Fatalf("comments out of order after edit/delete:\nwant %v\ngot  %v", want, got)
	}
	reverseClock(t, st)
	if got := commentBodies(t, st, a.ID); !slices.Equal(got, want) {
		t.Fatalf("comments reordered by backward timestamps:\nwant %v\ngot  %v", want, got)
	}
	// created_at is still returned (as written), for display.
	cs, _ := st.ListComments(a.ID)
	if !cs[0].CreatedAt.After(cs[len(cs)-1].CreatedAt) {
		t.Fatalf("created_at should be returned as stored: first %v last %v", cs[0].CreatedAt, cs[len(cs)-1].CreatedAt)
	}
}

// Links seen from both sides (issue as source and as target) list in write
// order; an unlink and relink moves the link to the end.
func TestQATimelineLinksBothSidesWriteOrder(t *testing.T) {
	q := newQATimeline(t)
	st := q.st
	a := q.issue(t, "A", "")
	b := q.issue(t, "B", "")
	c := q.issue(t, "C", "")
	d := q.issue(t, "D", "")
	e := q.issue(t, "E", "")
	f := q.issue(t, "F", "")

	links := []struct{ from, kind, to string }{
		{e.Identifier, "duplicates", a.Identifier}, // A is target
		{a.Identifier, "blocks", b.Identifier},     // A is source
		{c.Identifier, "blocks", a.Identifier},     // A is target
		{a.Identifier, "relates", d.Identifier},    // A is source
		{a.Identifier, "blocked_by", f.Identifier}, // stored F blocks A: A is target
	}
	for _, l := range links {
		if _, _, err := st.LinkIssues(q.admin.ID, l.from, l.kind, l.to); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"duplicated_by " + e.Identifier,
		"blocks " + b.Identifier,
		"blocked_by " + c.Identifier,
		"relates " + d.Identifier,
		"blocked_by " + f.Identifier,
	}
	if got := linkKeys(t, st, a.ID); !slices.Equal(got, want) {
		t.Fatalf("links out of write order:\nwant %v\ngot  %v", want, got)
	}
	sameSecond(t, st)
	if got := linkKeys(t, st, a.ID); !slices.Equal(got, want) {
		t.Fatalf("same-second links reordered:\nwant %v\ngot  %v", want, got)
	}
	reverseClock(t, st)
	if got := linkKeys(t, st, a.ID); !slices.Equal(got, want) {
		t.Fatalf("backward-timestamp links reordered:\nwant %v\ngot  %v", want, got)
	}

	// Unlink B and link it again: now last.
	if _, _, err := st.UnlinkIssues(q.admin.ID, a.Identifier, b.Identifier); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.LinkIssues(q.admin.ID, b.Identifier, "relates", a.Identifier); err != nil {
		t.Fatal(err)
	}
	want = append(slices.Delete(want, 1, 2), "relates "+b.Identifier)
	if got := linkKeys(t, st, a.ID); !slices.Equal(got, want) {
		t.Fatalf("relinked issue should list last:\nwant %v\ngot  %v", want, got)
	}
	// GetIssue (single-issue read) carries the same order.
	iss, err := st.GetIssue(a.Identifier)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range iss.Links {
		got = append(got, l.Kind+" "+l.Issue.Identifier)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("GetIssue links differ:\nwant %v\ngot  %v", want, got)
	}
}

// Concurrent writers on one issue: every list has no duplicates, holds
// every write, keeps each writer's own sequence, and the title activities
// form a chain (each old value is the previous new value), which only holds
// when the list is in the order the writes were serialized.
func TestQATimelineConcurrentWritersConsistentOrder(t *testing.T) {
	q := newQATimeline(t)
	st := q.st
	a := q.issue(t, "start", "")
	const writers, each = 8, 15

	var wg sync.WaitGroup
	errs := make(chan error, writers*each*2)
	for g := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				title := fmt.Sprintf("g%d-%02d", g, i)
				if _, err := st.UpdateIssue(q.admin.ID, a.Identifier, UpdateIssueInput{Title: &title}); err != nil {
					errs <- err
				}
				if _, err := st.AddComment(q.admin.ID, a.Identifier, title); err != nil {
					errs <- err
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	bodies := commentBodies(t, st, a.ID)
	if len(bodies) != writers*each {
		t.Fatalf("want %d comments, got %d", writers*each, len(bodies))
	}
	checkPerWriter := func(kind string, vals []string) {
		t.Helper()
		seen := map[string]bool{}
		lastIdx := map[string]int{}
		for _, v := range vals {
			if seen[v] {
				t.Fatalf("%s: duplicate %q", kind, v)
			}
			seen[v] = true
			var g, i int
			if _, err := fmt.Sscanf(v, "g%d-%d", &g, &i); err != nil {
				t.Fatalf("%s: bad value %q", kind, v)
			}
			key := fmt.Sprint(g)
			if prev, ok := lastIdx[key]; ok && i <= prev {
				t.Fatalf("%s: writer %d's %d listed after its %d", kind, g, i, prev)
			}
			lastIdx[key] = i
		}
	}
	checkPerWriter("comments", bodies)

	acts, err := st.ListActivities(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if acts[0].Action != "created" {
		t.Fatalf("first activity: %+v", acts[0])
	}
	var titles []string
	prevTitle := "start"
	for _, ac := range acts[1:] {
		if ac.Field != "title" {
			t.Fatalf("unexpected activity %+v", ac)
		}
		if ac.OldValue != prevTitle {
			t.Fatalf("title chain broken: %q -> %q after %q", ac.OldValue, ac.NewValue, prevTitle)
		}
		prevTitle = ac.NewValue
		titles = append(titles, ac.NewValue)
	}
	if len(titles) != writers*each {
		t.Fatalf("want %d title activities, got %d", writers*each, len(titles))
	}
	checkPerWriter("activities", titles)
	got, _ := st.GetIssue(a.Identifier)
	if got.Title != prevTitle {
		t.Fatalf("last listed title %q is not the issue's title %q", prevTitle, got.Title)
	}

	// The same holds when the clock went backwards for all of it.
	reverseClock(t, st)
	if again := commentBodies(t, st, a.ID); !slices.Equal(again, bodies) {
		t.Fatal("comment order changed with timestamps")
	}
}

// Batch import: comments sent out of date order list in the order sent, keep
// their original created_at, and a rerun adding an older-dated comment (and
// a Velo comment written in between) lists it last.
func TestQATimelineBatchImportCommentsInSentOrder(t *testing.T) {
	q := newQATimeline(t)
	st := q.st
	d := func(y, m int) time.Time { return time.Date(y, time.Month(m), 1, 12, 0, 0, 0, time.UTC) }
	batch := &ImportBatch{Source: "github", Issues: []ImportIssue{{
		ExternalID: "o/r#1", Title: "imported", CreatedAt: d(2024, 1),
		Comments: []ImportComment{
			{ExternalID: "c3", Body: "march", CreatedAt: d(2024, 3)},
			{ExternalID: "c1", Body: "january", CreatedAt: d(2024, 1)},
			{ExternalID: "c2", Body: "february", CreatedAt: d(2024, 2)},
			{ExternalID: "cz", Body: "undated"},
		},
	}}}
	res, err := st.ImportIssues(q.admin.ID, "DEV", batch, false)
	if err != nil {
		t.Fatal(err)
	}
	ident := res.Issues[0].Identifier
	iss, _ := st.GetIssue(ident)

	cs, err := st.ListComments(iss.ID)
	if err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, c := range cs {
		bodies = append(bodies, c.Body)
	}
	if want := []string{"march", "january", "february", "undated"}; !slices.Equal(bodies, want) {
		t.Fatalf("imported comments not in sent order:\nwant %v\ngot  %v", want, bodies)
	}
	for i, wantT := range []time.Time{d(2024, 3), d(2024, 1), d(2024, 2)} {
		if !cs[i].CreatedAt.Equal(wantT) {
			t.Fatalf("comment %d lost its created_at: %v", i, cs[i].CreatedAt)
		}
	}

	// A comment written in Velo, then a rerun with an older comment.
	if _, err := st.AddComment(q.admin.ID, ident, "velo comment"); err != nil {
		t.Fatal(err)
	}
	batch.Issues[0].Comments = append(batch.Issues[0].Comments,
		ImportComment{ExternalID: "c0", Body: "december 2023", CreatedAt: d(2023, 12)})
	res, err = st.ImportIssues(q.admin.ID, "DEV", batch, false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Comments != 1 || res.Skipped != 1 {
		t.Fatalf("rerun: %+v", res)
	}
	want := []string{"march", "january", "february", "undated", "velo comment", "december 2023"}
	if got := commentBodies(t, st, iss.ID); !slices.Equal(got, want) {
		t.Fatalf("rerun comment order:\nwant %v\ngot  %v", want, got)
	}
	acts, _ := st.ListActivities(iss.ID)
	if len(acts) == 0 || acts[0].Action != "created" {
		t.Fatalf("imported created activity: %+v", acts)
	}
}

// Batch import with links: an issue's links list in the order the batch
// made them, even though imported issues carry old created_at.
func TestQATimelineBatchImportLinksAndActivities(t *testing.T) {
	q := newQATimeline(t)
	st := q.st
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	batch := &ImportBatch{Source: "jira", Issues: []ImportIssue{
		{ExternalID: "P-1", Title: "one", CreatedAt: old},
		{ExternalID: "P-2", Title: "two", CreatedAt: old.Add(time.Hour)},
		{ExternalID: "P-3", Title: "three", CreatedAt: old.Add(-time.Hour)},
		{ExternalID: "P-4", Title: "four", CreatedAt: old},
	}, Links: []ImportLink{
		{Source: "P-1", Kind: "relates", Target: "P-4"},
		{Source: "P-3", Kind: "blocks", Target: "P-1"},
		{Source: "P-1", Kind: "blocks", Target: "P-2"},
	}}
	res, err := st.ImportIssues(q.admin.ID, "DEV", batch, false)
	if err != nil {
		t.Fatal(err)
	}
	idents := map[string]string{}
	for _, it := range res.Issues {
		idents[it.ExternalID] = it.Identifier
	}
	one, _ := st.GetIssue(idents["P-1"])
	want := []string{"relates " + idents["P-4"], "blocked_by " + idents["P-3"], "blocks " + idents["P-2"]}
	if got := linkKeys(t, st, one.ID); !slices.Equal(got, want) {
		t.Fatalf("imported links:\nwant %v\ngot  %v", want, got)
	}
	acts := actKeys(t, st, one.ID)
	if len(acts) != 4 || !strings.Contains(acts[0], "|created|") ||
		!strings.Contains(acts[1], "relates "+idents["P-4"]) ||
		!strings.Contains(acts[2], "blocked_by "+idents["P-3"]) ||
		!strings.Contains(acts[3], "blocks "+idents["P-2"]) {
		t.Fatalf("imported activities: %v", acts)
	}
}

// JSON export then import keeps each issue's comment order, even when the
// stored timestamps run backwards.
func TestQATimelineJSONRoundTripKeepsCommentOrder(t *testing.T) {
	q := newQATimeline(t)
	st := q.st
	a := q.issue(t, "A", "")
	b := q.issue(t, "B", "")
	var want []string
	for i := range 12 {
		body := fmt.Sprintf("a%02d", i)
		if _, err := st.AddComment(q.admin.ID, a.Identifier, body); err != nil {
			t.Fatal(err)
		}
		want = append(want, body)
		if _, err := st.AddComment(q.admin.ID, b.Identifier, "b"+body); err != nil {
			t.Fatal(err)
		}
	}
	reverseClock(t, st)

	bundle, err := st.ExportProjectJSON("DEV")
	if err != nil {
		t.Fatal(err)
	}
	for _, ei := range bundle.Issues {
		if ei.Title != "A" {
			continue
		}
		var got []string
		for _, c := range ei.Comments {
			got = append(got, c.Body)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("export comment order:\nwant %v\ngot  %v", want, got)
		}
	}
	bundle.Project.Key = "CPY"
	bundle.Project.Name = "Copy"
	proj, err := st.ImportProjectJSON(q.admin.ID, bundle)
	if err != nil {
		t.Fatal(err)
	}
	issues, err := st.ListIssues(IssueFilter{ProjectRef: proj.Key})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range issues {
		if it.Title != "A" {
			continue
		}
		found = true
		if got := commentBodies(t, st, it.ID); !slices.Equal(got, want) {
			t.Fatalf("imported comment order:\nwant %v\ngot  %v", want, got)
		}
	}
	if !found {
		t.Fatal("imported issue A not found")
	}
}

// velo backup (VACUUM INTO) after deletes (rowid gaps) and backward clocks:
// the copy lists the same order, and a write made in the copy lists last.
func TestQATimelineBackupWithGapsKeepsOrder(t *testing.T) {
	q := newQATimeline(t)
	st := q.st
	a := q.issue(t, "A", "")
	b := q.issue(t, "B", "")
	var ids []string
	for i := range 30 {
		cm, err := st.AddComment(q.admin.ID, a.Identifier, fmt.Sprintf("c%02d", i))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, cm.ID)
		p := i % 5
		if _, err := st.UpdateIssue(q.admin.ID, a.Identifier, UpdateIssueInput{Priority: &p}); err != nil && !strings.Contains(err.Error(), "nothing") {
			t.Fatal(err)
		}
	}
	for i := 0; i < 30; i += 3 {
		if _, err := st.DeleteComment(q.admin, ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := st.LinkIssues(q.admin.ID, b.Identifier, "blocks", a.Identifier); err != nil {
		t.Fatal(err)
	}
	reverseClock(t, st)
	wantC := commentBodies(t, st, a.ID)
	wantA := actKeys(t, st, a.ID)

	path := filepath.Join(t.TempDir(), "copy.db")
	if err := st.BackupTo(path); err != nil {
		t.Fatal(err)
	}
	cp, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer cp.Close()
	if got := commentBodies(t, cp, a.ID); !slices.Equal(got, wantC) {
		t.Fatalf("backup comment order:\nwant %v\ngot  %v", wantC, got)
	}
	if got := actKeys(t, cp, a.ID); !slices.Equal(got, wantA) {
		t.Fatalf("backup activity order:\nwant %v\ngot  %v", wantA, got)
	}
	if _, err := cp.AddComment(q.admin.ID, a.Identifier, "in copy"); err != nil {
		t.Fatal(err)
	}
	got := commentBodies(t, cp, a.ID)
	if got[len(got)-1] != "in copy" {
		t.Fatalf("new comment in the copy is not last: %v", got)
	}
}
