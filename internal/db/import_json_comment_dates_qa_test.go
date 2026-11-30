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

// QA for "a JSON import keeps each comment's created_at" (Known gap 1 of
// commit ceaf004): store-level round trips, edges and refusals.

type qaBundleComment = struct {
	Author    string    `json:"author"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

func qaDateAdmin(t *testing.T, st *Store) *User {
	t.Helper()
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	return admin
}

// qaJSONCopy sends a bundle through JSON, as HTTP does.
func qaJSONCopy(t *testing.T, b *ExportBundle, key string) *ExportBundle {
	t.Helper()
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var out ExportBundle
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	out.Project.Key, out.Project.Name = key, key
	return &out
}

func qaSetCommentDate(t *testing.T, st *Store, id string, at time.Time) {
	t.Helper()
	if _, err := st.db.Exec(`UPDATE comments SET created_at = ?, updated_at = ? WHERE id = ?`, at, at, id); err != nil {
		t.Fatal(err)
	}
}

// Many comments over three issues, dates out of order (so rowid order and
// date order differ), fractional seconds, both edges of the storable range:
// export -> JSON -> import, then export the copy and import that again.
// Every generation keeps bodies, order and instants, in UTC, not edited.
func TestQAImportJSONCommentDatesRoundTrip(t *testing.T) {
	st := newTestStore(t)
	admin := qaDateAdmin(t, st)
	if _, err := st.CreateProject("SRC", "Source", ""); err != nil {
		t.Fatal(err)
	}
	edges := []time.Time{
		time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC),
		time.Date(1, 1, 1, 0, 0, 0, 1, time.UTC), // one nanosecond after the zero time
		time.Date(1969, 12, 31, 23, 59, 59, 500000000, time.UTC),
		time.Date(2024, 2, 29, 12, 0, 0, 123000000, time.UTC),
	}
	type want struct {
		body string
		at   time.Time
	}
	wants := map[string][]want{}
	for n := 1; n <= 3; n++ {
		iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "SRC", Title: fmt.Sprintf("issue %d", n)})
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 40; i++ {
			body := fmt.Sprintf("issue %d comment %02d", n, i)
			c, err := st.AddComment(admin.ID, iss.ID, body)
			if err != nil {
				t.Fatal(err)
			}
			// Descending dates with fractions, plus the edges on issue 2.
			at := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC).Add(-time.Duration(i)*time.Hour - time.Duration(i*7919)*time.Microsecond)
			if n == 2 && i < len(edges) {
				at = edges[i]
			}
			qaSetCommentDate(t, st, c.ID, at)
			wants[fmt.Sprintf("%d", n)] = append(wants[fmt.Sprintf("%d", n)], want{body, at})
		}
	}

	check := func(key string) {
		t.Helper()
		for n := 1; n <= 3; n++ {
			iss, err := st.GetIssue(fmt.Sprintf("%s-%d", key, n))
			if err != nil {
				t.Fatalf("%s-%d: %v", key, n, err)
			}
			cs, err := st.ListComments(iss.ID)
			if err != nil {
				t.Fatal(err)
			}
			w := wants[fmt.Sprintf("%d", n)]
			if len(cs) != len(w) {
				t.Fatalf("%s: %d comments, want %d", iss.Identifier, len(cs), len(w))
			}
			for i, c := range cs {
				if c.Body != w[i].body {
					t.Fatalf("%s comment %d: body %q, want %q (order lost)", iss.Identifier, i+1, c.Body, w[i].body)
				}
				if !c.CreatedAt.Equal(w[i].at) || c.CreatedAt.Location() != time.UTC {
					t.Fatalf("%s %q: created_at %v (%v), want %v UTC", iss.Identifier, c.Body, c.CreatedAt, c.CreatedAt.Location(), w[i].at)
				}
				if !c.UpdatedAt.Equal(c.CreatedAt) {
					t.Fatalf("%s %q: updated_at %v differs from created_at %v (shows as edited)", iss.Identifier, c.Body, c.UpdatedAt, c.CreatedAt)
				}
				// The web drawer compares the JSON strings.
				cj, _ := json.Marshal(c.CreatedAt)
				uj, _ := json.Marshal(c.UpdatedAt)
				if string(cj) != string(uj) {
					t.Fatalf("%s %q: JSON created_at %s, updated_at %s", iss.Identifier, c.Body, cj, uj)
				}
			}
		}
	}

	src, err := st.ExportProjectJSON("SRC")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportProjectJSON(admin.ID, qaJSONCopy(t, src, "GENA")); err != nil {
		t.Fatalf("import GENA: %v", err)
	}
	check("GENA")
	gena, err := st.ExportProjectJSON("GENA")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportProjectJSON(admin.ID, qaJSONCopy(t, gena, "GENB")); err != nil {
		t.Fatalf("import GENB: %v", err)
	}
	check("GENB")
	// And the source itself is untouched.
	check("SRC")
}

// A comment edited before the export: the bundle has no updated_at, so the
// copy shows it as not edited, written at the original created_at (the SPEC
// says comments keep created_at "also as their updated time").
func TestQAImportJSONEditedCommentBecomesUnedited(t *testing.T) {
	st := newTestStore(t)
	admin := qaDateAdmin(t, st)
	if _, err := st.CreateProject("SRC", "Source", ""); err != nil {
		t.Fatal(err)
	}
	iss, _ := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "SRC", Title: "t"})
	c, _ := st.AddComment(admin.ID, iss.ID, "before")
	old := time.Date(2023, 1, 2, 3, 4, 5, 0, time.UTC)
	qaSetCommentDate(t, st, c.ID, old)
	edited, err := st.UpdateComment(admin, c.ID, "after")
	if err != nil {
		t.Fatal(err)
	}
	if edited.UpdatedAt.Equal(edited.CreatedAt) {
		t.Fatal("setup: edit did not move updated_at")
	}
	b, _ := st.ExportProjectJSON("SRC")
	if _, err := st.ImportProjectJSON(admin.ID, qaJSONCopy(t, b, "CPY")); err != nil {
		t.Fatal(err)
	}
	cpy, _ := st.GetIssue("CPY-1")
	cs, _ := st.ListComments(cpy.ID)
	if len(cs) != 1 || cs[0].Body != "after" || !cs[0].CreatedAt.Equal(old) || !cs[0].UpdatedAt.Equal(old) {
		t.Fatalf("copy of an edited comment: %+v", cs)
	}
}

// created_at given as JSON null, left out, or the zero time in any zone
// gets the import time (in both columns); a garbage value does not decode.
func TestQAImportJSONCommentDateJSONValues(t *testing.T) {
	st := newTestStore(t)
	admin := qaDateAdmin(t, st)
	raw := `{"project":{"key":"VALS","name":"Vals"},"issues":[{"identifier":"OLD-1","title":"t","comments":[
		{"body":"null","created_at":null},
		{"body":"missing"},
		{"body":"zero","created_at":"0001-01-01T00:00:00Z"},
		{"body":"zero in a zone","created_at":"0001-01-01T07:00:00+07:00"},
		{"body":"year 0 via zone","created_at":"0001-01-01T00:00:00+01:00"},
		{"body":"offset","created_at":"2024-03-02T10:00:00.5-03:30"}]}]}`
	var b ExportBundle
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		t.Fatal(err)
	}
	before := time.Now().Add(-2 * time.Second)
	if _, err := st.ImportProjectJSON(admin.ID, &b); err != nil {
		t.Fatalf("import: %v", err)
	}
	iss, _ := st.GetIssue("VALS-1")
	cs, _ := st.ListComments(iss.ID)
	if len(cs) != 6 {
		t.Fatalf("%d comments", len(cs))
	}
	for _, c := range cs[:4] {
		if c.CreatedAt.Before(before) || !c.UpdatedAt.Equal(c.CreatedAt) {
			t.Errorf("%q: created %v updated %v, want the import time in both", c.Body, c.CreatedAt, c.UpdatedAt)
		}
	}
	if w := time.Date(0, 12, 31, 23, 0, 0, 0, time.UTC); !cs[4].CreatedAt.Equal(w) || !cs[4].UpdatedAt.Equal(w) {
		t.Errorf("year 0 via zone: %v / %v, want %v", cs[4].CreatedAt, cs[4].UpdatedAt, w)
	}
	if w := time.Date(2024, 3, 2, 13, 30, 0, 500000000, time.UTC); !cs[5].CreatedAt.Equal(w) || cs[5].CreatedAt.Location() != time.UTC {
		t.Errorf("offset: %v, want %v UTC", cs[5].CreatedAt, w)
	}

	for _, bad := range []string{`""`, `"yesterday"`, `123`, `"2024-13-01T00:00:00Z"`, `"+10000-01-01T00:00:00Z"`, `"2024-03-02 10:00:00"`, `{}`} {
		var x ExportBundle
		if err := json.Unmarshal([]byte(`{"project":{"key":"X","name":"X"},"issues":[{"identifier":"O-1","title":"t","comments":[{"body":"b","created_at":`+bad+`}]}]}`), &x); err == nil {
			t.Errorf("created_at %s decoded without error to %v", bad, x.Issues[0].Comments[0].CreatedAt)
		}
	}
}

// Out-of-range dates on the second issue, after a valid first issue with
// dated comments, and on a later comment: refused up front naming the
// comment and issue, nothing written at all, and the same key then imports.
func TestQAImportJSONCommentDateOutOfRangeLeavesNothing(t *testing.T) {
	st := newTestStore(t)
	admin := qaDateAdmin(t, st)
	good := []qaBundleComment{
		{Body: "ok 1", CreatedAt: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)},
		{Body: "ok 2", CreatedAt: time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC)},
		{Body: "ok 3", CreatedAt: time.Date(9999, 12, 31, 23, 59, 59, 999999999, time.UTC)},
	}
	for _, tc := range []struct {
		name string
		at   time.Time
	}{
		{"year -1 in UTC", time.Date(0, 1, 1, 0, 0, 0, 0, time.FixedZone("", 60))},
		{"year 10000 in UTC", time.Date(9999, 12, 31, 23, 30, 0, 0, time.FixedZone("", -3600))},
		{"year 10000", time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"year -5000", time.Date(-5000, 6, 1, 0, 0, 0, 0, time.UTC)},
		{"a nanosecond before year 0", time.Date(0, 1, 1, 0, 0, 0, 0, time.UTC).Add(-time.Nanosecond)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := qaAtomicCounts(t, st)
			b := &ExportBundle{Project: Project{Key: "RNG", Name: "Range"}, Issues: []ExportIssue{
				{Identifier: "OLD-1", Title: "first"},
				{Identifier: "OLD-2", Title: "second", ParentIdent: "OLD-1"},
			}}
			b.Issues[0].Comments = append(b.Issues[0].Comments, good...)
			b.Issues[1].Comments = append(b.Issues[1].Comments, good[0], good[1], qaBundleComment{Body: "bad", CreatedAt: tc.at}, good[2])
			_, err := st.ImportProjectJSON(admin.ID, b)
			if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "comment 3 on OLD-2") {
				t.Fatalf("want a validation error naming comment 3 on OLD-2, got %v", err)
			}
			if _, err := st.GetProject("RNG"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("refused import left the project: %v", err)
			}
			after := qaAtomicCounts(t, st)
			for k, v := range before {
				if after[k] != v {
					t.Errorf("%s: %d rows before, %d after", k, v, after[k])
				}
			}
		})
	}
	b := &ExportBundle{Project: Project{Key: "RNG", Name: "Range"}, Issues: []ExportIssue{{Identifier: "OLD-1", Title: "first"}}}
	b.Issues[0].Comments = append(b.Issues[0].Comments, good...)
	if _, err := st.ImportProjectJSON(admin.ID, b); err != nil {
		t.Fatalf("fixed bundle under the same key: %v", err)
	}
	iss, _ := st.GetIssue("RNG-1")
	cs, _ := st.ListComments(iss.ID)
	for i, c := range cs {
		if !c.CreatedAt.Equal(good[i].CreatedAt) || !c.UpdatedAt.Equal(c.CreatedAt) {
			t.Errorf("RNG-1 comment %d: %v / %v, want %v", i+1, c.CreatedAt, c.UpdatedAt, good[i].CreatedAt)
		}
	}
}

// A comment quoting an attachment of the source issue: the copy keeps the
// date, and the attachment stays with the source issue (it never moves to
// another project).
func TestQAImportJSONCommentWithAttachmentLink(t *testing.T) {
	st := newTestStore(t)
	admin := qaDateAdmin(t, st)
	if _, err := st.CreateProject("SRC", "Source", ""); err != nil {
		t.Fatal(err)
	}
	iss, _ := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "SRC", Title: "t"})
	att, err := st.CreateAttachment(admin.ID, "", "shot.png", "image/png", "store-shot", 10)
	if err != nil {
		t.Fatal(err)
	}
	c, err := st.AddComment(admin.ID, iss.ID, "see ![shot]("+att.URL+")")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Date(2022, 5, 6, 7, 8, 9, 0, time.UTC)
	qaSetCommentDate(t, st, c.ID, old)
	if got, _ := st.GetAttachment(att.ID); got.IssueID != iss.ID {
		t.Fatalf("setup: attachment on %q", got.IssueID)
	}
	b, _ := st.ExportProjectJSON("SRC")
	if _, err := st.ImportProjectJSON(admin.ID, qaJSONCopy(t, b, "CPY")); err != nil {
		t.Fatal(err)
	}
	cpy, _ := st.GetIssue("CPY-1")
	cs, _ := st.ListComments(cpy.ID)
	if len(cs) != 1 || !strings.Contains(cs[0].Body, att.URL) || !cs[0].CreatedAt.Equal(old) || !cs[0].UpdatedAt.Equal(old) {
		t.Fatalf("copy: %+v", cs)
	}
	if got, _ := st.GetAttachment(att.ID); got.IssueID != iss.ID {
		t.Fatalf("attachment moved to %q", got.IssueID)
	}
}

// Parallel imports: several keys at once, each with dated comments, all
// land with their own dates (the date UPDATE goes by comment ID, never to
// another import's comment); two imports of one key: exactly one wins, and
// the loser's cleanup does not delete the winner.
func TestQAImportJSONCommentDatesConcurrent(t *testing.T) {
	st := newTestStore(t)
	admin := qaDateAdmin(t, st)
	bundle := func(key string, base time.Time) *ExportBundle {
		b := &ExportBundle{Project: Project{Key: key, Name: key}}
		for n := 1; n <= 3; n++ {
			ei := ExportIssue{Identifier: fmt.Sprintf("OLD-%d", n), Title: key}
			for i := 0; i < 10; i++ {
				ei.Comments = append(ei.Comments, qaBundleComment{Body: fmt.Sprintf("%s %d %d", key, n, i), CreatedAt: base.Add(time.Duration(n*100+i) * time.Minute)})
			}
			b.Issues = append(b.Issues, ei)
		}
		return b
	}
	keys := []string{"PA", "PB", "PC", "PD"}
	bases := map[string]time.Time{}
	var wg sync.WaitGroup
	errs := make([]error, len(keys))
	for i, k := range keys {
		bases[k] = time.Date(2000+i, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	for i, k := range keys {
		wg.Add(1)
		go func(i int, k string) {
			defer wg.Done()
			_, errs[i] = st.ImportProjectJSON(admin.ID, bundle(k, bases[k]))
		}(i, k)
	}
	wg.Wait()
	for i, k := range keys {
		if errs[i] != nil {
			t.Fatalf("import %s: %v", k, errs[i])
		}
		for n := 1; n <= 3; n++ {
			iss, err := st.GetIssue(fmt.Sprintf("%s-%d", k, n))
			if err != nil {
				t.Fatal(err)
			}
			cs, _ := st.ListComments(iss.ID)
			if len(cs) != 10 {
				t.Fatalf("%s: %d comments", iss.Identifier, len(cs))
			}
			for i, c := range cs {
				w := bases[k].Add(time.Duration(n*100+i) * time.Minute)
				if c.Body != fmt.Sprintf("%s %d %d", k, n, i) || !c.CreatedAt.Equal(w) || !c.UpdatedAt.Equal(w) {
					t.Fatalf("%s comment %d: %q %v/%v, want %v", iss.Identifier, i, c.Body, c.CreatedAt, c.UpdatedAt, w)
				}
			}
		}
	}

	// Same key twice at once.
	var errA, errB error
	wg.Add(2)
	go func() { defer wg.Done(); _, errA = st.ImportProjectJSON(admin.ID, bundle("SAME", bases["PA"])) }()
	go func() { defer wg.Done(); _, errB = st.ImportProjectJSON(admin.ID, bundle("SAME", bases["PB"])) }()
	wg.Wait()
	if (errA == nil) == (errB == nil) {
		t.Fatalf("two imports of one key: %v / %v, want exactly one to fail", errA, errB)
	}
	winner := bases["PA"]
	if errA != nil {
		winner = bases["PB"]
	}
	iss, err := st.GetIssue("SAME-3")
	if err != nil {
		t.Fatalf("the winning import is gone: %v", err)
	}
	cs, _ := st.ListComments(iss.ID)
	if len(cs) != 10 || !cs[9].CreatedAt.Equal(winner.Add(309*time.Minute)) {
		t.Fatalf("SAME-3 comments: %d, last %v", len(cs), cs[len(cs)-1].CreatedAt)
	}
}
