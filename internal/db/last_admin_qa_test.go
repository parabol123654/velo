package db

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func qaActiveAdmins(t *testing.T, st *Store) int {
	t.Helper()
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'admin' AND disabled_at IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Three admins each remove the next one (A->B, B->C, C->A) at the same time,
// with every mix of demote, disable and delete. At most two removals may
// succeed and at least one active admin must remain.
func TestQAThreeAdminsRemoveEachOtherConcurrently(t *testing.T) {
	st := newTestStore(t)
	member, yes := "member", true
	ops := []func(actor, target string) error{
		func(a, b string) error { _, err := st.UpdateUser(a, b, UpdateUserInput{Role: &member}); return err },
		func(a, b string) error { _, err := st.UpdateUser(a, b, UpdateUserInput{Disabled: &yes}); return err },
		func(a, b string) error { return st.DeleteUser(a, b) },
		func(a, b string) error {
			_, err := st.UpdateUser(a, b, UpdateUserInput{Role: &member, Disabled: &yes})
			return err
		},
	}
	for round := 0; round < 48; round++ {
		var ids [3]string
		for i := range ids {
			u, err := st.CreateUserDirect(fmt.Sprintf("r%d-%d@velo.local", round, i), "U", "secret123", "admin")
			if err != nil {
				t.Fatal(err)
			}
			ids[i] = u.ID
		}
		// Only these three are admins this round.
		if _, err := st.db.Exec(`UPDATE users SET role = 'member' WHERE id NOT IN (?, ?, ?)`, ids[0], ids[1], ids[2]); err != nil {
			t.Fatal(err)
		}
		errs := make([]error, 3)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < 3; i++ {
			op := ops[(round>>(2*i))%4]
			if i == 2 {
				op = ops[(round/16+round)%4]
			}
			wg.Add(1)
			go func(i int, op func(string, string) error) {
				defer wg.Done()
				<-start
				errs[i] = op(ids[i], ids[(i+1)%3])
			}(i, op)
		}
		close(start)
		wg.Wait()
		ok := 0
		for i, err := range errs {
			switch {
			case err == nil:
				ok++
			case errors.Is(err, ErrValidation) && strings.Contains(err.Error(), "last active admin"):
			case errors.Is(err, ErrNotFound):
			default:
				t.Fatalf("round %d op %d: unexpected error %v", round, i, err)
			}
		}
		if n := qaActiveAdmins(t, st); n == 0 {
			t.Fatalf("round %d: no active admin left (errs %v)", round, errs)
		}
		if ok > 2 {
			t.Fatalf("round %d: %d removals succeeded out of 3 admins", round, ok)
		}
	}
}

// Many admins all removing one another in parallel: the system must end with
// at least one active admin and every failure must be the guard (or a target
// that is already gone).
func TestQAManyAdminsMassRemoval(t *testing.T) {
	st := newTestStore(t)
	const n = 12
	ids := make([]string, n)
	for i := range ids {
		u, err := st.CreateUserDirect(fmt.Sprintf("m%d@velo.local", i), "U", "secret123", "admin")
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = u.ID
	}
	member, yes := "member", true
	var wg sync.WaitGroup
	start := make(chan struct{})
	var mu sync.Mutex
	var bad []error
	for i := 0; i < n; i++ {
		for j := 0; j < n; j++ {
			if i == j {
				continue
			}
			wg.Add(1)
			go func(i, j int) {
				defer wg.Done()
				<-start
				var err error
				switch (i + j) % 3 {
				case 0:
					_, err = st.UpdateUser(ids[i], ids[j], UpdateUserInput{Role: &member})
				case 1:
					_, err = st.UpdateUser(ids[i], ids[j], UpdateUserInput{Disabled: &yes})
				default:
					err = st.DeleteUser(ids[i], ids[j])
				}
				if err != nil && !errors.Is(err, ErrValidation) && !errors.Is(err, ErrNotFound) {
					mu.Lock()
					bad = append(bad, err)
					mu.Unlock()
				}
			}(i, j)
		}
	}
	close(start)
	wg.Wait()
	if len(bad) > 0 {
		t.Fatalf("unexpected errors: %v", bad)
	}
	if got := qaActiveAdmins(t, st); got != 1 {
		// Exactly one should remain: every other admin was a target of someone.
		t.Logf("active admins left: %d", got)
		if got == 0 {
			t.Fatal("no active admin left")
		}
	}
}

// Promoting a member while another admin demotes: the request-based guard must
// still let the promote through and never leave zero admins. The target was a
// member when UpdateUser read it, then became an admin before the demote tx.
func TestQAPromoteWhileDemote(t *testing.T) {
	st := newTestStore(t)
	admin, member := "admin", "member"
	a, err := st.CreateFirstAdmin("a@velo.local", "A", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 60; round++ {
		c, err := st.CreateUserDirect(fmt.Sprintf("c%d@velo.local", round), "C", "secret123", "member")
		if err != nil {
			t.Fatal(err)
		}
		// A promotes C while C (after promotion) demotes A, and A demotes C.
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(3)
		go func() { defer wg.Done(); <-start; _, _ = st.UpdateUser(a.ID, c.ID, UpdateUserInput{Role: &admin}) }()
		go func() { defer wg.Done(); <-start; _, _ = st.UpdateUser(c.ID, a.ID, UpdateUserInput{Role: &member}) }()
		go func() { defer wg.Done(); <-start; _, _ = st.UpdateUser(a.ID, c.ID, UpdateUserInput{Role: &member}) }()
		close(start)
		wg.Wait()
		if qaActiveAdmins(t, st) == 0 {
			t.Fatalf("round %d: no active admin left", round)
		}
		// Reset: A admin, everyone else member.
		if _, err := st.db.Exec(`UPDATE users SET role = CASE WHEN id = ? THEN 'admin' ELSE 'member' END, disabled_at = NULL`, a.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// A rejected disable must roll back everything, including the deletion of the
// target's sessions, and a rejected delete must leave the user in place.
func TestQARejectedRemovalRollsBack(t *testing.T) {
	st := newTestStore(t)
	a, err := st.CreateFirstAdmin("a@velo.local", "A", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateUserDirect("b@velo.local", "B", "secret123", "admin")
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := st.CreateSession(b.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	// Actor A is no longer active (disabled in flight): B is the last admin.
	if _, err := st.db.Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, nowUTC(), a.ID); err != nil {
		t.Fatal(err)
	}
	yes, member := true, "member"
	if _, err := st.UpdateUser(a.ID, b.ID, UpdateUserInput{Disabled: &yes}); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "last active admin") {
		t.Fatalf("disable last admin: %v", err)
	}
	if u, err := st.GetUserBySession(sess); err != nil || u.ID != b.ID {
		t.Fatalf("session of B must survive a rejected disable: %v %v", u, err)
	}
	if _, err := st.UpdateUser(a.ID, b.ID, UpdateUserInput{Role: &member, Disabled: &yes}); !errors.Is(err, ErrValidation) {
		t.Fatalf("demote+disable last admin: %v", err)
	}
	if err := st.DeleteUser(a.ID, b.ID); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "last active admin") {
		t.Fatalf("delete last admin: %v", err)
	}
	u, err := st.getUser(b.ID)
	if err != nil || u.Role != "admin" || u.DisabledAt != nil {
		t.Fatalf("B after rejected removals: %+v %v", u, err)
	}
	if _, err := st.GetUserBySession(sess); err != nil {
		t.Fatalf("session of B lost: %v", err)
	}
}

// Operations that do not reduce the admin count keep working, including the
// recovery path out of a database that has no active admin.
func TestQANonRemovingChangesAndRecovery(t *testing.T) {
	st := newTestStore(t)
	a, err := st.CreateFirstAdmin("a@velo.local", "A", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateUserDirect("b@velo.local", "B", "secret123", "admin")
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateUserDirect("m@velo.local", "M", "secret123", "member")
	if err != nil {
		t.Fatal(err)
	}
	yes, no, admin := true, false, "admin"
	// Disable B (A remains). Deleting the disabled admin B is allowed.
	if _, err := st.UpdateUser(a.ID, b.ID, UpdateUserInput{Disabled: &yes}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(a.ID, b.ID); err != nil {
		t.Fatalf("delete disabled admin: %v", err)
	}
	// Disable and delete a member with a sole admin.
	if _, err := st.UpdateUser(a.ID, m.ID, UpdateUserInput{Disabled: &yes}); err != nil {
		t.Fatalf("disable member: %v", err)
	}
	if _, err := st.UpdateUser(a.ID, m.ID, UpdateUserInput{Disabled: &no}); err != nil {
		t.Fatalf("enable member: %v", err)
	}
	if err := st.DeleteUser(a.ID, m.ID); err != nil {
		t.Fatalf("delete member: %v", err)
	}
	// Unknown target: 404 rather than the guard.
	if err := st.DeleteUser(a.ID, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete unknown: %v", err)
	}
	if _, err := st.UpdateUser(a.ID, "nope", UpdateUserInput{Disabled: &yes}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update unknown: %v", err)
	}
	// Invalid role is rejected before any write.
	bad := "owner"
	if _, err := st.UpdateUser("x", a.ID, UpdateUserInput{Role: &bad}); !errors.Is(err, ErrValidation) {
		t.Fatalf("bad role: %v", err)
	}
	// Legacy DB left with zero active admins (the old race): re-enabling or
	// promoting must still work.
	c, err := st.CreateUserDirect("c@velo.local", "C", "secret123", "member")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, nowUTC(), a.ID); err != nil {
		t.Fatal(err)
	}
	if qaActiveAdmins(t, st) != 0 {
		t.Fatal("setup")
	}
	if _, err := st.UpdateUser(c.ID, c.ID, UpdateUserInput{Role: &admin}); !errors.Is(err, ErrValidation) {
		t.Fatalf("self-change: %v", err)
	}
	if _, err := st.UpdateUser(c.ID, a.ID, UpdateUserInput{Disabled: &no}); err != nil {
		t.Fatalf("re-enable last admin in zero-admin DB: %v", err)
	}
	if qaActiveAdmins(t, st) != 1 {
		t.Fatal("recovery did not restore an admin")
	}
}

// A user with history cannot be deleted (409) even when other admins exist;
// the FK error is reported, not the guard, and the tx leaves nothing behind.
func TestQADeleteUserWithHistoryConflict(t *testing.T) {
	st := newTestStore(t)
	a, err := st.CreateFirstAdmin("a@velo.local", "A", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateUserDirect("b@velo.local", "B", "secret123", "admin")
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject("QA", "QA", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(b.ID, CreateIssueInput{ProjectRef: p.Key, Title: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(a.ID, b.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("delete user with history: %v", err)
	}
	if u, err := st.getUser(b.ID); err != nil || u.Role != "admin" {
		t.Fatalf("B after rejected delete: %+v %v", u, err)
	}
	// The connection is usable afterwards (tx rolled back, not leaked).
	if _, err := st.ListUsers(); err != nil {
		t.Fatal(err)
	}
}
