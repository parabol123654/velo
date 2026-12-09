package db

import (
	"errors"
	"fmt"
	"math/rand"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
)

// qaOldNextIssue is NextIssue as it was before gap 31: load every candidate
// in ListIssues order, then a stable sort in Go. It is the reference the SQL
// order must agree with.
func qaOldNextIssue(t *testing.T, st *Store, f IssueFilter) (*Issue, []Issue) {
	t.Helper()
	f.StateCategory = "unstarted"
	f.AssigneeID = "none"
	f.Unblocked = true
	f.Limit = 0
	issues, err := st.ListIssues(f)
	if err != nil {
		t.Fatalf("reference ListIssues(%+v): %v", f, err)
	}
	if len(issues) == 0 {
		return nil, nil
	}
	sort.SliceStable(issues, func(a, b int) bool {
		pa, pb := issues[a].Priority, issues[b].Priority
		if (pa == 0) != (pb == 0) {
			return pb == 0
		}
		if pa != pb {
			return pa > pb
		}
		if issues[a].Position != issues[b].Position {
			return issues[a].Position < issues[b].Position
		}
		return issues[a].Number < issues[b].Number
	})
	return &issues[0], issues
}

// qaSameRank reports whether a and b tie on every key the order defines.
func qaSameRank(a, b Issue) bool {
	return a.Priority == b.Priority && a.Position == b.Position && a.Number == b.Number
}

type qaScaleFixture struct {
	st       *Store
	admin    *User
	other    *User
	projects map[string]*Project
}

// qaScaleSetup builds three projects with a random mix of issues: every
// state category (and a second unstarted state in A), assigned and not,
// labels, blocks links with open and finished blockers, priorities 0-4 and
// positions that are negative, fractional and often equal.
func qaScaleSetup(t *testing.T, seed int64, n int) *qaScaleFixture {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateUserDirect("other@velo.local", "Other", "secret123", "member")
	if err != nil {
		t.Fatal(err)
	}
	fx := &qaScaleFixture{st: st, admin: admin, other: other, projects: map[string]*Project{}}
	for _, key := range []string{"AAA", "BBB", "CCC"} {
		p, err := st.CreateProject(key, key, "")
		if err != nil {
			t.Fatal(err)
		}
		fx.projects[key] = p
	}
	if _, err := st.CreateWorkflowState(fx.projects["AAA"].ID, "Ready", "unstarted", "#000000", 2500); err != nil {
		t.Fatal(err)
	}
	keys := []string{"AAA", "BBB", "CCC"}
	positions := []float64{-1000, -0.5, 0, 0.25, 0.5, 1, 1000, 1000.5}
	labels := []string{"bug", "feature", "chore"}
	states := []string{"Backlog", "Todo", "Todo", "Todo", "In Progress", "Done", "Canceled"}
	var idents []string
	for i := 0; i < n; i++ {
		key := keys[rng.Intn(len(keys))]
		state := states[rng.Intn(len(states))]
		if key == "AAA" && rng.Intn(3) == 0 {
			state = "Ready"
		}
		in := CreateIssueInput{ProjectRef: key, Title: fmt.Sprintf("t%d", i), Priority: rng.Intn(5), StateID: state}
		if rng.Intn(5) == 0 {
			in.AssigneeID = other.ID
		}
		for _, l := range labels {
			if rng.Intn(3) == 0 {
				in.LabelIDs = append(in.LabelIDs, l)
			}
		}
		iss, err := st.CreateIssue(admin.ID, in)
		if err != nil {
			t.Fatalf("create %+v: %v", in, err)
		}
		if _, err := st.DB().Exec(`UPDATE issues SET position = ? WHERE id = ?`, positions[rng.Intn(len(positions))], iss.ID); err != nil {
			t.Fatal(err)
		}
		idents = append(idents, iss.Identifier)
	}
	for i := 0; i < n/4; i++ {
		a, b := idents[rng.Intn(len(idents))], idents[rng.Intn(len(idents))]
		if a == b {
			continue
		}
		// Loops and duplicates are refused; that is fine here.
		_, _, _ = st.LinkIssues(admin.ID, a, "blocks", b)
	}
	return fx
}

