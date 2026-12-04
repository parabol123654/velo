package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"
)

// QA for #5 (due dates): edge cases the feature tests do not cover.

func qaDueTitles(t *testing.T, st *Store, q string) []string {
	t.Helper()
	f, err := ParseIssueQuery(q)
	if err != nil {
		t.Fatalf("parse %q: %v", q, err)
	}
	f.ProjectRef = "DEV"
	issues, err := st.ListIssues(f)
	if err != nil {
		t.Fatalf("list %q: %v", q, err)
	}
	out := []string{}
	for _, it := range issues {
		out = append(out, it.Title)
	}
	sort.Strings(out)
	return out
}

func TestQADueDateAcceptsRealDates(t *testing.T) {
	st, admin := dueStore(t)
	for _, d := range []string{"2024-02-29", "2000-02-29", "0000-01-01", "0001-01-01", "9999-12-31", "2026-01-01", "2026-12-31"} {
		iss, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "ok " + d, DueDate: d})
		if err != nil {
			t.Errorf("create with due_date %q: %v", d, err)
			continue
		}
		if iss.DueDate != d {
			t.Errorf("due_date %q read back as %q", d, iss.DueDate)
		}
		got, err := st.GetIssue(iss.Identifier)
		if err != nil || got.DueDate != d {
			t.Errorf("GetIssue %s due_date = %q, %v; want %q", iss.Identifier, got.DueDate, err, d)
		}
	}
}

func TestQADueDateRejectsNearMisses(t *testing.T) {
	st, admin := dueStore(t)
	bad := []string{
		"1900-02-29", "2023-02-29", "2100-02-29", "2026-04-31", "2026-00-10", "2026-12-00", "2026-12-32",
		"20261231", "2026/12/31", "2026.12.31", "26-12-31", "+2026-12-31", "-0001-01-01", "10000-01-01",
		"2026-12-31 ", "\t2026-12-31", "2026-12-31\n", "​2026-12-31", "2026-12-31 ",
		"２０２６-１２-３１", "٢٠٢٦-١٢-٣١", "2026-12-3１", "2026‐12‐31", // fullwidth, Arabic-Indic, hyphen U+2010
		"2026-12-31T00:00:00Z", "2026-12-31Z", "2026-12-31 00:00", "2026-12-31+07:00", "1767139200",
		"null", "none", "today", "0", "2026-12", "2026",
	}
	for _, d := range bad {
		if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "x", DueDate: d}); !errors.Is(err, ErrValidation) {
			t.Errorf("create with due_date %q: err = %v, want ErrValidation", d, err)
		}
	}
	if n, _ := st.ListIssues(IssueFilter{ProjectRef: "DEV"}); len(n) != 0 {
		t.Fatalf("refused creates left %d issues", len(n))
	}
	iss, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "keep", DueDate: "2026-06-01"})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range bad {
		d := d
		title := "renamed"
		if _, err := st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{Title: &title, DueDate: &d}); !errors.Is(err, ErrValidation) {
			t.Errorf("update with due_date %q: err = %v, want ErrValidation", d, err)
		}
	}
	got, _ := st.GetIssue(iss.Identifier)
	if got.Title != "keep" || got.DueDate != "2026-06-01" {
		t.Fatalf("a refused patch wrote: title %q due %q", got.Title, got.DueDate)
	}
	if acts := activityLog(t, st, iss.Identifier); len(acts) != 0 {
		t.Fatalf("refused patches logged activity: %q", acts)
	}
}

// Setting the same date again, or clearing an absent one, logs nothing.
func TestQADueDateNoOpPatchLogsNothing(t *testing.T) {
	st, admin := dueStore(t)
	iss, _ := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "a"})
	empty, d := "", "2026-12-31"
	for _, p := range []*string{&empty, &d, &d, nil} {
		if _, err := st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{DueDate: p}); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := activityLog(t, st, iss.Identifier), []string{"due_date:  -> 2026-12-31"}; !slices.Equal(got, want) {
		t.Fatalf("activity = %q, want %q", got, want)
	}
	if got, _ := st.GetIssue(iss.Identifier); got.DueDate != d {
		t.Fatalf("a patch without due_date changed it to %q", got.DueDate)
	}
}

