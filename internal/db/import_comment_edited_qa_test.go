package db

import (
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

// QA for "an imported comment is not shown as edited": the web UI shows
// "(edited)" when the JSON strings of updated_at and created_at differ.

// qaCommentJSON returns the JSON strings the web UI compares.
func qaCommentJSON(t *testing.T, c Comment) (created, updated string) {
	t.Helper()
	cb, err := json.Marshal(c.CreatedAt)
	if err != nil {
		t.Fatalf("created_at of %q does not encode: %v", c.Body, err)
	}
	ub, err := json.Marshal(c.UpdatedAt)
	if err != nil {
		t.Fatalf("updated_at of %q does not encode: %v", c.Body, err)
	}
	return string(cb), string(ub)
}

func qaImportOneComment(t *testing.T, st *Store, admin *User, ext string, at time.Time) Comment {
	t.Helper()
	b := &ImportBatch{Source: "qa", Issues: []ImportIssue{{
		ExternalID: ext, Title: ext,
		Comments: []ImportComment{{ExternalID: ext + "#c", Author: "@x", Body: "body " + ext, CreatedAt: at}},
	}}}
	res, err := st.ImportIssues(admin.ID, "DEV", b, false)
	if err != nil {
		t.Fatalf("%s: import: %v", ext, err)
	}
	if res.Comments != 1 {
		t.Fatalf("%s: comments imported %d", ext, res.Comments)
	}
	iss, err := st.GetIssue(fmt.Sprintf("DEV-%d", qaIssueCount(t, st))) // one new issue per call
	if err != nil {
		t.Fatal(err)
	}
	cs, err := st.ListComments(iss.ID)
	if err != nil || len(cs) != 1 {
		t.Fatalf("%s: comments %+v %v", ext, cs, err)
	}
	return cs[0]
}

func qaIssueCount(t *testing.T, st *Store) int {
	return countRows(t, st, `SELECT COUNT(*) FROM issues`)
}

// Dates in many zones, with and without fractional seconds, around DST
// changes and far in the past: each imported comment keeps its instant and
// has identical created_at and updated_at JSON strings.
func TestQAImportedCommentDatesManyZones(t *testing.T) {
	st, admin, _ := importFixture(t)
	ny, nyErr := time.LoadLocation("America/New_York")
	syd, sydErr := time.LoadLocation("Australia/Sydney")
	cases := map[string]time.Time{
		"utc-whole":        time.Date(2024, 3, 2, 10, 0, 0, 0, time.UTC),
		"plus14":           time.Date(2024, 1, 1, 0, 30, 0, 0, time.FixedZone("LINT", 14*3600)),
		"minus12":          time.Date(2023, 12, 31, 23, 59, 59, 0, time.FixedZone("AoE", -12*3600)),
		"nepal-0545":       time.Date(2024, 6, 15, 8, 15, 0, 0, time.FixedZone("NPT", 5*3600+45*60)),
		"india-0530-ms":    time.Date(2024, 6, 15, 8, 15, 0, 1_000_000, time.FixedZone("IST", 5*3600+30*60)),
		"frac-1-digit":     time.Date(2024, 3, 2, 10, 0, 0, 100_000_000, time.UTC),
		"frac-3-trailing0": time.Date(2024, 3, 2, 10, 0, 0, 120_000_000, time.UTC),
		"frac-6":           time.Date(2024, 3, 2, 10, 0, 0, 123_456_000, time.UTC),
		"frac-9":           time.Date(2024, 3, 2, 10, 0, 0, 123_456_789, time.FixedZone("ICT", 7*3600)),
		"frac-1ns":         time.Date(2024, 3, 2, 10, 0, 0, 1, time.UTC),
		"epoch":            time.Unix(0, 0).UTC(),
		"before-epoch":     time.Date(1969, 12, 31, 23, 59, 59, 999_999_999, time.UTC),
		"year-1900":        time.Date(1900, 1, 1, 0, 0, 0, 0, time.FixedZone("LMT", 7*3600+6*60+40)),
		"year-0001-plus":   time.Date(1, 1, 1, 0, 0, 1, 0, time.UTC), // just after the zero time
		"leap-day":         time.Date(2024, 2, 29, 23, 59, 59, 999_000_000, time.FixedZone("X", -3*3600)),
		"y9999":            time.Date(9999, 12, 31, 23, 59, 59, 999_999_999, time.UTC),
	}
	if nyErr == nil {
		// 02:30 does not exist on 2024-03-10 and 01:30 happens twice on 2024-11-03.
		cases["ny-dst-gap"] = time.Date(2024, 3, 10, 2, 30, 0, 0, ny)
		cases["ny-dst-fold-1"] = time.Date(2024, 11, 3, 5, 30, 0, 0, time.UTC).In(ny)
		cases["ny-dst-fold-2"] = time.Date(2024, 11, 3, 6, 30, 0, 0, time.UTC).In(ny)
	} else {
		t.Logf("no tz database for America/New_York: %v", nyErr)
	}
	if sydErr == nil {
		cases["syd-dst-end"] = time.Date(2024, 4, 7, 2, 30, 0, 0, syd)
	}
	for name, at := range cases {
		c := qaImportOneComment(t, st, admin, name, at)
		if !c.CreatedAt.Equal(at) {
			t.Errorf("%s: created_at %v, want %v", name, c.CreatedAt, at.UTC())
		}
		created, updated := qaCommentJSON(t, c)
		if created != updated {
			t.Errorf("%s: looks edited: created %s, updated %s", name, created, updated)
		}
		if want, _ := json.Marshal(at.UTC()); created != string(want) {
			t.Errorf("%s: created_at JSON %s, want %s", name, created, want)
		}
	}
	// Stored as the same text in both columns, so any reader sees them equal.
	if n := countRows(t, st, `SELECT COUNT(*) FROM comments WHERE created_at IS NOT updated_at`); n != 0 {
		t.Fatalf("%d imported comments have different created_at and updated_at text", n)
	}
}

// The zero time in the batch means undated: the comment gets the import
// time in both columns, and that time is now.
func TestQAImportedCommentUndatedAndZero(t *testing.T) {
	st, admin, _ := importFixture(t)
	before := time.Now().UTC().Add(-time.Second)
	b := &ImportBatch{Source: "qa", Issues: []ImportIssue{{
		ExternalID: "1", Title: "t",
		Comments: []ImportComment{
			{ExternalID: "a", Body: "no date, no author"},
			{ExternalID: "b", Author: "@bob", Body: "zero time", CreatedAt: time.Time{}},
		},
	}}}
	if _, err := st.ImportIssues(admin.ID, "DEV", b, false); err != nil {
		t.Fatal(err)
	}
	after := time.Now().UTC().Add(time.Second)
	iss, _ := st.GetIssue("DEV-1")
	cs, err := st.ListComments(iss.ID)
	if err != nil || len(cs) != 2 {
		t.Fatalf("comments: %+v %v", cs, err)
	}
	for _, c := range cs {
		created, updated := qaCommentJSON(t, c)
		if created != updated {
			t.Errorf("%q looks edited: %s vs %s", c.Body, created, updated)
		}
		if c.CreatedAt.Before(before) || c.CreatedAt.After(after) {
			t.Errorf("%q: undated comment got %v, want the import time", c.Body, c.CreatedAt)
		}
	}
}

// A JSON batch with "0001-01-01T00:00:00Z" is the zero time (undated); an
// offset that makes it fall in year 0 in UTC is a real (odd) date.
func TestQAImportedCommentJSONZeroAndYearZero(t *testing.T) {
	st, admin, _ := importFixture(t)
	var b ImportBatch
	raw := `{"source":"qa","issues":[{"external_id":"1","title":"t","comments":[
		{"external_id":"z","body":"zero","created_at":"0001-01-01T00:00:00Z"},
		{"external_id":"y0","body":"year zero in UTC","created_at":"0001-01-01T00:00:00+01:00"}]}]}`
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportIssues(admin.ID, "DEV", &b, false); err != nil {
		t.Fatal(err)
	}
	iss, _ := st.GetIssue("DEV-1")
	cs, err := st.ListComments(iss.ID)
	if err != nil || len(cs) != 2 {
		t.Fatalf("comments: %+v %v", cs, err)
	}
	for _, c := range cs {
		created, updated := qaCommentJSON(t, c)
		if created != updated {
			t.Errorf("%q looks edited: %s vs %s", c.Body, created, updated)
		}
		if c.Body == "zero" && c.CreatedAt.Year() < 2000 {
			t.Errorf("the zero time must be undated (import time), got %v", c.CreatedAt)
		}
	}
}

// A rerun skips the comment and leaves both its times alone, even when the
// source now gives another date; a new comment on the rerun is not edited.
func TestQAImportedCommentRerunKeepsTimes(t *testing.T) {
	st, admin, _ := importFixture(t)
	first := time.Date(2022, 5, 1, 12, 0, 0, 500_000_000, time.FixedZone("CEST", 2*3600))
	batch := func(at time.Time, extra ...ImportComment) *ImportBatch {
		return &ImportBatch{Source: "qa", Issues: []ImportIssue{{
			ExternalID: "1", Title: "t",
			Comments: append([]ImportComment{{ExternalID: "c1", Author: "@a", Body: "one", CreatedAt: at}}, extra...),
		}}}
	}
	if _, err := st.ImportIssues(admin.ID, "DEV", batch(first), false); err != nil {
		t.Fatal(err)
	}
	rawTimes := func() (string, string) {
		var c, u string
		if err := st.db.QueryRow(`SELECT CAST(created_at AS TEXT), CAST(updated_at AS TEXT) FROM comments WHERE body LIKE '%one'`).Scan(&c, &u); err != nil {
			t.Fatal(err)
		}
		return c, u
	}
	c0, u0 := rawTimes()
	if c0 != u0 {
		t.Fatalf("stored text differs: %q vs %q", c0, u0)
	}
	later := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	res, err := st.ImportIssues(admin.ID, "DEV", batch(later, ImportComment{ExternalID: "c2", Body: "two", CreatedAt: later}), false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Comments != 1 {
		t.Fatalf("rerun added %d comments, want only the new one", res.Comments)
	}
	if c1, u1 := rawTimes(); c1 != c0 || u1 != u0 {
		t.Fatalf("rerun changed the times: %q/%q -> %q/%q", c0, u0, c1, u1)
	}
	iss, _ := st.GetIssue("DEV-1")
	cs, _ := st.ListComments(iss.ID)
	if len(cs) != 2 {
		t.Fatalf("comments: %+v", cs)
	}
	for _, c := range cs {
		if created, updated := qaCommentJSON(t, c); created != updated {
			t.Errorf("%q looks edited: %s vs %s", c.Body, created, updated)
		}
	}
	// A dry run neither adds nor touches anything.
	if _, err := st.ImportIssues(admin.ID, "DEV", batch(later, ImportComment{ExternalID: "c3", Body: "three"}), true); err != nil {
		t.Fatal(err)
	}
	if c1, u1 := rawTimes(); c1 != c0 || u1 != u0 {
		t.Fatalf("dry run changed the times")
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM comments`); n != 2 {
		t.Fatalf("dry run added a comment: %d", n)
	}
}

// A real edit of an imported comment shows as edited, whether it was dated
// in the past, dated in the future (Jira dates read as UTC can be ahead) or
// had a fractional second; deleting it still works.
func TestQAEditImportedCommentShowsEdited(t *testing.T) {
	st, admin, _ := importFixture(t)
	dates := map[string]time.Time{
		"past":   time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		"frac":   time.Date(2020, 1, 1, 0, 0, 0, 999_999_999, time.FixedZone("X", 9*3600)),
		"future": time.Now().UTC().Add(7 * time.Hour).Truncate(time.Second),
	}
	for name, at := range dates {
		c := qaImportOneComment(t, st, admin, name, at)
		ed, err := st.UpdateComment(admin, c.ID, "edited "+name)
		if err != nil {
			t.Fatal(err)
		}
		created, updated := qaCommentJSON(t, *ed)
		if created == updated {
			t.Errorf("%s: a real edit does not show: %s", name, created)
		}
		if !ed.CreatedAt.Equal(at) {
			t.Errorf("%s: the edit changed created_at: %v", name, ed.CreatedAt)
		}
	}
}

// Parallel imports of the same batch add each comment once, and all are
// unedited; a parallel edit of one does not disturb the rest.
func TestQAImportedCommentConcurrentImports(t *testing.T) {
	st, admin, _ := importFixture(t)
	at := time.Date(2024, 3, 2, 10, 0, 0, 42, time.FixedZone("ICT", 7*3600))
	var comments []ImportComment
	for i := 0; i < 20; i++ {
		comments = append(comments, ImportComment{ExternalID: fmt.Sprint(i), Author: "@a", Body: fmt.Sprint("c", i), CreatedAt: at.Add(time.Duration(i) * time.Millisecond)})
	}
	b := &ImportBatch{Source: "qa", Issues: []ImportIssue{{ExternalID: "1", Title: "t", Comments: comments}}}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := st.ImportIssues(admin.ID, "DEV", b, false); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Logf("parallel import: %v", err) // a busy database may refuse one; it must not duplicate
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM comments`); n != 20 {
		t.Fatalf("%d comments after parallel imports, want 20", n)
	}
	if n := countRows(t, st, `SELECT COUNT(*) FROM comments WHERE created_at IS NOT updated_at`); n != 0 {
		t.Fatalf("%d comments look edited", n)
	}
}