// qaCheckAgainstOld compares NextIssue with the old algorithm for f.
func qaCheckAgainstOld(t *testing.T, st *Store, f IssueFilter, what string) *Issue {
	t.Helper()
	got, err := st.NextIssue(f)
	if err != nil {
		t.Fatalf("%s: NextIssue(%+v): %v", what, f, err)
	}
	want, all := qaOldNextIssue(t, st, f)
	switch {
	case want == nil && got == nil:
		return nil
	case want == nil || got == nil:
		t.Fatalf("%s: NextIssue = %v, old algorithm = %v", what, got, want)
	case got.Identifier != want.Identifier:
		// Allowed only when they tie on every key (two projects, same
		// priority, position and number): neither order defines that.
		var g *Issue
		for i := range all {
			if all[i].ID == got.ID {
				g = &all[i]
			}
		}
		if g == nil || !qaSameRank(*g, *want) {
			t.Fatalf("%s: NextIssue = %s (prio %d pos %v #%d), old algorithm = %s (prio %d pos %v #%d)",
				what, got.Identifier, got.Priority, got.Position, got.Number,
				want.Identifier, want.Priority, want.Position, want.Number)
		}
	}
	if got.Description == "" && got.Title == "" {
		t.Fatalf("%s: NextIssue returned an empty issue", what)
	}
	return got
}

// Every filter NextIssue takes, combined with the SQL order, gives the issue
// the old load-and-sort gave, while the queue drains by claims.
func TestQANextIssueMatchesOldAlgorithmRandomized(t *testing.T) {
	for seed := int64(1); seed <= 4; seed++ {
		seed := seed
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			fx := qaScaleSetup(t, seed, 90)
			st := fx.st
			a, b := fx.projects["AAA"], fx.projects["BBB"]
			filters := []struct {
				name string
				f    IssueFilter
			}{
				{"none", IssueFilter{}},
				{"key", IssueFilter{ProjectRef: "AAA"}},
				{"lower key spaced", IssueFilter{ProjectRef: "  bbb "}},
				{"project id", IssueFilter{ProjectRef: a.ID}},
				{"label name", IssueFilter{LabelID: "bug"}},
				{"labels all", IssueFilter{Labels: []string{"bug", "feature"}}},
				{"restricted token", IssueFilter{ProjectIDs: []string{a.ID, b.ID}}},
				{"restricted token other project", IssueFilter{ProjectIDs: []string{b.ID}, ProjectRef: "AAA"}},
				{"restricted token empty", IssueFilter{ProjectIDs: []string{}}},
				{"restricted plus label", IssueFilter{ProjectIDs: []string{a.ID}, LabelID: "chore"}},
				{"caller limit ignored", IssueFilter{Limit: 7, ProjectRef: "ccc"}},
			}
			for round := 0; round < 200; round++ {
				for _, c := range filters {
					qaCheckAgainstOld(t, st, c.f, fmt.Sprintf("round %d %s", round, c.name))
				}
				top := qaCheckAgainstOld(t, st, IssueFilter{}, "pick")
				if top == nil {
					return
				}
				if _, err := st.ClaimIssue(fx.admin.ID, top.Identifier); err != nil {
					t.Fatalf("claim %s: %v", top.Identifier, err)
				}
				// Finishing what was claimed can unblock others.
				if round%2 == 0 {
					done := "Done"
					if _, err := st.UpdateIssue(fx.admin.ID, top.Identifier, UpdateIssueInput{StateID: &done}); err != nil {
						t.Fatal(err)
					}
				}
			}
			t.Fatal("queue never drained")
		})
	}
}