func TestQADueDateOverdueBoundaries(t *testing.T) {
	st, admin := dueStore(t)
	defer func(f func() string) { today = f }(today)
	for _, d := range []string{"0000-01-01", "2024-02-28", "2024-02-29", "2024-03-01", "2024-03-02", "2026-12-31", "2027-01-01", "9999-12-31"} {
		if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: d, DueDate: d}); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string][]string{
		"2024-03-01": {"0000-01-01", "2024-02-28", "2024-02-29"},
		"2024-02-29": {"0000-01-01", "2024-02-28"},
		"2027-01-01": {"0000-01-01", "2024-02-28", "2024-02-29", "2024-03-01", "2024-03-02", "2026-12-31"},
		"0000-01-01": {},
	}
	for day, want := range cases {
		today = func() string { return day }
		if got := qaDueTitles(t, st, "is:overdue"); !slices.Equal(got, want) {
			t.Errorf("today %s: is:overdue = %q, want %q", day, got, want)
		}
	}
}

// "Today" is the server's local date, not UTC: check the real seam in
// zones on either side of UTC where the two dates differ for part of the day.
func TestQADueDateTodayIsLocalDate(t *testing.T) {
	saved := time.Local
	defer func() { time.Local = saved }()
	for _, zone := range []*time.Location{time.FixedZone("UTC+14", 14*3600), time.FixedZone("UTC-12", -12*3600)} {
		time.Local = zone
		before := time.Now().In(zone).Format(time.DateOnly)
		got := today()
		after := time.Now().In(zone).Format(time.DateOnly)
		if got != before && got != after {
			t.Errorf("zone %s: today() = %q, want the local date %q", zone, got, before)
		}
	}
}

