package db

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Known gap 34: an import is one transaction, but it must not hold the only
// connection: reads and the health check answer meanwhile, and a write gets
// a busy error (a 503) instead of waiting for the whole import.
func TestImportLeavesReadsAnswering(t *testing.T) {
	st := newTestStore(t)
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	admin, err := st.CreateFirstAdmin("a@velo.dev", "Admin", "password123")
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := st.CreateAPIToken(admin.ID, "agent", TokenScope{})
	if err != nil {
		t.Fatal(err)
	}
	inside, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		done <- st.inTx(func(s *Store) error {
			if _, err := s.createProject("IMP", "Importing", "", 0); err != nil {
				return err
			}
			close(inside) // the import now holds the write lock
			<-release
			return nil
		})
	}()
	select {
	case <-inside:
	case err := <-done:
		t.Fatalf("import ended early: %v", err)
	}

	within := func(what string, max time.Duration, f func() error) error {
		t.Helper()
		res := make(chan error, 1)
		go func() { res <- f() }()
		select {
		case err := <-res:
			return err
		case <-time.After(max):
			t.Errorf("%s waited for the import", what)
			return nil
		}
	}
	if err := within("a read", time.Second, func() error {
		ps, err := st.ListProjects()
		if err == nil && len(ps) != 1 {
			t.Errorf("a read during the import sees %d projects, want 1 (not the unfinished one)", len(ps))
		}
		return err
	}); err != nil {
		t.Errorf("read during the import: %v", err)
	}
	if err := within("the health check", time.Second, func() error { return st.Ping(context.Background()) }); err != nil {
		t.Errorf("ping during the import: %v", err)
	}
	// A write fails at once (a 503) instead of holding the main connection,
	// and every read behind it, for busy_timeout; so does the last_used_at
	// touch of each API-token request, which must still authenticate.
	if err := within("a write", time.Second, func() error {
		_, err := st.CreateProject("NEW", "New", "")
		return err
	}); !IsBusy(err) {
		t.Errorf("a write during the import: %v, want a busy error", err)
	}
	if u, _, err := st.GetUserByAPIToken(token); err != nil || u == nil {
		t.Errorf("token lookup during the import: %v", err)
	}
	reads := make(chan error, 3)
	for range 3 {
		go func() {
			_, err := st.CreateProject("NEW", "New", "") // a write in flight...
			if !IsBusy(err) {
				err = fmt.Errorf("want busy, got %v", err)
			} else {
				err = nil
			}
			reads <- err
		}()
	}
	if err := within("a read beside writes", time.Second, func() error { _, err := st.ListProjects(); return err }); err != nil {
		t.Errorf("read beside writes: %v", err)
	}
	for range 3 {
		if err := <-reads; err != nil {
			t.Error(err)
		}
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject("NEW", "New", ""); err != nil {
		t.Errorf("a write after the import: %v", err)
	}
}
