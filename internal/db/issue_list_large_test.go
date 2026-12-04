package db

import (
	"fmt"
	"testing"
	"time"
)

// Gap 9: a project with 33k issues lists with labels; hydrateLabels must not
// build one placeholder per issue (SQLite refuses above about 32k).
func TestListIssuesManyWithLabels(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	p, err := st.CreateProject("BIG", "Big", "")
	if err != nil {
		t.Fatal(err)
	}
	states, err := st.ListWorkflowStates(p.ID)
	if err != nil || len(states) == 0 {
		t.Fatalf("states: %v %v", states, err)
	}
	lb, err := st.CreateLabel(p.ID, "big-label", "#f00")
	if err != nil {
		t.Fatal(err)
	}

	const n = 33000 // just over SQLite's 32766 variables; smaller keeps -race fast
	tx, err := st.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	ins, _ := tx.Prepare(`INSERT INTO issues (id, project_id, number, identifier, title, description, state_id, creator_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'body', ?, ?, ?, ?)`)
	lab, _ := tx.Prepare(`INSERT INTO issue_labels (issue_id, label_id) VALUES (?, ?)`)
	now := time.Now().UTC()
	for i := 1; i <= n; i++ {
		id := fmt.Sprintf("big-%d", i)
		if _, err := ins.Exec(id, p.ID, i, fmt.Sprintf("BIG-%d", i), "t", states[0].ID, admin.ID, now, now); err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			if _, err := lab.Exec(id, lb.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	list, err := st.ListIssues(IssueFilter{ProjectRef: "BIG"})
	if err != nil {
		t.Fatalf("list %d issues: %v", n, err)
	}
	if len(list) != n {
		t.Fatalf("want %d issues, got %d", n, len(list))
	}
	labelled := 0
	for _, it := range list {
		if len(it.Labels) == 1 && it.Labels[0].ID == lb.ID {
			labelled++
		}
	}
	if labelled != n/2 {
		t.Fatalf("want %d labelled issues, got %d", n/2, labelled)
	}
}

// Gap 9: NoDescription lists issues without their descriptions; the default
// still includes them.
func TestListIssuesNoDescription(t *testing.T) {
	st := newTestStore(t)
	admin, _ := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if _, err := st.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "DEV", Title: "a", Description: "long body"}); err != nil {
		t.Fatal(err)
	}
	full, err := st.ListIssues(IssueFilter{ProjectRef: "DEV"})
	if err != nil || len(full) != 1 || full[0].Description != "long body" {
		t.Fatalf("default list: %+v %v", full, err)
	}
	short, err := st.ListIssues(IssueFilter{ProjectRef: "DEV", NoDescription: true})
	if err != nil || len(short) != 1 || short[0].Description != "" || short[0].Title != "a" {
		t.Fatalf("list without descriptions: %+v %v", short, err)
	}
}