func TestQADueDateQueryCombinations(t *testing.T) {
	st, admin := dueStore(t)
	defer func(f func() string) { today = f }(today)
	today = func() string { return "2026-06-15" }
	mk := func(title, due string, prio int, labels ...string) *Issue {
		t.Helper()
		iss, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: title, DueDate: due, Priority: prio, LabelIDs: labels})
		if err != nil {
			t.Fatal(err)
		}
		return iss
	}
	mk("alpha late bug", "2026-06-01", 3, "bug")
	mk("beta late", "2026-06-14", 1)
	blocker := mk("gamma due later", "2026-07-01", 0)
	blocked := mk("delta late blocked", "2026-01-01", 4)
	if _, _, err := st.LinkIssues(admin, blocker.Identifier, "blocks", blocked.Identifier); err != nil {
		t.Fatal(err)
	}
	mk("epsilon undated", "", 2, "bug")
	me := admin
	if _, err := st.UpdateIssue(admin, "DEV-2", UpdateIssueInput{AssigneeID: &me}); err != nil {
		t.Fatal(err)
	}

	cases := map[string][]string{
		"is:overdue":                    {"alpha late bug", "beta late", "delta late blocked"},
		"IS:OVERDUE":                    {"alpha late bug", "beta late", "delta late blocked"},
		"is:Overdue HAS:Due":            {"alpha late bug", "beta late", "delta late blocked"},
		"is:overdue label:bug":          {"alpha late bug"},
		"is:overdue priority:>=high":    {"alpha late bug", "delta late blocked"},
		"is:overdue is:open":            {"alpha late bug", "beta late", "delta late blocked"},
		"is:overdue is:closed":          {},
		"is:overdue no:due":             {},
		"is:overdue is:blocked":         {"delta late blocked"},
		"is:overdue is:unblocked":       {"alpha late bug", "beta late"},
		"is:overdue late":               {"alpha late bug", "beta late", "delta late blocked"},
		"is:overdue alpha":              {"alpha late bug"},
		"is:overdue assignee:none":      {"alpha late bug", "delta late blocked"},
		"is:overdue no:parent":          {"alpha late bug", "beta late", "delta late blocked"},
		"has:due label:bug":             {"alpha late bug"},
		"no:due label:bug":              {"epsilon undated"},
		"no:due has:parent":             {},
		"has:due no:parent priority:0":  {"gamma due later"},
		`"is:overdue"`:                  {},
		"is:overdue project:DEV":        {"alpha late bug", "beta late", "delta late blocked"},
		"is:overdue cycle:none":         {"alpha late bug", "beta late", "delta late blocked"},
		"has:due is:unblocked is:open":  {"alpha late bug", "beta late", "gamma due later"},
		"is:overdue state:Backlog":      {},
		"is:overdue state:Todo":         {"alpha late bug", "beta late", "delta late blocked"},
		"has:due no:due label:bug-none": nil, // a parse error, checked below
	}
	for q, want := range cases {
		if want == nil {
			if _, err := ParseIssueQuery(q); !errors.Is(err, ErrValidation) {
				t.Errorf("parse %q: err = %v, want ErrValidation", q, err)
			}
			continue
		}
		if got := qaDueTitles(t, st, q); !slices.Equal(got, want) {
			t.Errorf("%s = %q, want %q", q, got, want)
		}
	}

	// assignee:me resolves, through the search path.
	res, err := st.SearchIssuesFor("is:overdue assignee:me", 50, nil, admin)
	if err != nil || len(res) != 1 || res[0].Title != "beta late" {
		t.Fatalf("search is:overdue assignee:me = %v, %v", res, err)
	}
	// A query of only is:overdue is not "empty" for search.
	res, err = st.SearchIssuesFor("is:overdue", 50, nil, admin)
	if err != nil || len(res) != 3 {
		t.Fatalf("search is:overdue alone = %d issues, %v; want 3", len(res), err)
	}
	res, err = st.SearchIssuesFor("no:due", 50, nil, admin)
	if err != nil || len(res) != 1 {
		t.Fatalf("search no:due alone = %d issues, %v; want 1", len(res), err)
	}

	// Merging q into separate parameters: is:overdue with Status=closed is no
	// error and finds nothing; has:due given both ways is refused.
	f := IssueFilter{ProjectRef: "DEV", Status: "closed"}
	q, _ := ParseIssueQuery("is:overdue")
	if err := f.Merge(q); err != nil {
		t.Fatalf("merge is:overdue into status=closed: %v", err)
	}
	if got, err := st.ListIssues(f); err != nil || len(got) != 0 {
		t.Fatalf("status=closed + is:overdue = %v, %v", got, err)
	}
	f = IssueFilter{ProjectRef: "DEV", Due: "any"}
	q, _ = ParseIssueQuery("no:due")
	if err := f.Merge(q); !errors.Is(err, ErrValidation) {
		t.Fatalf("Due any + no:due merged: err = %v, want ErrValidation", err)
	}
	// An internal Due value other than any/none is refused, not ignored.
	if _, err := st.ListIssues(IssueFilter{ProjectRef: "DEV", Due: "soon"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("Due=soon: err = %v, want ErrValidation", err)
	}
}

// A saved filter may hold the new terms, and still parses.
func TestQADueDateSavedFilter(t *testing.T) {
	st, admin := dueStore(t)
	for _, q := range []string{"is:overdue", "has:due assignee:me", "no:due label:bug", "is:overdue is:blocked priority:>=3"} {
		if _, err := st.CreateSavedFilter(admin, "f "+q, q); err != nil {
			t.Errorf("save filter %q: %v", q, err)
		}
	}
	for _, q := range []string{"is:late", "has:due no:due", "has:deadline", "due:2026-01-01"} {
		if _, err := st.CreateSavedFilter(admin, "bad "+q, q); !errors.Is(err, ErrValidation) {
			t.Errorf("save filter %q: err = %v, want ErrValidation", q, err)
		}
	}
}

