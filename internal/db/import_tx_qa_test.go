package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// qaTxStore opens a store on a file and returns it with the file's path.
func qaTxStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "velo.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, path
}

// qaTxMember adds an enabled member and returns it.
func qaTxMember(t *testing.T, st *Store, adminID, email, name string) *User {
	t.Helper()
	inv, err := st.CreateInvite(adminID, "member", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	u, err := st.AcceptInvite(inv.Code, email, name, "password123")
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// qaTxBigBundle is a bundle with n issues: custom states, labels, cycles,
// a parent tree, comments by the importer and by others, assignees, due
// dates, and relates/blocks/duplicates links (no blocking loop).
func qaTxBigBundle(key string, n int, assignee string) *ExportBundle {
	b := &ExportBundle{
		Project: Project{Key: key, Name: "Big " + key, Description: "a big one", IssueSeq: n + 7},
		States: []WorkflowState{
			{Name: "Inbox", Category: "backlog", Color: "#111111", Position: 100},
			{Name: "Ready", Category: "unstarted", Color: "#222222", Position: 200},
			{Name: "Doing", Category: "started", Color: "#333333", Position: 300},
			{Name: "Done", Category: "completed", Color: "#444444", Position: 400},
			{Name: "Dropped", Category: "canceled", Color: "#555555", Position: 500},
		},
		Labels: []Label{{Name: "bug", Color: "#aa0000"}, {Name: "lỗi", Color: "#00aa00"}, {Name: "feature", Color: "#0000aa"}},
		Cycles: []Cycle{
			{Name: "Sprint A", Status: "completed", StartDate: "2026-01-01", EndDate: "2026-01-14"},
			{Name: "Sprint B", Status: "active", StartDate: "2026-01-15", EndDate: "2026-01-28"},
			{Name: "Sprint C", Status: "upcoming"},
		},
	}
	states := []string{"Inbox", "Ready", "Doing", "Done", "Dropped"}
	cycles := []string{"", "Sprint A", "Sprint B", "Sprint C"}
	base := time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC)
	for i := 1; i <= n; i++ {
		ei := ExportIssue{
			Identifier:  fmt.Sprintf("OLD-%d", i*2), // gaps, as after deletions
			Number:      i * 2,
			Title:       fmt.Sprintf("issue %d qatxword", i),
			Description: fmt.Sprintf("body of %d, see OLD-%d", i, i),
			StateName:   states[i%len(states)],
			Priority:    i % 5,
			CycleName:   cycles[i%len(cycles)],
			CreatedAt:   base.Add(time.Duration(i) * time.Hour),
		}
		if i%3 == 0 {
			ei.DueDate = "2026-02-1" + fmt.Sprint(i%10)
		}
		if i%4 == 0 {
			ei.Assignee = assignee
		}
		if i%2 == 0 {
			ei.Labels = []string{"bug", "lỗi"}
		} else if i%5 == 0 {
			ei.Labels = []string{"feature"}
		}
		if i > 1 {
			ei.ParentIdent = fmt.Sprintf("OLD-%d", (i/2)*2) // a binary tree
		}
		for c := 0; c < i%3; c++ {
			at := base.Add(time.Duration(i)*time.Hour + time.Duration(c+1)*time.Minute)
			author := "Admin"
			if c == 1 {
				author = "Someone Else"
			}
			ei.Comments = append(ei.Comments, ExportComment{Author: author, Body: fmt.Sprintf("comment %d on %d", c, i), CreatedAt: at, UpdatedAt: at})
		}
		b.Issues = append(b.Issues, ei)
	}
	for i := 1; i+1 <= n; i++ {
		src, dst := fmt.Sprintf("OLD-%d", i*2), fmt.Sprintf("OLD-%d", (i+1)*2)
		switch i % 3 {
		case 0:
			b.Links = append(b.Links, ExportLink{Source: src, Kind: "blocks", Target: dst})
		case 1:
			b.Links = append(b.Links, ExportLink{Source: src, Kind: "relates", Target: dst})
		default:
			b.Links = append(b.Links, ExportLink{Source: dst, Kind: "duplicates", Target: src})
		}
	}
	return b
}

// qaTxNormalize drops what differs between two exports of the same content
// in two projects (IDs, keys, creation times of the project and cycles).
func qaTxNormalize(t *testing.T, b *ExportBundle) string {
	t.Helper()
	c := *b
	key := c.Project.Key
	c.ExportedAt = time.Time{}
	c.Project.ID, c.Project.Key, c.Project.Name, c.Project.CreatedAt = "", "", "", time.Time{}
	re := func(s string) string {
		if strings.HasPrefix(s, key+"-") {
			return "K-" + strings.TrimPrefix(s, key+"-")
		}
		return s
	}
	c.States = append([]WorkflowState(nil), b.States...)
	for i := range c.States {
		c.States[i].ID, c.States[i].ProjectID = "", ""
	}
	c.Labels = append([]Label(nil), b.Labels...)
	for i := range c.Labels {
		c.Labels[i].ID, c.Labels[i].ProjectID = "", ""
	}
	c.Cycles = append([]Cycle(nil), b.Cycles...)
	for i := range c.Cycles {
		c.Cycles[i].ID, c.Cycles[i].ProjectID, c.Cycles[i].CreatedAt = "", "", time.Time{}
	}
	// Cycles are listed newest first, and an import gives them the import
	// time: their order is not part of the round trip.
	sort.Slice(c.Cycles, func(i, j int) bool { return c.Cycles[i].Name < c.Cycles[j].Name })
	c.Issues = append([]ExportIssue(nil), b.Issues...)
	for i := range c.Issues {
		c.Issues[i].Identifier = re(c.Issues[i].Identifier)
		c.Issues[i].ParentIdent = re(c.Issues[i].ParentIdent)
	}
	c.Links = append([]ExportLink(nil), b.Links...)
	for i := range c.Links {
		c.Links[i].Source, c.Links[i].Target = re(c.Links[i].Source), re(c.Links[i].Target)
	}
	out, err := json.MarshalIndent(c, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func qaTxCount(t *testing.T, st *Store, table string) int {
	t.Helper()
	var n int
	if err := st.raw.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

// A big bundle (many issues, comments, a parent tree, links, custom states,
// labels and cycles) round-trips exactly: import, export, import the export,
// export again; the two exports match. The imports notify nobody, and no
// hook call goes out, even for assignees and comments by others.
func TestQAImportTxBigRoundTrip(t *testing.T) {
	st, _ := qaTxStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	member := qaTxMember(t, st, admin.ID, "member@velo.local", "Member")
	var mu sync.Mutex
	hookCalls := 0
	st.SetNotifyHook(func(ns []Notification) {
		mu.Lock()
		hookCalls += len(ns)
		mu.Unlock()
	})

	const n = 400
	res, err := st.ImportProjectBundle(admin.ID, qaTxBigBundle("SRC", n, member.Email))
	if err != nil {
		t.Fatalf("import SRC: %v", err)
	}
	if res.IssueCount != n || res.IssueSeq != 2*n || len(res.Unassigned) != 0 {
		t.Fatalf("SRC = %+v", res)
	}
	b1, err := st.ExportProjectJSON("SRC")
	if err != nil {
		t.Fatal(err)
	}
	if len(b1.Issues) != n || len(b1.Links) != n-1 || len(b1.States) != 5 || len(b1.Labels) != 3 || len(b1.Cycles) != 3 {
		t.Fatalf("SRC export: %d issues, %d links, %d states, %d labels, %d cycles",
			len(b1.Issues), len(b1.Links), len(b1.States), len(b1.Labels), len(b1.Cycles))
	}
	// Feed the export through JSON, as the HTTP API and CLI do.
	raw, _ := json.Marshal(b1)
	var again ExportBundle
	if err := json.Unmarshal(raw, &again); err != nil {
		t.Fatal(err)
	}
	again.Project.Key = "DST"
	if _, err := st.ImportProjectBundle(admin.ID, &again); err != nil {
		t.Fatalf("import DST: %v", err)
	}
	b2, err := st.ExportProjectJSON("DST")
	if err != nil {
		t.Fatal(err)
	}
	if a, z := qaTxNormalize(t, b1), qaTxNormalize(t, b2); a != z {
		al, zl := strings.Split(a, "\n"), strings.Split(z, "\n")
		for i := range min(len(al), len(zl)) {
			if al[i] != zl[i] {
				t.Fatalf("round trip differs at line %d:\n SRC %s\n DST %s", i+1, al[i], zl[i])
			}
		}
		t.Fatalf("round trip differs in length: %d vs %d lines", len(al), len(zl))
	}
	if got := qaTxCount(t, st, "notifications"); got != 0 {
		t.Fatalf("imports created %d notifications", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if hookCalls != 0 {
		t.Fatalf("imports sent %d notifications to the hook", hookCalls)
	}
	// Search sees exactly the committed issues of both projects.
	var hits int
	if err := st.raw.QueryRow(`SELECT COUNT(*) FROM issues_fts WHERE issues_fts MATCH 'qatxword'`).Scan(&hits); err != nil || hits != 2*n {
		t.Fatalf("search finds %d issues (%v), want %d", hits, err, 2*n)
	}
}

// Late failures (found only after the project exists) leave nothing behind,
// in every table and the search index, and keep an unrelated project as it
// was. A duplicate key is a conflict that leaves the existing project alone.
func TestQAImportTxLateFailuresLeaveNothing(t *testing.T) {
	st, _ := qaTxStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	member := qaTxMember(t, st, admin.ID, "member@velo.local", "Member")
	qaAtomicKeep(t, st, admin.ID)
	keepBefore, _ := st.ExportProjectJSON("KEEP")
	tables := append(append([]string(nil), qaAtomicTables...), "issue_watchers", "notifications", "issues_fts")
	counts := func() map[string]int {
		out := map[string]int{}
		for _, tb := range tables {
			out[tb] = qaTxCount(t, st, tb)
		}
		return out
	}
	before := counts()
	check := func(t *testing.T, key string) {
		t.Helper()
		if _, err := st.GetProject(key); !errors.Is(err, ErrNotFound) {
			t.Fatalf("project %s left behind: %v", key, err)
		}
		after := counts()
		for _, tb := range tables {
			if after[tb] != before[tb] {
				t.Errorf("%s: %d rows before, %d after", tb, before[tb], after[tb])
			}
		}
		var hits int
		if err := st.raw.QueryRow(`SELECT COUNT(*) FROM issues_fts WHERE issues_fts MATCH 'qatxword'`).Scan(&hits); err != nil || hits != 0 {
			t.Errorf("search finds %d issues of a failed import (%v)", hits, err)
		}
		keepAfter, _ := st.ExportProjectJSON("KEEP")
		if qaTxNormalize(t, keepBefore) != qaTxNormalize(t, keepAfter) {
			t.Errorf("KEEP changed")
		}
	}

	t.Run("parent loop deep in a big bundle", func(t *testing.T) {
		b := qaTxBigBundle("BIG", 200, member.Email)
		// OLD-2 (the root) under OLD-400, a leaf far below it.
		b.Issues[0].ParentIdent = b.Issues[len(b.Issues)-1].Identifier
		_, err := st.ImportProjectBundle(admin.ID, b)
		if !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "loop") {
			t.Fatalf("want a loop error, got %v", err)
		}
		check(t, "BIG")
	})
	t.Run("trigger RAISE(ROLLBACK) on the last link", func(t *testing.T) {
		// SQLite ends the whole transaction itself; the savepoint's ROLLBACK
		// TO then fails. Nothing may be left, nothing written after it.
		if _, err := st.raw.Exec(`CREATE TRIGGER qa_tx_rb BEFORE INSERT ON issue_links WHEN NEW.kind = 'duplicates'
			AND (SELECT COUNT(*) FROM issue_links WHERE kind = 'duplicates') >= 5 BEGIN SELECT RAISE(ROLLBACK, 'qa rollback'); END`); err != nil {
			t.Fatal(err)
		}
		_, err := st.ImportProjectBundle(admin.ID, qaTxBigBundle("RBK", 60, member.Email))
		if _, derr := st.raw.Exec(`DROP TRIGGER qa_tx_rb`); derr != nil {
			t.Fatal(derr)
		}
		if err == nil {
			t.Fatal("the import succeeded")
		}
		check(t, "RBK")
	})
	t.Run("trigger RAISE(FAIL) on a comment", func(t *testing.T) {
		if _, err := st.raw.Exec(`CREATE TRIGGER qa_tx_fail BEFORE INSERT ON comments WHEN NEW.body LIKE '%comment 1 on 50%'
			BEGIN SELECT RAISE(FAIL, 'qa fail'); END`); err != nil {
			t.Fatal(err)
		}
		_, err := st.ImportProjectBundle(admin.ID, qaTxBigBundle("FAL", 60, member.Email))
		if _, derr := st.raw.Exec(`DROP TRIGGER qa_tx_fail`); derr != nil {
			t.Fatal(derr)
		}
		if err == nil || !strings.Contains(err.Error(), "qa fail") {
			t.Fatalf("want the injected failure, got %v", err)
		}
		check(t, "FAL")
	})
	t.Run("duplicate key, other case", func(t *testing.T) {
		_, err := st.ImportProjectBundle(admin.ID, qaTxBigBundle("keep", 30, member.Email))
		if !errors.Is(err, ErrConflict) {
			t.Fatalf("want a conflict, got %v", err)
		}
		check(t, "NOPE")
	})
	t.Run("the store still works", func(t *testing.T) {
		res, err := st.ImportProjectBundle(admin.ID, qaTxBigBundle("OK", 60, member.Email))
		if err != nil || res.IssueCount != 60 {
			t.Fatalf("import after failures: %+v %v", res, err)
		}
		iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "OK", Title: "after"})
		if err != nil || iss.Number != 121 {
			t.Fatalf("next issue: %+v %v, want number 121 (after OLD-120)", iss, err)
		}
	})
}

// An upload the importer made, quoted in an imported description, is linked
// to the new issue; when the import then fails it is unlinked again, not
// deleted with a half-imported project.
func TestQAImportTxFailureKeepsUpload(t *testing.T) {
	st, _ := qaTxStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	const att = "abc123"
	if _, err := st.raw.Exec(`INSERT INTO attachments (id, issue_id, uploader_id, filename, content_type, size, storage_name, created_at)
		VALUES (?, NULL, ?, 'shot.png', 'image/png', 3, 'stored-shot', ?)`, att, admin.ID, nowUTC()); err != nil {
		t.Fatal(err)
	}
	b := txBundle()
	b.Issues[0].Description = "see ![shot](/api/attachments/" + att + "/shot.png)"
	b.Issues[0].ParentIdent = "OLD-2" // a loop: the import fails after the issues exist
	if _, err := st.ImportProjectBundle(admin.ID, b); err == nil {
		t.Fatal("a parent loop was imported")
	}
	var issueID *string
	if err := st.raw.QueryRow(`SELECT issue_id FROM attachments WHERE id = ?`, att).Scan(&issueID); err != nil {
		t.Fatalf("the upload is gone after a failed import: %v", err)
	}
	if issueID != nil {
		t.Fatalf("the upload is still linked to %s", *issueID)
	}
	b.Issues[0].ParentIdent = ""
	if _, err := st.ImportProjectBundle(admin.ID, b); err != nil {
		t.Fatal(err)
	}
	one, _ := st.GetIssue("NEW-1")
	if err := st.raw.QueryRow(`SELECT issue_id FROM attachments WHERE id = ?`, att).Scan(&issueID); err != nil || issueID == nil || *issueID != one.ID {
		t.Fatalf("after a good import the upload is linked to %v (%v), want %s", issueID, err, one.ID)
	}
}

// While a long import runs (gap 34), other writes fail soon as busy (a 503)
// instead of holding every read, a second import of the same key waits for
// it and gets a conflict, a reader never sees the project half made, a
// backup from another process works and holds none of the import, and
// afterwards a create of the same key conflicts and an issue in another
// project is created with the right number.
func TestQAImportTxConcurrent(t *testing.T) {
	st, path := qaTxStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if _, err := st.CreateProject("KEEP", "Keep", ""); err != nil {
		t.Fatal(err)
	}
	other, err := Open(path) // another process
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })

	const n = 120
	inside := make(chan struct{})
	release := make(chan struct{})
	giveUp := make(chan struct{})
	timer := time.AfterFunc(2*time.Minute, func() { close(giveUp) }) // a guard against a hang only
	defer timer.Stop()
	var hookErr error
	backupPath := filepath.Join(t.TempDir(), "during.db")
	testHookImportBundle = func() {
		testHookImportBundle = nil
		// From the import's own goroutine, so nothing here needs the pool.
		if p, err := other.GetProject("BIG"); !errors.Is(err, ErrNotFound) {
			hookErr = fmt.Errorf("another process sees the half-imported project: %+v %v", p, err)
		}
		if err := Backup(path, backupPath); err != nil {
			hookErr = fmt.Errorf("backup from another process during the import: %v", err)
		}
		close(inside)
		select {
		case <-release:
		case <-giveUp:
		}
	}
	t.Cleanup(func() { testHookImportBundle = nil })

	type result struct {
		name string
		err  error
	}
	results := make(chan result, 16)
	go func() {
		res, err := st.ImportProjectBundle(admin.ID, qaTxBigBundle("BIG", n, ""))
		if err == nil && res.IssueCount != n {
			err = fmt.Errorf("imported %d issues", res.IssueCount)
		}
		results <- result{"import", err}
	}()
	select {
	case <-inside:
	case <-giveUp:
		t.Fatal("the import never reached the hook")
	}
	go func() {
		_, err := st.CreateProject("BIG", "Racer", "")
		results <- result{"create same key", err}
	}()
	go func() {
		_, err := st.ImportProjectBundle(admin.ID, qaTxBigBundle("big", 5, ""))
		results <- result{"second import", err}
	}()
	go func() {
		iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "KEEP", Title: "during"})
		if err == nil && iss.Identifier != "KEEP-1" {
			err = fmt.Errorf("got %s, want KEEP-1", iss.Identifier)
		}
		results <- result{"issue elsewhere", err}
	}()
	go func() {
		var err error
		for i := 0; i < 20 && err == nil; i++ {
			p, gerr := st.GetProject("BIG")
			switch {
			case errors.Is(gerr, ErrNotFound):
			case gerr != nil:
				err = gerr
			case p.IssueCount != n:
				err = fmt.Errorf("saw BIG with %d of %d issues", p.IssueCount, n)
			}
		}
		results <- result{"reader", err}
	}()
	// Let the second import queue behind the first and the writes give up.
	time.Sleep(500 * time.Millisecond)
	close(release)
	for range 5 {
		select {
		case r := <-results:
			switch r.name {
			case "create same key", "issue elsewhere":
				if !IsBusy(r.err) {
					t.Errorf("%s during the import: want busy, got %v", r.name, r.err)
				}
			case "second import":
				if !errors.Is(r.err, ErrConflict) {
					t.Errorf("%s: want a conflict, got %v", r.name, r.err)
				}
			default:
				if r.err != nil {
					t.Errorf("%s: %v", r.name, r.err)
				}
			}
		case <-giveUp:
			t.Fatal("deadlock: not every query finished")
		}
	}
	if hookErr != nil {
		t.Fatal(hookErr)
	}
	p, err := st.GetProject("BIG")
	if err != nil || p.Name != "Big BIG" || p.IssueCount != n {
		t.Fatalf("BIG = %+v %v", p, err)
	}
	if _, err := st.CreateProject("BIG", "Racer", ""); !errors.Is(err, ErrConflict) {
		t.Errorf("create same key after the import: want a conflict, got %v", err)
	}
	if iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "KEEP", Title: "after"}); err != nil || iss.Identifier != "KEEP-1" {
		t.Errorf("issue elsewhere after the import: %+v %v", iss, err)
	}
	// The backup taken during the import holds the database as it was.
	bk, err := Open(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	defer bk.Close()
	if _, err := bk.GetProject("KEEP"); err != nil {
		t.Fatalf("backup lacks KEEP: %v", err)
	}
	if _, err := bk.GetProject("BIG"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("backup holds the uncommitted import: %v", err)
	}
	// And one after it holds all of it.
	after := filepath.Join(t.TempDir(), "after.db")
	if err := st.BackupTo(after); err != nil {
		t.Fatal(err)
	}
	ak, err := Open(after)
	if err != nil {
		t.Fatal(err)
	}
	defer ak.Close()
	if p, err := ak.GetProject("BIG"); err != nil || p.IssueCount != n {
		t.Fatalf("backup after the import: %+v %v", p, err)
	}
}

