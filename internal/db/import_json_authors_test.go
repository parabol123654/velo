package db

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// Known gap: a JSON export and import keeps each issue's created_at, names
// each comment's original author in a first line (as the batch importer
// does), and keeps an edited comment edited. The importing user's own
// comments, and ones that already start with such a line, get none, so a
// round trip keeps the text and lines do not stack.
func TestImportJSONKeepsIssueDatesAndCommentAuthors(t *testing.T) {
	st := newTestStore(t)
	admin, err := st.CreateFirstAdmin("admin@velo.local", "Admin", "secret123")
	if err != nil {
		t.Fatal(err)
	}
	linh, err := st.CreateUserDirect("linh@velo.local", "Linh [Trần]", "secret123", "member")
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
	issueAt := time.Date(2023, 5, 6, 7, 8, 9, 0, time.UTC)
	if _, err := st.db.Exec(`UPDATE issues SET created_at = ? WHERE id = ?`, issueAt, iss.ID); err != nil {
		t.Fatal(err)
	}
	byLinh, err := st.AddComment(linh.ID, iss.ID, "from Linh")
	if err != nil {
		t.Fatal(err)
	}
	byAdmin, err := st.AddComment(admin.ID, iss.ID, "from Admin")
	if err != nil {
		t.Fatal(err)
	}
	commentAt := time.Date(2024, 3, 2, 10, 0, 0, 0, time.UTC)
	editedAt := commentAt.Add(time.Hour)
	if _, err := st.db.Exec(`UPDATE comments SET created_at = ?, updated_at = ? WHERE id = ?`, commentAt, editedAt, byLinh.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE comments SET created_at = ?, updated_at = ? WHERE id = ?`, commentAt, commentAt, byAdmin.ID); err != nil {
		t.Fatal(err)
	}

	roundTrip := func(src, dst string) *Issue {
		t.Helper()
		b, err := st.ExportProjectJSON(src)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(b)
		var back ExportBundle
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatal(err)
		}
		back.Project.Key, back.Project.Name = dst, dst
		if _, err := st.ImportProjectJSON(admin.ID, &back); err != nil {
			t.Fatalf("import %s: %v", dst, err)
		}
		got, err := st.GetIssue(dst + "-1")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for _, key := range []string{"DST", "AGAIN"} {
		src := "SRC"
		if key == "AGAIN" {
			src = "DST" // a second round trip of the imported copy
		}
		got := roundTrip(src, key)
		if !got.CreatedAt.Equal(issueAt) {
			t.Fatalf("%s: issue created_at %v, want %v", key, got.CreatedAt, issueAt)
		}
		comments, err := st.ListComments(got.ID)
		if err != nil || len(comments) != 2 {
			t.Fatalf("%s: comments %+v %v", key, comments, err)
		}
		if comments[0].Body != "**Linh (Trần)** · 2024-03-02\n\nfrom Linh" {
			t.Fatalf("%s: Linh's comment body %q", key, comments[0].Body)
		}
		if !comments[0].UpdatedAt.Equal(editedAt) {
			t.Fatalf("%s: edited comment updated_at %v, want %v", key, comments[0].UpdatedAt, editedAt)
		}
		if comments[1].Body != "from Admin" || !comments[1].UpdatedAt.Equal(comments[1].CreatedAt) {
			t.Fatalf("%s: the importer's own comment: %+v", key, comments[1])
		}
	}

	// Another user imports the copy, whose comments are stored as Admin's: a
	// line naming Linh is not trusted on an Admin comment (anyone could type
	// it), so Admin is named above it; Admin's own comment now names Admin.
	b3, err := st.ExportProjectJSON("DST")
	if err != nil {
		t.Fatal(err)
	}
	b3.Project.Key, b3.Project.Name = "BYLINH", "By Linh"
	if _, err := st.ImportProjectJSON(linh.ID, b3); err != nil {
		t.Fatalf("import as Linh: %v", err)
	}
	bl, _ := st.GetIssue("BYLINH-1")
	blc, _ := st.ListComments(bl.ID)
	if len(blc) != 2 || blc[0].Body != "**Admin** · 2024-03-02\n\n**Linh (Trần)** · 2024-03-02\n\nfrom Linh" || blc[1].Body != "**Admin** · 2024-03-02\n\nfrom Admin" {
		t.Fatalf("imported by another user: %+v", blc)
	}

	// A hand-written bundle: an updated_at before created_at is not an
	// edit, and an author name cannot break out of the bold first line.
	at := time.Date(2024, 3, 2, 10, 0, 0, 0, time.UTC)
	hand := &ExportBundle{Project: Project{Key: "HAND", Name: "Hand"}, Issues: []ExportIssue{{
		Identifier: "H-1", Title: "t",
		Comments: []ExportComment{
			{Author: "Eve", Body: "earlier update", CreatedAt: at, UpdatedAt: at.Add(-time.Hour)},
			{Author: "a*b`c\r# h\nx", Body: "odd name", CreatedAt: at},
		},
	}}}
	if _, err := st.ImportProjectJSON(admin.ID, hand); err != nil {
		t.Fatalf("hand-written bundle: %v", err)
	}
	h, _ := st.GetIssue("HAND-1")
	hc, _ := st.ListComments(h.ID)
	if len(hc) != 2 || !hc[0].UpdatedAt.Equal(hc[0].CreatedAt) {
		t.Fatalf("updated_at before created_at: %+v", hc)
	}
	if hc[1].Body != "**ab'c # h x** · 2024-03-02\n\nodd name" {
		t.Fatalf("odd author name: %q", hc[1].Body)
	}

	// An issue date that cannot be stored is refused before anything is
	// created.
	b, _ := st.ExportProjectJSON("SRC")
	b.Project.Key = "BAD"
	b.Issues[0].CreatedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := st.ImportProjectJSON(admin.ID, b); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "SRC-1") {
		t.Fatalf("issue date after 9999: want a validation error naming SRC-1, got %v", err)
	}
	if _, err := st.GetProject("BAD"); err == nil {
		t.Fatal("refused import created the project")
	}
	b, _ = st.ExportProjectJSON("SRC")
	b.Project.Key = "BAD"
	b.Issues[0].Comments[0].UpdatedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	b.Issues[0].Comments[0].CreatedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) // both bad: created_at is named first
	if _, err := st.ImportProjectJSON(admin.ID, b); !errors.Is(err, ErrValidation) || !strings.Contains(err.Error(), "comment 1 on SRC-1 has created_at") {
		t.Fatalf("comment updated_at after 9999: want a validation error naming it, got %v", err)
	}
	if _, err := st.GetProject("BAD"); err == nil {
		t.Fatal("refused import created the project")
	}
}

// The batch importer, which shares authorLine, also writes no line for an
// author name with nothing left to show, rather than an empty bold one.
func TestBatchImportSkipsEmptyAuthorLine(t *testing.T) {
	st, admin, _ := importFixture(t)
	b := &ImportBatch{Source: "qa", Issues: []ImportIssue{{
		ExternalID: "1", Title: "t",
		Comments: []ImportComment{{ExternalID: "c", Author: "**", Body: "hello"}},
	}}}
	if _, err := st.ImportIssues(admin.ID, "DEV", b, false); err != nil {
		t.Fatal(err)
	}
	iss, _ := st.GetIssue("DEV-1")
	cs, _ := st.ListComments(iss.ID)
	if len(cs) != 1 || cs[0].Body != "hello" {
		t.Fatalf("comments: %+v", cs)
	}
}