// Writers on the same issue: each update reads the row in its transaction,
// so a due date patch never undoes a concurrent title patch, and the
// due_date activities form one chain (each old value is the previous new one).
func TestQADueDateConcurrentPatches(t *testing.T) {
	st, admin := dueStore(t)
	iss, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: "t0"})
	if err != nil {
		t.Fatal(err)
	}
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, 3*n)
	for i := 0; i < n; i++ {
		wg.Add(3)
		go func(i int) {
			defer wg.Done()
			d := fmt.Sprintf("2026-01-%02d", i+1)
			if _, err := st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{DueDate: &d}); err != nil {
				errs <- err
			}
		}(i)
		go func(i int) {
			defer wg.Done()
			title := fmt.Sprintf("t%d", i+1)
			if _, err := st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{Title: &title}); err != nil {
				errs <- err
			}
		}(i)
		go func(i int) {
			defer wg.Done()
			p := i % 5
			if _, err := st.UpdateIssue(admin, iss.Identifier, UpdateIssueInput{Priority: &p}); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent update: %v", err)
	}
	got, err := st.GetIssue(iss.Identifier)
	if err != nil {
		t.Fatal(err)
	}
	if got.DueDate == "" || got.Title == "t0" {
		t.Fatalf("a concurrent patch was lost: due %q title %q", got.DueDate, got.Title)
	}
	acts, err := st.ListActivities(iss.ID)
	if err != nil {
		t.Fatal(err)
	}
	prev, last := "", ""
	for _, a := range acts {
		if a.Field != "due_date" {
			continue
		}
		if a.OldValue != prev {
			t.Fatalf("due_date activity chain broken: old %q after new %q", a.OldValue, prev)
		}
		prev, last = a.NewValue, a.NewValue
	}
	if last != got.DueDate {
		t.Fatalf("last due_date activity says %q, issue has %q", last, got.DueDate)
	}
}

// A database written by the previous build (no due_date column, existing
// issues) opens with this build through Open, and the old issues read,
// list, filter, export and take a due date.
func TestQADueDateOpenPreviousSchemaFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"one", "two"} {
		if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: title}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.db.Exec(`ALTER TABLE issues DROP COLUMN due_date`); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st, err = Open(path)
	if err != nil {
		t.Fatalf("open previous-schema db: %v", err)
	}
	defer st.Close()
	all, err := st.ListIssues(IssueFilter{ProjectRef: "DEV"})
	if err != nil || len(all) != 2 {
		t.Fatalf("list after migrate: %d, %v", len(all), err)
	}
	for _, it := range all {
		if it.DueDate != "" {
			t.Fatalf("old issue %s has due date %q", it.Identifier, it.DueDate)
		}
	}
	for q, want := range map[string]int{"no:due": 2, "has:due": 0, "is:overdue": 0} {
		f, _ := ParseIssueQuery(q)
		f.ProjectRef = "DEV"
		got, err := st.ListIssues(f)
		if err != nil || len(got) != want {
			t.Errorf("%s on migrated db: %d, %v; want %d", q, len(got), err, want)
		}
	}
	d := "2026-12-31"
	if up, err := st.UpdateIssue(admin.ID, "DEV-1", UpdateIssueInput{DueDate: &d}); err != nil || up.DueDate != d {
		t.Fatalf("set due date on old issue: %+v %v", up, err)
	}
	if _, err := st.ExportProjectJSON("DEV"); err != nil {
		t.Fatalf("export migrated project: %v", err)
	}
	// Opening again does not fail on the column that is now there.
	if err := st.migrate(); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}

