package db

import (
	"sync"
	"testing"
)

// Two admins demoting (or disabling, or deleting) each other at the same time
// must not leave the workspace without an active admin: the last-admin check
// has to run in the same transaction as the change.
func TestConcurrentAdminRemovalKeepsOneAdmin(t *testing.T) {
	st := newTestStore(t)
	a, err := st.CreateFirstAdmin("a@velo.local", "A", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateUserDirect("b@velo.local", "B", "secret123", "admin")
	if err != nil {
		t.Fatal(err)
	}
	member, yes := "member", true
	remove := []func(actor, target string){
		func(actor, target string) { _, _ = st.UpdateUser(actor, target, UpdateUserInput{Role: &member}) },
		func(actor, target string) { _, _ = st.UpdateUser(actor, target, UpdateUserInput{Disabled: &yes}) },
		func(actor, target string) { _ = st.DeleteUser(actor, target) },
	}
	for i := 0; i < 300; i++ {
		// Both active admins again (a deleted one is recreated with the same ID).
		for _, u := range []*User{a, b} {
			if _, err := st.db.Exec(
				`INSERT INTO users (id, email, name, password_hash, role, created_at) VALUES (?, ?, ?, 'x', 'admin', ?)
				 ON CONFLICT(id) DO UPDATE SET role = 'admin', disabled_at = NULL`,
				u.ID, u.Email, u.Name, nowUTC()); err != nil {
				t.Fatal(err)
			}
		}
		f, g := remove[i%3], remove[(i/3)%3]
		var wg sync.WaitGroup
		start := make(chan struct{})
		wg.Add(2)
		go func() { defer wg.Done(); <-start; f(a.ID, b.ID) }()
		go func() { defer wg.Done(); <-start; g(b.ID, a.ID) }()
		close(start)
		wg.Wait()
		var n int
		if err := st.db.QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'admin' AND disabled_at IS NULL`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Fatalf("round %d: no active admin left", i)
		}
	}
}