// Many imports, of distinct and of equal keys, at once with other writes:
// each key is imported once and completely, the others get a conflict. A
// write that meets a running import may be refused as busy (gap 34); those
// that succeed are numbered without gaps.
func TestQAImportTxParallelImports(t *testing.T) {
	st, _ := qaTxStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if _, err := st.CreateProject("KEEP", "Keep", ""); err != nil {
		t.Fatal(err)
	}
	keys := []string{"AA", "BB", "CC", "AA", "BB", "CC", "AA"}
	var wg sync.WaitGroup
	errs := make([]error, len(keys))
	created := make([]error, 10)
	for i, k := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = st.ImportProjectBundle(admin.ID, qaTxBigBundle(k, 40, ""))
		}()
	}
	for i := range created {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, created[i] = st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "KEEP", Title: fmt.Sprint("k", i)})
		}()
	}
	wg.Wait()
	ok := map[string]int{}
	for i, err := range errs {
		switch {
		case err == nil:
			ok[keys[i]]++
		case !errors.Is(err, ErrConflict):
			t.Errorf("import %s: %v", keys[i], err)
		}
	}
	for _, k := range []string{"AA", "BB", "CC"} {
		if ok[k] != 1 {
			t.Errorf("%s imported %d times", k, ok[k])
		}
		p, err := st.GetProject(k)
		if err != nil || p.IssueCount != 40 {
			t.Errorf("%s = %+v %v", k, p, err)
		}
	}
	made := 0
	for i, err := range created {
		switch {
		case err == nil:
			made++
		case !IsBusy(err):
			t.Errorf("issue %d in KEEP: %v", i, err)
		}
	}
	if p, _ := st.GetProject("KEEP"); p.IssueCount != made || p.IssueSeq != made {
		t.Errorf("KEEP = %+v", p)
	}
	if got := qaTxCount(t, st, "projects"); got != 4 {
		t.Errorf("%d projects, want 4", got)
	}
}