// Export, through JSON bytes, then import: dates survive exactly,
// undated issues stay undated, and the field is absent rather than "" or null.
func TestQADueDateExportImportJSONBytes(t *testing.T) {
	st, admin := dueStore(t)
	dates := []string{"0000-01-01", "2024-02-29", "9999-12-31", ""}
	for i, d := range dates {
		if _, err := st.CreateIssue(admin, CreateIssueInput{ProjectRef: "DEV", Title: fmt.Sprintf("i%d", i), DueDate: d}); err != nil {
			t.Fatal(err)
		}
	}
	b, err := st.ExportProjectJSON("DEV")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	var generic map[string]any
	_ = json.Unmarshal(raw, &generic)
	for _, it := range generic["issues"].([]any) {
		m := it.(map[string]any)
		if m["title"] == "i3" {
			if _, ok := m["due_date"]; ok {
				t.Errorf("undated issue exported with due_date %v", m["due_date"])
			}
		}
	}
	var back ExportBundle
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	back.Project.Key, back.Project.Name = "CPY", "Copy"
	if _, err := st.ImportProjectJSON(admin, &back); err != nil {
		t.Fatal(err)
	}
	issues, _ := st.ListIssues(IssueFilter{ProjectRef: "CPY"})
	got := map[string]string{}
	for _, it := range issues {
		got[it.Title] = it.DueDate
	}
	for i, d := range dates {
		if got[fmt.Sprintf("i%d", i)] != d {
			t.Errorf("i%d: imported due %q, want %q", i, got[fmt.Sprintf("i%d", i)], d)
		}
	}
	// A second round trip gives the same bundle issues.
	b2, err := st.ExportProjectJSON("CPY")
	if err != nil {
		t.Fatal(err)
	}
	for i := range b.Issues {
		if b.Issues[i].DueDate != b2.Issues[i].DueDate {
			t.Errorf("issue %d: due %q after round trip, was %q", i, b2.Issues[i].DueDate, b.Issues[i].DueDate)
		}
	}
	// JSON null for due_date imports as no date.
	nb := []byte(`{"project":{"key":"NUL","name":"N"},"issues":[{"identifier":"NUL-1","title":"n","state":"Todo","state_category":"unstarted","priority":0,"due_date":null}]}`)
	var nbundle ExportBundle
	if err := json.Unmarshal(nb, &nbundle); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportProjectJSON(admin, &nbundle); err != nil {
		t.Fatalf("import with due_date null: %v", err)
	}
	// A whitespace-padded date in a bundle is refused before anything is made.
	wb := []byte(`{"project":{"key":"WSP","name":"W"},"issues":[{"identifier":"WSP-1","title":"ok","state":"Todo","state_category":"unstarted","priority":0},{"identifier":"WSP-2","title":"w","state":"Todo","state_category":"unstarted","priority":0,"due_date":" 2026-01-01"}]}`)
	var wbundle ExportBundle
	_ = json.Unmarshal(wb, &wbundle)
	if _, err := st.ImportProjectJSON(admin, &wbundle); !errors.Is(err, ErrValidation) {
		t.Fatalf("import with padded due date: err = %v, want ErrValidation", err)
	}
	if _, err := st.GetProject("WSP"); err == nil {
		t.Fatal("a bundle with a bad due date created its project")
	}
}

// Batch import: a bad date anywhere stops it before writes, real or dry;
// a rerun keeps the date edited in Velo.
func TestQADueDateBatchImportEdges(t *testing.T) {
	st, admin := dueStore(t)
	for _, d := range []string{"2026-12-31T00:00:00Z", "２０２６-１２-３１", "2026-02-29", " 2026-12-31"} {
		b := &ImportBatch{Source: "qa", Issues: []ImportIssue{
			{ExternalID: "A-1", Title: "fine", DueDate: "2026-01-01"},
			{ExternalID: "A-2", Title: "bad", DueDate: d},
		}}
		for _, dry := range []bool{true, false} {
			if _, err := st.ImportIssues(admin, "DEV", b, dry); !errors.Is(err, ErrValidation) {
				t.Errorf("due %q dry %v: err = %v, want ErrValidation", d, dry, err)
			}
		}
	}
	if all, _ := st.ListIssues(IssueFilter{ProjectRef: "DEV"}); len(all) != 0 {
		t.Fatalf("refused batches wrote %d issues", len(all))
	}
	b := &ImportBatch{Source: "qa", Issues: []ImportIssue{{ExternalID: "B-1", Title: "dated", DueDate: "2024-02-29"}}}
	if _, err := st.ImportIssues(admin, "DEV", b, true); err != nil {
		t.Fatal(err)
	}
	if all, _ := st.ListIssues(IssueFilter{ProjectRef: "DEV"}); len(all) != 0 {
		t.Fatalf("dry run wrote %d issues", len(all))
	}
	if _, err := st.ImportIssues(admin, "DEV", b, false); err != nil {
		t.Fatal(err)
	}
	edited := "2030-01-01"
	if _, err := st.UpdateIssue(admin, "DEV-1", UpdateIssueInput{DueDate: &edited}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ImportIssues(admin, "DEV", b, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetIssue("DEV-1"); got.DueDate != edited {
		t.Fatalf("rerun replaced the edited due date with %q", got.DueDate)
	}
}