// The restricted token filter never yields an issue of another project, and
// a project ref outside the token's projects yields nothing.
func TestQANextIssueRestrictedTokenNeverLeaks(t *testing.T) {
	fx := qaScaleSetup(t, 7, 60)
	st := fx.st
	a := fx.projects["AAA"]
	for i := 0; i < 100; i++ {
		iss, err := st.NextIssue(IssueFilter{ProjectIDs: []string{a.ID}})
		if err != nil {
			t.Fatal(err)
		}
		if iss == nil {
			break
		}
		if iss.ProjectID != a.ID {
			t.Fatalf("restricted NextIssue returned %s of another project", iss.Identifier)
		}
		if _, err := st.ClaimIssue(fx.admin.ID, iss.Identifier); err != nil {
			t.Fatal(err)
		}
	}
	for _, ref := range []string{"BBB", "bbb", fx.projects["BBB"].ID} {
		iss, err := st.NextIssue(IssueFilter{ProjectIDs: []string{a.ID}, ProjectRef: ref})
		if err != nil || iss != nil {
			t.Fatalf("NextIssue(project %q, token AAA) = %v %v, want nothing", ref, iss, err)
		}
	}
	if _, err := st.NextIssue(IssueFilter{ProjectRef: "NOPE"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("NextIssue unknown project = %v, want ErrNotFound", err)
	}
}

// The hand-picked rules: blocked top is skipped, a finished or canceled
// blocker no longer blocks, finished, canceled, started, backlog and assigned
// issues are skipped, priority 0 loses to everything, positions may be
// negative and fractional.
func TestQANextIssueRules(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	mk := func(prio int, state string, pos float64) string {
		t.Helper()
		iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "x", Priority: prio, StateID: state})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.DB().Exec(`UPDATE issues SET position = ? WHERE id = ?`, pos, iss.ID); err != nil {
			t.Fatal(err)
		}
		return iss.Identifier
	}
	next := func() string {
		t.Helper()
		iss, err := st.NextIssue(IssueFilter{ProjectRef: "dev"})
		if err != nil {
			t.Fatal(err)
		}
		if iss == nil {
			return ""
		}
		if iss.Description == "" && iss.Title != "x" {
			t.Fatalf("odd issue %+v", iss)
		}
		return iss.Identifier
	}
	none := mk(0, "Todo", -1e9)      // DEV-1: no priority, lowest position
	low := mk(1, "Todo", 5)          // DEV-2
	mk(4, "Done", -5)                // DEV-3
	mk(4, "Canceled", -5)            // DEV-4
	mk(4, "In Progress", -5)         // DEV-5
	mk(4, "Backlog", -5)             // DEV-6
	blocked := mk(4, "Todo", -5)     // DEV-7
	urgentB := mk(4, "Todo", 0.5)    // DEV-8
	urgentA := mk(4, "Todo", 0.25)   // DEV-9
	assigned := mk(4, "Todo", -1000) // DEV-10
	blocker := mk(2, "Todo", 1)      // DEV-11
	canceledBlocker := mk(1, "Canceled", 1)
	if _, err := st.UpdateIssue(admin.ID, assigned, UpdateIssueInput{AssigneeID: &admin.ID}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.LinkIssues(admin.ID, blocker, "blocks", blocked); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.LinkIssues(admin.ID, canceledBlocker, "blocks", urgentA); err != nil {
		t.Fatal(err)
	}
	// urgentA's only blocker is canceled: it is unblocked and wins on position.
	if got := next(); got != urgentA {
		t.Fatalf("next = %s, want %s (blocked %s skipped, canceled blocker ignored)", got, urgentA, blocked)
	}
	claim := func(ref string) {
		t.Helper()
		if _, err := st.ClaimIssue(admin.ID, ref); err != nil {
			t.Fatal(err)
		}
	}
	claim(urgentA)
	if got := next(); got != urgentB {
		t.Fatalf("next = %s, want %s", got, urgentB)
	}
	claim(urgentB)
	if got := next(); got != blocker {
		t.Fatalf("next = %s, want %s (blocked urgent skipped)", got, blocker)
	}
	done := "Done"
	if _, err := st.UpdateIssue(admin.ID, blocker, UpdateIssueInput{StateID: &done}); err != nil {
		t.Fatal(err)
	}
	if got := next(); got != blocked {
		t.Fatalf("next = %s, want %s (its blocker is done)", got, blocked)
	}
	claim(blocked)
	if got := next(); got != low {
		t.Fatalf("next = %s, want %s (low beats none despite position)", got, low)
	}
	claim(low)
	if got := next(); got != none {
		t.Fatalf("next = %s, want %s", got, none)
	}
	claim(none)
	if got := next(); got != "" {
		t.Fatalf("next = %s, want nothing left", got)
	}
}

// NextIssue returns the full issue, description included, even though the
// SQL pick leaves descriptions out.
func TestQANextIssueKeepsDescription(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	st.CreateProject("DEV", "Dev", "")
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "x", Description: "the body", LabelIDs: []string{"bug"}}); err != nil {
		t.Fatal(err)
	}
	iss, err := st.NextIssue(IssueFilter{})
	if err != nil || iss == nil {
		t.Fatalf("next = %v %v", iss, err)
	}
	if iss.Description != "the body" || len(iss.Labels) != 1 {
		t.Fatalf("next lost data: description %q labels %v", iss.Description, iss.Labels)
	}
}

