package db

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// qaLabelNames returns the label names of an issue in list order.
func qaSumLabels(it Issue) string {
	names := make([]string, len(it.Labels))
	for i, l := range it.Labels {
		names[i] = l.Name
	}
	return strings.Join(names, ",")
}

// QA gap 9: issue IDs are passed to json_each as one JSON array, so IDs with
// quotes, backslashes, brackets, Unicode, digits only or spaces must all
// still find their labels (an ID that JSON-escapes wrongly would lose them).
func TestQAHydrateLabelsOddIDs(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	p, err := st.CreateProject("ODD", "Odd", "")
	if err != nil {
		t.Fatal(err)
	}
	states, _ := st.ListWorkflowStates(p.ID)
	la, _ := st.CreateLabel(p.ID, "alpha", "#f00")
	lb, _ := st.CreateLabel(p.ID, "beta", "#0f0")
	ids := []string{
		`a"b`, `it's`, `back\slash`, `[1,2]`, `123`, `0.5`, ` lead space`, `trail `,
		`lỗi-đăng-nhập`, `日本`, "emoji-\U0001F600", `{"k":1}`, `null`, `true`, `a,b`, "tab\tid", "nl\nid",
		`%_like`, `<script>`,
	}
	now := time.Now().UTC()
	for i, id := range ids {
		if _, err := st.DB().Exec(`INSERT INTO issues (id, project_id, number, identifier, title, description, state_id, creator_id, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, 'body', ?, ?, ?, ?)`, id, p.ID, i+1, fmt.Sprintf("ODD-%d", i+1), "t", states[0].ID, admin.ID, now, now); err != nil {
			t.Fatalf("insert %q: %v", id, err)
		}
		// Even positions get both labels, odd ones only beta.
		if _, err := st.DB().Exec(`INSERT INTO issue_labels (issue_id, label_id) VALUES (?, ?)`, id, lb.ID); err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			if _, err := st.DB().Exec(`INSERT INTO issue_labels (issue_id, label_id) VALUES (?, ?)`, id, la.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	// One issue without labels next to them.
	if _, err := st.DB().Exec(`UPDATE projects SET issue_seq = ? WHERE id = ?`, len(ids), p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "ODD", Title: "plain"}); err != nil {
		t.Fatal(err)
	}
	for _, noDesc := range []bool{false, true} {
		list, err := st.ListIssues(IssueFilter{ProjectRef: "ODD", NoDescription: noDesc})
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != len(ids)+1 {
			t.Fatalf("want %d issues, got %d", len(ids)+1, len(list))
		}
		pos := map[string]int{}
		for i, id := range ids {
			pos[id] = i
		}
		for _, it := range list {
			i, ok := pos[it.ID]
			want := ""
			switch {
			case !ok:
				want = "" // the plain issue
			case i%2 == 0:
				want = "alpha,beta"
			default:
				want = "beta"
			}
			if got := qaSumLabels(it); got != want {
				t.Errorf("noDesc=%v id %q: labels %q, want %q", noDesc, it.ID, got, want)
			}
			if it.Labels == nil {
				t.Errorf("id %q: labels is nil, want an empty list (JSON [] not null)", it.ID)
			}
		}
	}
	// GetIssue goes through the same hydrateLabels with one ID.
	for i, id := range ids {
		it, err := st.GetIssue(fmt.Sprintf("ODD-%d", i+1))
		if err != nil {
			t.Fatalf("get %q: %v", id, err)
		}
		want := "beta"
		if i%2 == 0 {
			want = "alpha,beta"
		}
		if it.ID != id {
			t.Fatalf("ODD-%d has id %q, want %q", i+1, it.ID, id)
		}
		if got := qaSumLabels(*it); got != want {
			t.Errorf("GetIssue %q: labels %q, want %q", id, got, want)
		}
	}
}

// QA gap 9: more than 32766 issues spread over two projects, listed with no
// project filter (as a token for every project does), each with its own
// labels; then labels and issues deleted. Labels must stay correct for every
// issue, and a label of one project never shows on the other's issues.
func TestQAListIssuesManyAcrossProjectsWithDeletes(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	type proj struct {
		key       string
		id, state string
		a, b      *Label
	}
	var ps []proj
	for _, key := range []string{"AAA", "BBB"} {
		p, err := st.CreateProject(key, key, "")
		if err != nil {
			t.Fatal(err)
		}
		states, _ := st.ListWorkflowStates(p.ID)
		a, err := st.CreateLabel(p.ID, "qa-a", "#f00")
		if err != nil {
			t.Fatal(err)
		}
		b, err := st.CreateLabel(p.ID, "qa-b", "#0f0")
		if err != nil {
			t.Fatal(err)
		}
		ps = append(ps, proj{key, p.ID, states[0].ID, a, b})
	}
	const per = 16500 // 33000 in all: over 32766, small enough for -race
	tx, err := st.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	ins, _ := tx.Prepare(`INSERT INTO issues (id, project_id, number, identifier, title, description, state_id, creator_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, 't', 'long description', ?, ?, ?, ?)`)
	lab, _ := tx.Prepare(`INSERT INTO issue_labels (issue_id, label_id) VALUES (?, ?)`)
	now := time.Now().UTC()
	for _, p := range ps {
		for i := 1; i <= per; i++ {
			id := fmt.Sprintf("%s-id-%d", p.key, i)
			if _, err := ins.Exec(id, p.id, i, fmt.Sprintf("%s-%d", p.key, i), p.state, admin.ID, now, now); err != nil {
				t.Fatal(err)
			}
			// i%3==0: a and b; i%3==1: a; i%3==2: none.
			if i%3 != 2 {
				if _, err := lab.Exec(id, p.a.ID); err != nil {
					t.Fatal(err)
				}
			}
			if i%3 == 0 {
				if _, err := lab.Exec(id, p.b.ID); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	check := func(stage string, wantN int, want func(key string, i int) string) {
		t.Helper()
		list, err := st.ListIssues(IssueFilter{NoDescription: true})
		if err != nil {
			t.Fatalf("%s: list: %v", stage, err)
		}
		if len(list) != wantN {
			t.Fatalf("%s: want %d issues, got %d", stage, wantN, len(list))
		}
		bad := 0
		for _, it := range list {
			if it.Description != "" {
				t.Fatalf("%s: summary list has description %q", stage, it.Description)
			}
			var i int
			fmt.Sscanf(it.Identifier[strings.Index(it.Identifier, "-")+1:], "%d", &i)
			if got, w := qaSumLabels(it), want(it.ProjectKey, i); got != w {
				if bad++; bad < 5 {
					t.Errorf("%s: %s labels %q, want %q", stage, it.Identifier, got, w)
				}
			}
			for _, l := range it.Labels {
				if l.ProjectID != it.ProjectID {
					t.Fatalf("%s: %s shows label %s of project %s", stage, it.Identifier, l.Name, l.ProjectID)
				}
			}
		}
		if bad > 0 {
			t.Fatalf("%s: %d issues with wrong labels", stage, bad)
		}
	}
	base := func(_ string, i int) string {
		switch i % 3 {
		case 0:
			return "qa-a,qa-b"
		case 1:
			return "qa-a"
		}
		return ""
	}
	check("initial", 2*per, base)

	// Delete label qa-a of AAA and a handful of issues of BBB.
	if err := st.DeleteLabel(ps[0].a.ID); err != nil {
		t.Fatal(err)
	}
	gone := map[int]bool{}
	for _, i := range []int{1, 2, 3, 300, per} {
		if _, err := st.DeleteIssue(fmt.Sprintf("BBB-%d", i)); err != nil {
			t.Fatal(err)
		}
		gone[i] = true
	}
	check("after deletes", 2*per-len(gone), func(key string, i int) string {
		if key == "BBB" && gone[i] {
			t.Fatalf("deleted issue BBB-%d still listed", i)
		}
		if key == "AAA" {
			if i%3 == 0 {
				return "qa-b"
			}
			return ""
		}
		return base(key, i)
	})
}

// QA: summary changes only the description, never which issues match or in
// what order, for each filter; free text still searches descriptions.
func TestQANoDescriptionKeepsFiltersAndSearch(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	p, _ := st.CreateProject("DEV", "Dev", "")
	if _, err := st.CreateProject("OPS", "Ops", ""); err != nil {
		t.Fatal(err)
	}
	cy, err := st.CreateCycle(p.ID, "Sprint 1", "", "", "", "active")
	if err != nil {
		t.Fatal(err)
	}
	mk := func(proj, title, desc string, in CreateIssueInput) *Issue {
		in.ProjectRef, in.Title, in.Description = proj, title, desc
		it, err := st.CreateIssue(admin.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	a := mk("DEV", "alpha", "zebra crossing", CreateIssueInput{Priority: 3, AssigneeID: admin.ID, CycleID: cy.ID, LabelIDs: []string{"bug"}})
	mk("DEV", "beta", "zebra stripes", CreateIssueInput{LabelIDs: []string{"bug", "feature"}, ParentRef: a.Identifier})
	mk("DEV", "gamma", "nothing here", CreateIssueInput{})
	mk("OPS", "ops", "zebra ops", CreateIssueInput{LabelIDs: []string{"bug"}})

	prio := 3
	filters := map[string]IssueFilter{
		"all":         {},
		"project":     {ProjectRef: "DEV"},
		"fts desc":    {Query: "zebra"},
		"fts project": {ProjectRef: "DEV", Query: "zebr"},
		"label":       {LabelID: "bug"},
		"labels":      {Labels: []string{"bug", "feature"}},
		"assignee":    {AssigneeID: admin.ID},
		"no assignee": {AssigneeID: "none"},
		"cycle":       {CycleID: "Sprint 1"},
		"no cycle":    {CycleID: "none"},
		"priority":    {Priority: &prio, PriorityOp: ">="},
		"parent":      {ParentID: a.Identifier},
		"root":        {ParentID: "root"},
		"open":        {Status: "open"},
		"unblocked":   {Unblocked: true},
		"limit":       {Limit: 2},
		"restricted":  {ProjectIDs: []string{p.ID}},
		"restr none":  {ProjectIDs: []string{}},
		"identifier":  {Query: "DEV-1"},
	}
	names := make([]string, 0, len(filters))
	for n := range filters {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		f := filters[name]
		full, err := st.ListIssues(f)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		f.NoDescription = true
		short, err := st.ListIssues(f)
		if err != nil {
			t.Fatalf("%s summary: %v", name, err)
		}
		if len(full) != len(short) {
			t.Fatalf("%s: %d issues, %d with summary", name, len(full), len(short))
		}
		for i := range full {
			if short[i].Description != "" {
				t.Errorf("%s: %s description %q in summary", name, short[i].Identifier, short[i].Description)
			}
			want := full[i]
			want.Description = ""
			if fmt.Sprintf("%+v", want) != fmt.Sprintf("%+v", short[i]) {
				t.Errorf("%s: row %d differs beyond description:\nfull    %+v\nsummary %+v", name, i, want, short[i])
			}
		}
	}
	// The fts query on descriptions really matched something.
	if l, _ := st.ListIssues(IssueFilter{Query: "zebra", NoDescription: true}); len(l) != 3 {
		t.Fatalf("zebra in descriptions: want 3 issues, got %d", len(l))
	}
}

// QA: lists, with and without descriptions, while other goroutines create,
// relabel and delete issues and labels. Every list must succeed and every
// label shown must belong to the issue's project. Run with -race.
func TestQAListIssuesDuringConcurrentWrites(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	p, _ := st.CreateProject("DEV", "Dev", "")
	for i := 0; i < 20; i++ {
		if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: fmt.Sprint("seed ", i), Description: "d", LabelIDs: []string{"bug"}}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errc := make(chan error, 100)
	done := make(chan struct{})
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 25; i++ {
				it, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: fmt.Sprintf("w%d-%d", w, i), Description: "x", LabelIDs: []string{"feature"}})
				if err != nil {
					errc <- err
					return
				}
				labels := []string{"bug", "chore"}
				if _, err := st.UpdateIssue(admin.ID, it.Identifier, UpdateIssueInput{LabelIDs: &labels}); err != nil {
					errc <- err
					return
				}
				if i%3 == 0 {
					if _, err := st.DeleteIssue(it.Identifier); err != nil {
						errc <- err
						return
					}
				}
				if w == 0 && i%5 == 0 {
					l, err := st.CreateLabel(p.ID, fmt.Sprintf("tmp-%d", i), "#000")
					if err != nil {
						errc <- err
						return
					}
					if err := st.DeleteLabel(l.ID); err != nil {
						errc <- err
						return
					}
				}
			}
		}(w)
	}
	var lists sync.WaitGroup
	for r := 0; r < 2; r++ {
		lists.Add(1)
		go func(r int) {
			defer lists.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				list, err := st.ListIssues(IssueFilter{ProjectRef: "DEV", NoDescription: r == 0})
				if err != nil {
					errc <- fmt.Errorf("list: %w", err)
					return
				}
				for _, it := range list {
					if r == 0 && it.Description != "" {
						errc <- errors.New("summary list returned a description")
						return
					}
					for _, l := range it.Labels {
						if l.ProjectID != p.ID {
							errc <- fmt.Errorf("%s has label of project %s", it.Identifier, l.ProjectID)
							return
						}
					}
				}
			}
		}(r)
	}
	wg.Wait()
	close(done)
	lists.Wait()
	close(errc)
	for err := range errc {
		t.Error(err)
	}
	// Once quiet, the summary list matches the full one label for label.
	full, _ := st.ListIssues(IssueFilter{ProjectRef: "DEV"})
	short, _ := st.ListIssues(IssueFilter{ProjectRef: "DEV", NoDescription: true})
	if len(full) != len(short) {
		t.Fatalf("full %d, summary %d", len(full), len(short))
	}
	for i := range full {
		if qaSumLabels(full[i]) != qaSumLabels(short[i]) {
			t.Fatalf("%s: labels %q vs %q", full[i].Identifier, qaSumLabels(full[i]), qaSumLabels(short[i]))
		}
	}
}
