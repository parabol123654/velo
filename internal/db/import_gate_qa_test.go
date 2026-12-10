package db

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
)

// qaGateBusy is the main connection's busy_timeout now.
func qaGateBusy(t *testing.T, st *Store) int {
	t.Helper()
	var ms int
	if err := st.raw.QueryRow(`PRAGMA busy_timeout`).Scan(&ms); err != nil {
		t.Fatal(err)
	}
	return ms
}

func qaGateRestored(t *testing.T, st *Store, after string) {
	t.Helper()
	if ms := qaGateBusy(t, st); ms != 5000 {
		t.Errorf("after %s: busy_timeout = %d, want 5000", after, ms)
	}
	if st.importing() {
		t.Errorf("after %s: the gate still counts an import", after)
	}
	if n := st.imports.n; n != 0 {
		t.Errorf("after %s: gate count %d, want 0", after, n)
	}
}

// Every way an import can end puts the main connection's busy_timeout back
// to 5000: success, a conflict, a failure inside the transaction (a parent
// loop), a validation error before it, a panic, a batch import that fails,
// a dry run, and many imports at once.
func TestQAImportGateRestoredAfterEveryEnd(t *testing.T) {
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("a@velo.dev", "Admin", "password123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	qaGateRestored(t, st, "open")

	bundle := func(key string) *ExportBundle {
		return &ExportBundle{Project: Project{Key: key, Name: key}, Issues: []ExportIssue{
			{Identifier: "OLD-1", Number: 1, Title: "one"},
			{Identifier: "OLD-2", Number: 2, Title: "two", ParentIdent: "OLD-1"},
		}}
	}
	if _, err := st.ImportProjectBundle(admin.ID, bundle("OK")); err != nil {
		t.Fatal(err)
	}
	qaGateRestored(t, st, "an import")

	if _, err := st.ImportProjectBundle(admin.ID, bundle("DEV")); !errors.Is(err, ErrConflict) {
		t.Errorf("import of a used key: %v, want a conflict", err)
	}
	qaGateRestored(t, st, "a conflicting import")

	loop := bundle("LOOP")
	loop.Issues[0].ParentIdent = "OLD-2"
	if _, err := st.ImportProjectBundle(admin.ID, loop); err == nil {
		t.Error("a parent loop was imported")
	}
	qaGateRestored(t, st, "an import with a parent loop")
	if _, err := st.GetProject("LOOP"); !errors.Is(err, ErrNotFound) {
		t.Errorf("LOOP after the failed import: %v, want not found", err)
	}

	bad := bundle("BAD")
	bad.Issues[0].Priority = 9
	if _, err := st.ImportProjectBundle(admin.ID, bad); !errors.Is(err, ErrValidation) {
		t.Errorf("priority 9: %v, want a validation error", err)
	}
	qaGateRestored(t, st, "a refused bundle")

	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()
		_ = st.inTx(func(s *Store) error {
			if _, err := s.createProject("PAN", "Panic", "", 0); err != nil {
				return err
			}
			panic("boom in the middle of an import")
		})
	}()
	qaGateRestored(t, st, "a panic in an import")
	if _, err := st.GetProject("PAN"); !errors.Is(err, ErrNotFound) {
		t.Errorf("PAN after the panic: %v, want not found", err)
	}
	// The import connection is usable again: it holds no open transaction.
	if _, err := st.ImportProjectBundle(admin.ID, bundle("AFTER")); err != nil {
		t.Errorf("import after a panic: %v", err)
	}

	batch := &ImportBatch{Source: "gh", Issues: []ImportIssue{{ExternalID: "1", Title: "x", State: "Nosuch"}}}
	if _, err := st.ImportIssues(admin.ID, "DEV", batch, false); err == nil {
		t.Error("a batch with an unknown state was imported")
	}
	qaGateRestored(t, st, "a failing batch import")
	batch.Issues[0].State = ""
	if res, err := st.ImportIssues(admin.ID, "DEV", batch, true); err != nil || !res.DryRun {
		t.Errorf("dry run: %+v %v", res, err)
	}
	qaGateRestored(t, st, "a dry run")
	if p, _ := st.GetProject("DEV"); p.IssueCount != 0 {
		t.Errorf("the dry run wrote %d issues", p.IssueCount)
	}

	// Many at once, of both kinds, some failing.
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch i % 3 {
			case 0:
				_, _ = st.ImportProjectBundle(admin.ID, bundle(fmt.Sprintf("P%d", i)))
			case 1:
				_, _ = st.ImportProjectBundle(admin.ID, bundle("DEV")) // conflict
			default:
				_, _ = st.ImportIssues(admin.ID, "DEV", &ImportBatch{Source: "gh", Issues: []ImportIssue{{ExternalID: fmt.Sprint(i), Title: "x"}}}, i%2 == 0)
			}
		}()
	}
	wg.Wait()
	qaGateRestored(t, st, "12 imports at once")
	// And a write now waits busy_timeout again, rather than failing at once.
	if _, err := st.CreateProject("NEXT", "Next", ""); err != nil {
		t.Errorf("a write after the imports: %v", err)
	}
}