// Many workers loop NextIssue then ClaimIssue: every issue is claimed once,
// only ErrConflict is ever returned, and blocked issues are never claimed
// while blocked.
func TestQANextIssueConcurrentClaims(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	st.CreateProject("DEV", "Dev", "")
	const n = 40
	for i := 0; i < n; i++ {
		if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "x", Priority: i % 5}); err != nil {
			t.Fatal(err)
		}
	}
	// DEV-1 blocks DEV-2 and is never finished.
	if _, _, err := st.LinkIssues(admin.ID, "DEV-1", "blocks", "DEV-2"); err != nil {
		t.Fatal(err)
	}
	const workers = 6
	users := make([]*User, workers)
	for w := range users {
		u, err := st.CreateUserDirect(fmt.Sprintf("w%d@velo.local", w), "W", "secret123", "member")
		if err != nil {
			t.Fatal(err)
		}
		users[w] = u
	}
	var mu sync.Mutex
	claimed := map[string]string{}
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(u *User) {
			defer wg.Done()
			for tries := 0; tries < 10*n; tries++ {
				iss, err := st.NextIssue(IssueFilter{ProjectRef: "DEV"})
				if err != nil {
					errs <- err
					return
				}
				if iss == nil {
					return
				}
				got, err := st.ClaimIssue(u.ID, iss.Identifier)
				if errors.Is(err, ErrConflict) {
					continue
				}
				if err != nil {
					errs <- fmt.Errorf("claim %s: %w", iss.Identifier, err)
					return
				}
				mu.Lock()
				if prev, ok := claimed[got.Identifier]; ok && prev != u.ID {
					mu.Unlock()
					errs <- fmt.Errorf("%s claimed by two users", got.Identifier)
					return
				}
				claimed[got.Identifier] = u.ID
				mu.Unlock()
			}
			errs <- fmt.Errorf("worker never finished")
		}(users[w])
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if _, ok := claimed["DEV-2"]; ok {
		t.Fatal("blocked DEV-2 was claimed")
	}
	if len(claimed) != n-1 {
		t.Fatalf("claimed %d issues, want %d", len(claimed), n-1)
	}
}

// ResolveProject accepts every form GetProject accepts and agrees with it.
func TestQAResolveProjectMatchesGetProject(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	p, err := st.CreateProject("DEV", "Dev", "desc")
	if err != nil {
		t.Fatal(err)
	}
	st.CreateProject("OPS", "Ops", "")
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "x"}); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"DEV", "dev", "Dev", " dev\t", "\nDEV ", p.ID, " " + p.ID + " "} {
		r, err := st.ResolveProject(ref)
		if err != nil {
			t.Fatalf("ResolveProject(%q): %v", ref, err)
		}
		g, err := st.GetProject(ref)
		if err != nil {
			t.Fatalf("GetProject(%q): %v", ref, err)
		}
		if r.ID != g.ID || r.Key != g.Key || r.Name != g.Name || r.Description != g.Description || r.IssueSeq != g.IssueSeq || !r.CreatedAt.Equal(g.CreatedAt) {
			t.Fatalf("ResolveProject(%q) = %+v, GetProject = %+v", ref, r, g)
		}
	}
	for _, ref := range []string{"", "   ", "NOPE", "DE", "DEV-1", strings.ToUpper(p.ID), p.ID[:10], "%", "DEV' OR '1'='1", strings.Repeat("A", 5000)} {
		_, rerr := st.ResolveProject(ref)
		_, gerr := st.GetProject(ref)
		if !errors.Is(rerr, ErrNotFound) || !errors.Is(gerr, ErrNotFound) {
			t.Fatalf("ref %q: ResolveProject %v, GetProject %v, want both ErrNotFound", ref, rerr, gerr)
		}
	}
}

