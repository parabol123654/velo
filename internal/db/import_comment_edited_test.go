package db

import (
	"encoding/json"
	"testing"
	"time"
)

// An imported comment is not an edited one: the web UI shows "(edited)"
// when updated_at differs from created_at, and the importer used to keep
// the original created_at but stamp updated_at with the import time. A
// later real edit still shows.
func TestImportedCommentIsNotEdited(t *testing.T) {
	st, admin, _ := importFixture(t)
	dated := time.Date(2024, 3, 2, 10, 0, 0, 123456789, time.FixedZone("ICT", 7*3600))
	b := &ImportBatch{Source: "github", Issues: []ImportIssue{{
		ExternalID: "o/r#1", Title: "t",
		Comments: []ImportComment{
			{ExternalID: "1", Author: "@bob", Body: "dated", CreatedAt: dated},
			{ExternalID: "2", Body: "undated"},
		},
	}}}
	if _, err := st.ImportIssues(admin.ID, "DEV", b, false); err != nil {
		t.Fatal(err)
	}
	iss, err := st.GetIssue("DEV-1")
	if err != nil {
		t.Fatal(err)
	}
	comments, err := st.ListComments(iss.ID)
	if err != nil || len(comments) != 2 {
		t.Fatalf("comments: %+v %v", comments, err)
	}
	for _, c := range comments {
		created, _ := json.Marshal(c.CreatedAt) // what the web UI compares
		updated, _ := json.Marshal(c.UpdatedAt)
		if string(created) != string(updated) {
			t.Fatalf("imported comment %q looks edited: created %s, updated %s", c.Body, created, updated)
		}
	}
	if !comments[0].CreatedAt.Equal(dated) {
		t.Fatalf("imported comment lost its date: %v", comments[0].CreatedAt)
	}

	edited, err := st.UpdateComment(admin, comments[0].ID, "changed")
	if err != nil {
		t.Fatal(err)
	}
	if edited.UpdatedAt.Equal(edited.CreatedAt) {
		t.Fatalf("a real edit must still show: %+v", edited)
	}
}