// A server-side backup (VACUUM INTO on the main connection) taken while an
// import runs works and holds none of the import.
func TestQAImportGateBackupToDuringImport(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	inside, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- st.inTx(func(s *Store) error {
			if _, err := s.createProject("IMP", "Importing", "", 0); err != nil {
				return err
			}
			close(inside)
			<-release
			return nil
		})
	}()
	select {
	case <-inside:
	case err := <-done:
		t.Fatalf("import ended early: %v", err)
	}
	out := filepath.Join(t.TempDir(), "backup.db")
	err := st.BackupTo(out)
	close(release)
	if err2 := <-done; err2 != nil {
		t.Fatal(err2)
	}
	if err != nil {
		t.Fatalf("backup during an import: %v", err)
	}
	bk, err := Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer bk.Close()
	ps, err := bk.ListProjects()
	if err != nil || len(ps) != 1 || ps[0].Key != "DEV" {
		t.Errorf("backup holds %+v %v, want DEV only", ps, err)
	}
}

// Closing the Store while an import runs neither hangs nor leaves half a
// project: once the import ends, the reopened database has the project
// whole or not at all, and takes writes.
func TestQAImportGateCloseDuringImport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "velo.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := st.CreateFirstAdmin("a@velo.dev", "Admin", "password123")
	if err != nil {
		t.Fatal(err)
	}
	inside, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- st.inTx(func(s *Store) error {
			p, err := s.createProject("IMP", "Importing", "", 0)
			if err != nil {
				return err
			}
			close(inside)
			<-release
			for i := range 20 {
				if _, err := s.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: p.Key, Title: fmt.Sprint(i)}); err != nil {
					return err
				}
			}
			return nil
		})
	}()
	<-inside
	closed := make(chan error, 1)
	go func() { closed <- st.Close() }()
	close(release)
	importErr := <-done
	if err := <-closed; err != nil {
		t.Errorf("close: %v", err)
	}
	t.Logf("import after close: %v", importErr)

	st2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen after closing during an import: %v", err)
	}
	defer st2.Close()
	qaGateRestored(t, st2, "reopen")
	p, err := st2.GetProject("IMP")
	switch {
	case errors.Is(err, ErrNotFound):
		if importErr == nil {
			t.Error("the import reported success but the project is gone")
		}
	case err != nil:
		t.Fatal(err)
	case p.IssueCount != 20:
		t.Errorf("IMP has %d issues after the reopen, want 20 or no project", p.IssueCount)
	}
	if _, err := st2.CreateProject("NEW", "New", ""); err != nil {
		t.Errorf("write after reopen: %v", err)
	}
}