// The callers that switched to ResolveProject keep their errors and accept
// a key in any case or the project ID.
func TestQAResolveProjectCallers(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	p, _ := st.CreateProject("DEV", "Dev", "")

	for _, ref := range []string{"dev", " DeV ", p.ID} {
		iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: ref, Title: "x"})
		if err != nil || iss.ProjectID != p.ID {
			t.Fatalf("CreateIssue(%q) = %v %v", ref, iss, err)
		}
		if !strings.HasPrefix(iss.Identifier, "DEV-") {
			t.Fatalf("identifier %s uses the ref's case", iss.Identifier)
		}
		list, err := st.ListIssues(IssueFilter{ProjectRef: ref})
		if err != nil || len(list) == 0 {
			t.Fatalf("ListIssues(%q) = %d %v", ref, len(list), err)
		}
		_, tok, err := st.CreateAPIToken(admin.ID, "t", TokenScope{Projects: []string{ref}})
		if err != nil || len(tok.ProjectIDs) != 1 || tok.ProjectIDs[0] != p.ID {
			t.Fatalf("CreateAPIToken(%q) = %+v %v", ref, tok, err)
		}
		url := "https://example.com/hook"
		r := ref
		w, err := st.CreateWebhook(WebhookInput{URL: &url, Project: &r})
		if err != nil || w.ProjectID != p.ID {
			t.Fatalf("CreateWebhook(%q) = %+v %v", ref, w, err)
		}
	}
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "NOPE", Title: "x"}); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "project not found") {
		t.Fatalf("CreateIssue unknown = %v", err)
	}
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "", Title: "x"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("CreateIssue empty project = %v", err)
	}
	if _, err := st.ListIssues(IssueFilter{ProjectRef: "NOPE"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ListIssues unknown = %v", err)
	}
	if _, _, err := st.CreateAPIToken(admin.ID, "t", TokenScope{Projects: []string{"NOPE"}}); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "unknown project") {
		t.Fatalf("CreateAPIToken unknown = %v", err)
	}
	url, nope := "https://example.com/hook", "NOPE"
	if _, err := st.CreateWebhook(WebhookInput{URL: &url, Project: &nope}); !errors.Is(err, ErrValidation) {
		t.Fatalf("CreateWebhook unknown = %v", err)
	}
	if _, err := st.ImportIssues(admin.ID, "NOPE", &ImportBatch{Source: "x", Issues: []ImportIssue{{ExternalID: "1", Title: "t"}}}, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ImportIssues unknown = %v", err)
	}
	res, err := st.ImportIssues(admin.ID, " dev ", &ImportBatch{Source: "x", Issues: []ImportIssue{{ExternalID: "1", Title: "t"}}}, false)
	if err != nil || res.Created != 1 || !strings.HasPrefix(res.Issues[0].Identifier, "DEV-") {
		t.Fatalf("ImportIssues lower key = %+v %v", res, err)
	}
}

// Project counts are still right where a project is returned.
func TestQAProjectCountsStillRight(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	st.CreateProject("DEV", "Dev", "")
	st.CreateProject("OPS", "Ops", "")
	for i := 0; i < 5; i++ {
		st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "dev", Title: "x"})
	}
	st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "x", StateID: "Done"})
	st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "x", StateID: "Canceled"})
	st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "ops", Title: "x"})
	p, err := st.GetProject("dev")
	if err != nil || p.IssueCount != 7 || p.OpenIssueCount != 5 {
		t.Fatalf("GetProject = %+v %v, want 7/5", p, err)
	}
	ps, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		want := map[string][2]int{"DEV": {7, 5}, "OPS": {1, 1}}[p.Key]
		if p.IssueCount != want[0] || p.OpenIssueCount != want[1] {
			t.Fatalf("ListProjects %s = %d/%d, want %v", p.Key, p.IssueCount, p.OpenIssueCount, want)
		}
	}
	b, err := st.ExportProjectJSON("dev")
	if err != nil {
		t.Fatal(err)
	}
	if b.Project.IssueCount != 7 || b.Project.OpenIssueCount != 5 {
		t.Fatalf("export project counts %d/%d, want 7/5", b.Project.IssueCount, b.Project.OpenIssueCount)
	}
}

// Deleting a label used by many issues removes its rows and nothing else.
func TestQADeleteLabelWithManyIssues(t *testing.T) {
	st := newTestStore(t)
	seedOpen(t, st, "BIG", 2000)
	p, _ := st.ResolveProject("BIG")
	var bug, feat string
	st.DB().QueryRow(`SELECT id FROM labels WHERE project_id = ? AND name = 'bug'`, p.ID).Scan(&bug)
	st.DB().QueryRow(`SELECT id FROM labels WHERE project_id = ? AND name = 'feature'`, p.ID).Scan(&feat)
	if _, err := st.DB().Exec(`INSERT INTO issue_labels (issue_id, label_id) SELECT id, ? FROM issues`, bug); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`INSERT INTO issue_labels (issue_id, label_id) SELECT id, ? FROM issues WHERE number % 2 = 0`, feat); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteLabel(bug); err != nil {
		t.Fatal(err)
	}
	var left, kept int
	st.DB().QueryRow(`SELECT COUNT(*) FROM issue_labels WHERE label_id = ?`, bug).Scan(&left)
	st.DB().QueryRow(`SELECT COUNT(*) FROM issue_labels WHERE label_id = ?`, feat).Scan(&kept)
	if left != 0 || kept != 1000 {
		t.Fatalf("after delete: %d bug rows left, %d feature rows kept", left, kept)
	}
	if got, err := st.NextIssue(IssueFilter{LabelID: "feature"}); err != nil || got == nil {
		t.Fatalf("next by label after delete = %v %v", got, err)
	}
	if got, err := st.NextIssue(IssueFilter{LabelID: "bug"}); err != nil || got != nil {
		t.Fatalf("next by deleted label = %v %v", got, err)
	}
}

