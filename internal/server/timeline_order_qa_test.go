package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA for fix/timeline-order over HTTP: the detail read, /comments,
// /activities and the issue's links all list in write order, even when the
// stored timestamps run backwards.

func qaReverseClock(t *testing.T, st *db.Store) {
	t.Helper()
	base := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, table := range []string{"comments", "activities", "issue_links"} {
		if _, err := st.DB().Exec(`UPDATE `+table+` SET created_at = datetime(?, '-' || rowid || ' seconds')`, base.Format("2006-01-02 15:04:05")); err != nil {
			t.Fatal(err)
		}
	}
	// Check the rewrite really reversed them.
	var bad int
	if err := st.DB().QueryRow(`SELECT COUNT(*) FROM comments a JOIN comments b ON a.rowid < b.rowid AND a.created_at <= b.created_at`).Scan(&bad); err != nil {
		t.Fatal(err)
	}
	if bad != 0 {
		t.Fatalf("setup: %d comment pairs not reversed", bad)
	}
}

func TestQATimelineHTTPEndpointsAgreeOnWriteOrder(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	users, _ := srv.store.ListUsers()
	tok, _, err := srv.store.CreateAPIToken(users[0].ID, "Agent", db.TokenScope{Projects: []string{"DEV"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"A", "B", "C", "D"} {
		desc := ""
		if title == "A" {
			desc = `,"description":"- [ ] one\n- [ ] two"`
		}
		if code, b := call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"`+title+`"`+desc+`}`); code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", title, code, b)
		}
	}

	var commentIDs []string
	addComment := func(bearer, text string) {
		t.Helper()
		code, b := call(t, "POST", ts.URL+"/api/issues/DEV-1/comments", bearer, `{"body":"`+text+`"}`)
		if code != http.StatusCreated && code != http.StatusOK {
			t.Fatalf("comment %s: %d %s", text, code, b)
		}
		var cm struct{ ID string }
		_ = json.Unmarshal([]byte(b), &cm)
		commentIDs = append(commentIDs, cm.ID)
	}
	must := func(method, path, bearer, payload string) {
		t.Helper()
		if code, b := call(t, method, ts.URL+path, bearer, payload); code >= 300 {
			t.Fatalf("%s %s: %d %s", method, path, code, b)
		}
	}
	// Rapid mixed writes from a session and a token.
	addComment(admin, "one")
	must("PATCH", "/api/issues/DEV-1", tok, `{"priority":2}`)
	addComment(tok, "two")
	must("POST", "/api/issues/DEV-3/links", admin, `{"kind":"relates","target":"DEV-1"}`) // DEV-1 as target
	must("POST", "/api/issues/DEV-1/links", tok, `{"kind":"relates","target":"DEV-2"}`)   // DEV-1 as source
	must("POST", "/api/issues/DEV-1/checklist", tok, `{"item":"two"}`)
	addComment(admin, "three")
	must("POST", "/api/issues/DEV-1/claim", tok, ``)
	must("POST", "/api/issues/DEV-4/links", admin, `{"kind":"duplicates","target":"DEV-1"}`)
	must("PATCH", "/api/comments/"+commentIDs[0], admin, `{"body":"one edited"}`)
	must("DELETE", "/api/comments/"+commentIDs[2], admin, ``) // the newest: its rowid is reused
	addComment(tok, "four")
	must("PATCH", "/api/issues/DEV-1", admin, `{"title":"A2"}`)

	qaReverseClock(t, srv.store)

	var detail struct {
		Issue struct {
			Links []struct {
				Kind  string `json:"kind"`
				Issue struct {
					Identifier string `json:"identifier"`
				} `json:"issue"`
			} `json:"links"`
		} `json:"issue"`
		Comments   []db.Comment  `json:"comments"`
		Activities []db.Activity `json:"activities"`
	}
	code, b := call(t, "GET", ts.URL+"/api/issues/DEV-1?detail=1", tok, "")
	if code != http.StatusOK {
		t.Fatalf("detail: %d %s", code, b)
	}
	if err := json.Unmarshal([]byte(b), &detail); err != nil {
		t.Fatal(err)
	}
	var bodies []string
	for _, c := range detail.Comments {
		bodies = append(bodies, c.Body)
	}
	if want := []string{"one edited", "two", "four"}; !slices.Equal(bodies, want) {
		t.Fatalf("detail comments:\nwant %v\ngot  %v", want, bodies)
	}
	var acts []string
	for _, a := range detail.Activities {
		acts = append(acts, a.Action+":"+a.Field+":"+a.NewValue)
	}
	wantActs := []string{
		"created::",
		"updated:priority:Medium",
		"updated:link:relates DEV-3",
		"updated:link:relates DEV-2",
		"updated:checklist:checked: two",
		"updated:state:In Progress",
		"updated:assignee:Admin",
		"updated:link:duplicated_by DEV-4",
		"updated:title:A2",
	}
	if !slices.Equal(acts, wantActs) {
		t.Fatalf("detail activities:\nwant %v\ngot  %v", wantActs, acts)
	}
	var links []string
	for _, l := range detail.Issue.Links {
		links = append(links, l.Kind+" "+l.Issue.Identifier)
	}
	if want := []string{"relates DEV-3", "relates DEV-2", "duplicated_by DEV-4"}; !slices.Equal(links, want) {
		t.Fatalf("detail links:\nwant %v\ngot  %v", want, links)
	}

	// /comments and /activities agree with the detail read.
	var cs []db.Comment
	code, b = call(t, "GET", ts.URL+"/api/issues/DEV-1/comments", admin, "")
	if code != http.StatusOK || json.Unmarshal([]byte(b), &cs) != nil {
		t.Fatalf("/comments: %d %s", code, b)
	}
	if len(cs) != len(detail.Comments) {
		t.Fatalf("/comments has %d, detail %d", len(cs), len(detail.Comments))
	}
	for i := range cs {
		if cs[i].ID != detail.Comments[i].ID {
			t.Fatalf("/comments order differs at %d", i)
		}
	}
	var as []db.Activity
	code, b = call(t, "GET", ts.URL+"/api/issues/DEV-1/activities", admin, "")
	if code != http.StatusOK || json.Unmarshal([]byte(b), &as) != nil {
		t.Fatalf("/activities: %d %s", code, b)
	}
	if len(as) != len(detail.Activities) {
		t.Fatalf("/activities has %d, detail %d", len(as), len(detail.Activities))
	}
	for i := range as {
		if as[i].ID != detail.Activities[i].ID {
			t.Fatalf("/activities order differs at %d", i)
		}
	}
	// created_at is still returned, as stored (now backwards).
	if !cs[0].CreatedAt.After(cs[len(cs)-1].CreatedAt) {
		t.Fatalf("created_at should come back as stored: %v .. %v", cs[0].CreatedAt, cs[len(cs)-1].CreatedAt)
	}
}

// A batch import over HTTP lists comments in sent order, not date order.
func TestQATimelineHTTPImportCommentOrder(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	batch := `{"source":"github","issues":[{"external_id":"o/r#1","title":"x","comments":[
		{"external_id":"c2","body":"second sent, 2021","created_at":"2021-01-01T00:00:00Z"},
		{"external_id":"c1","body":"first sent... no, 2019","created_at":"2019-01-01T00:00:00Z"},
		{"external_id":"c3","body":"third sent, 2025","created_at":"2025-01-01T00:00:00Z"}]}]}`
	if code, b := call(t, "POST", ts.URL+"/api/projects/DEV/import", admin, batch); code != http.StatusOK {
		t.Fatalf("import: %d %s", code, b)
	}
	var cs []db.Comment
	_, b := call(t, "GET", ts.URL+"/api/issues/DEV-1/comments", admin, "")
	if err := json.Unmarshal([]byte(b), &cs); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cs {
		got = append(got, fmt.Sprint(c.CreatedAt.Year()))
	}
	if want := []string{"2021", "2019", "2025"}; !slices.Equal(got, want) {
		t.Fatalf("imported comment years in list order: want %v got %v", want, got)
	}
}
