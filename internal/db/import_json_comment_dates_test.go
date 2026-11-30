package db

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// Known gap: a JSON export and import keeps each comment's created_at, and
// the comment does not show as edited; a comment date that cannot be stored
// is refused before anything is created.
func TestImportJSONKeepsCommentDates(t *testing.T) {
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject("SRC", "Source", ""); err != nil {
		t.Fatal(err)
	}
	iss, err := st.CreateIssue(admin.ID, CreateIssueInput{ProjectRef: "SRC", Title: "t"})
	if err != nil {
		t.Fatal(err)
	}
	old := time.Date(2024, 3, 2, 10, 0, 0, 0, time.UTC)
	for i, body := range []string{"first", "second"} {
		c, err := st.AddComment(admin.ID, iss.ID, body)
		if err != nil {
			t.Fatal(err)
		}
		at := old.Add(time.Duration(i) * time.Hour)
		if _, err := st.db.Exec(`UPDATE comments SET created_at = ?, updated_at = ? WHERE id = ?`, at, at, c.ID); err != nil {
			t.Fatal(err)
		}
	}
	b, err := st.ExportProjectJSON("SRC")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(b)
	var back ExportBundle
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	back.Project.Key, back.Project.Name = "DST", "Dest"
	if _, err := st.ImportProjectJSON(admin.ID, &back); err != nil {
		t.Fatalf("import: %v", err)
	}
	dst, _ := st.GetIssue("DST-1")
	comments, err := st.ListComments(dst.ID)
	if err != nil || len(comments) != 2 {
		t.Fatalf("comments: %+v %v", comments, err)
	}
	for i, c := range comments {
		want := old.Add(time.Duration(i) * time.Hour)
		if !c.CreatedAt.Equal(want) || !c.UpdatedAt.Equal(c.CreatedAt) {
			t.Fatalf("comment %q: created %v updated %v, want both %v", c.Body, c.CreatedAt, c.UpdatedAt, want)
		}
	}

	// A bundle written by hand: a date in another zone is stored in UTC, and
	// a comment with no date keeps the import time; neither shows as edited.
	hand := &ExportBundle{Project: Project{Key: "HAND", Name: "Hand"}, Issues: []ExportIssue{{Identifier: "H-1", Title: "t"}}}
	hand.Issues[0].Comments = append(hand.Issues[0].Comments, back.Issues[0].Comments[0], back.Issues[0].Comments[0])
	hand.Issues[0].Comments[0].CreatedAt = time.Date(2024, 3, 2, 17, 0, 0, 0, time.FixedZone("ICT", 7*3600))
	hand.Issues[0].Comments[1].CreatedAt = time.Time{}
	if _, err := st.ImportProjectJSON(admin.ID, hand); err != nil {
		t.Fatalf("hand-written bundle: %v", err)
	}
	h, _ := st.GetIssue("HAND-1")
	hc, _ := st.ListComments(h.ID)
	if len(hc) != 2 || !hc[0].CreatedAt.Equal(old) || hc[0].CreatedAt.Location() != time.UTC || !hc[0].UpdatedAt.Equal(hc[0].CreatedAt) {
		t.Fatalf("dated comment in another zone: %+v", hc)
	}
	if hc[1].CreatedAt.Before(time.Now().Add(-time.Minute)) || !hc[1].UpdatedAt.Equal(hc[1].CreatedAt) {
		t.Fatalf("undated comment: %+v", hc[1])
	}

	bad := back
	bad.Project.Key = "BAD"
	bad.Issues = []ExportIssue{back.Issues[0]}
	bad.Issues[0].Comments = append(bad.Issues[0].Comments[:0:0], back.Issues[0].Comments...)
	bad.Issues[0].Comments[1].CreatedAt = time.Date(0, 1, 1, 0, 0, 0, 0, time.FixedZone("", 3600))
	if _, err := st.ImportProjectJSON(admin.ID, &bad); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "comment 2 on SRC-1") {
		t.Fatalf("comment date before year 0 in UTC: want a validation error naming SRC-1, got %v", err)
	}
	if _, err := st.GetProject("BAD"); err == nil {
		t.Fatal("refused import created the project")
	}
}