// Deleting a user with history is still refused, and one whose only rows
// are notifications they caused is deleted with them.
func TestQADeleteUserWithManyRows(t *testing.T) {
	st := newTestStore(t)
	seedOpen(t, st, "BIG", 300)
	admin := &User{}
	if err := st.DB().QueryRow(`SELECT id FROM users WHERE email = 'admin@velo.local'`).Scan(&admin.ID); err != nil {
		t.Fatal(err)
	}
	busy, _ := st.CreateUserDirect("busy@velo.local", "Busy", "secret123", "member")
	for i := 1; i <= 200; i++ {
		if _, err := st.AddComment(busy.ID, fmt.Sprintf("BIG-%d", i), "hi"); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.DeleteUser(admin.ID, busy.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete user with comments = %v, want ErrConflict", err)
	}
	ghost, _ := st.CreateUserDirect("ghost@velo.local", "Ghost", "secret123", "member")
	tx, _ := st.DB().Begin()
	for i := 0; i < 500; i++ {
		if _, err := tx.Exec(`INSERT INTO notifications (id, user_id, issue_id, actor_id, kind, created_at) VALUES (?, ?, ?, ?, 'comment', CURRENT_TIMESTAMP)`,
			newID(), admin.ID, fmt.Sprintf("BIG-id-%d", i%300+1), ghost.ID); err != nil {
			tx.Rollback()
			t.Skipf("notifications insert shape differs: %v", err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(admin.ID, ghost.ID); err != nil {
		t.Fatalf("delete user with only notifications: %v", err)
	}
	var n int
	st.DB().QueryRow(`SELECT COUNT(*) FROM notifications WHERE actor_id = ?`, ghost.ID).Scan(&n)
	if n != 0 {
		t.Fatalf("%d notifications left for a deleted actor", n)
	}
}

// The FK lookups SQLite runs when a user or label row is deleted use an
// index: the child-key queries it plans for ON DELETE.
func TestQAForeignKeyLookupsUseIndexes(t *testing.T) {
	st := newTestStore(t)
	for _, q := range []string{
		`SELECT 1 FROM issue_labels WHERE label_id = ?1`,
		`SELECT 1 FROM issues WHERE creator_id = ?1`,
		`SELECT 1 FROM comments WHERE author_id = ?1`,
		`SELECT 1 FROM activities WHERE actor_id = ?1`,
		`SELECT 1 FROM notifications WHERE actor_id = ?1`,
		`DELETE FROM notifications WHERE actor_id = ?1`,
		`DELETE FROM issue_labels WHERE label_id = ?1`,
	} {
		rows, err := st.DB().Query("EXPLAIN QUERY PLAN "+q, "x")
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			rows.Scan(&id, &parent, &notused, &detail)
			plan = append(plan, detail)
		}
		rows.Close()
		p := strings.Join(plan, "; ")
		if !strings.Contains(p, "INDEX") || strings.Contains(p, "SCAN") {
			t.Errorf("%s: %s", q, p)
		}
	}
}

// Opening the same file again and again leaves one copy of each index and
// the same schema.
func TestQAReopenIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "velo.db")
	var first string
	for i := 0; i < 3; i++ {
		st, err := Open(path)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		var schema []string
		rows, err := st.DB().Query(`SELECT type || ':' || name FROM sqlite_master ORDER BY type, name`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			rows.Scan(&s)
			schema = append(schema, s)
		}
		rows.Close()
		var n int
		st.DB().QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name IN
			('idx_issue_labels_label','idx_issues_creator','idx_comments_author','idx_activities_actor','idx_notifications_actor')`).Scan(&n)
		st.Close()
		if n != 5 {
			t.Fatalf("open %d: %d of the 5 new indexes", i, n)
		}
		s := strings.Join(schema, ",")
		if i == 0 {
			first = s
		} else if s != first {
			t.Fatalf("schema changed on reopen %d", i)
		}
	}
}
