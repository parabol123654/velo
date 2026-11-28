package server

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// Through HTTP: a bundle with states gives exactly those states (GET
// /states), states: [] gives the defaults, an issue in an omitted default
// is a 400 naming it, and a token limited to one project cannot import.
func TestQAImportDefaultStatesHTTP(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)

	code, b := call(t, "POST", ts.URL+"/api/projects/import", admin,
		`{"project":{"key":"ONE","name":"One"},"states":[{"name":" Mở ","category":"unstarted","position":0},{"name":"Xong","category":"completed","color":"#00ff00","position":0}],
		  "issues":[{"identifier":"O-1","title":"a","state_name":"MỞ"},{"identifier":"O-2","title":"b","state_name":"xong"}]}`)
	if code != http.StatusCreated {
		t.Fatalf("import: %d %s", code, b)
	}
	code, b = call(t, "GET", ts.URL+"/api/projects/ONE/states", admin, "")
	var states []db.WorkflowState
	if err := json.Unmarshal([]byte(b), &states); code != http.StatusOK || err != nil {
		t.Fatalf("states: %d %s", code, b)
	}
	var got []string
	for _, s := range states {
		got = append(got, s.Name+"/"+s.Category+"/"+s.Color)
	}
	if strings.Join(got, ",") != "Mở/unstarted/#64748b,Xong/completed/#00ff00" {
		t.Fatalf("states: %v", got)
	}
	if states[0].Position != 1000 || states[1].Position != 2000 {
		t.Fatalf("positions: %+v", states)
	}

	code, b = call(t, "POST", ts.URL+"/api/projects/import", admin, `{"project":{"key":"TWO","name":"Two"},"states":[],"issues":[{"identifier":"O-1","title":"a","state_name":"In Review"}]}`)
	if code != http.StatusCreated {
		t.Fatalf("states: [] import: %d %s", code, b)
	}
	if _, b := call(t, "GET", ts.URL+"/api/projects/TWO/states", admin, ""); strings.Count(b, `"id"`) != 6 {
		t.Fatalf("states: [] should give the 6 defaults: %s", b)
	}

	code, b = call(t, "POST", ts.URL+"/api/projects/import", admin, `{"project":{"key":"BAD","name":"Bad"},"states":[{"name":"Shipped","category":"completed"}],"issues":[{"identifier":"O-1","title":"a","state_name":"Shipped"},{"identifier":"O-2","title":"b","state_name":"Canceled"}]}`)
	if code != http.StatusBadRequest || !strings.Contains(b, `O-2: \"Canceled\"`) || strings.Contains(b, "O-1") {
		t.Fatalf("omitted default: %d %s", code, b)
	}
	if code, _ := call(t, "GET", ts.URL+"/api/projects/BAD", admin, ""); code != http.StatusNotFound {
		t.Fatalf("refused import created BAD: %d", code)
	}

	users, _ := srv.store.ListUsers()
	devTok, _, err := srv.store.CreateAPIToken(users[0].ID, "dev only", db.TokenScope{Projects: []string{"DEV"}})
	if err != nil {
		t.Fatal(err)
	}
	if code, b := call(t, "POST", ts.URL+"/api/projects/import", devTok, `{"project":{"key":"TOK","name":"Tok"},"states":[{"name":"A","category":"started"}]}`); code != http.StatusForbidden {
		t.Fatalf("import with a project-limited token: %d %s", code, b)
	}
}

// An import with states sends one project.created and no other event; a
// token limited to another project does not get it.
func TestQAImportDefaultStatesSSE(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	users, _ := srv.store.ListUsers()
	devTok, _, err := srv.store.CreateAPIToken(users[0].ID, "dev only", db.TokenScope{Projects: []string{"DEV"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type ev struct{ name, data string }
	stream := func(auth string) <-chan ev {
		req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
		req.Header.Set("Authorization", "Bearer "+auth)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		rd := bufio.NewReader(resp.Body)
		rd.ReadString('\n') // connected
		out := make(chan ev, 64)
		go func() {
			var name string
			for {
				line, err := rd.ReadString('\n')
				if err != nil {
					close(out)
					return
				}
				line = strings.TrimSpace(line)
				switch {
				case strings.HasPrefix(line, "event:"):
					name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
				case strings.HasPrefix(line, "data:"):
					out <- ev{name, strings.TrimSpace(strings.TrimPrefix(line, "data:"))}
				}
			}
		}()
		return out
	}
	all, dev := stream(admin), stream(devTok)

	code, b := call(t, "POST", ts.URL+"/api/projects/import", admin,
		`{"project":{"key":"NEW","name":"New"},"states":[{"name":"A","category":"unstarted"},{"name":"B","category":"completed"}],"issues":[{"identifier":"O-1","title":"a","state_name":"B"}]}`)
	if code != http.StatusCreated {
		t.Fatalf("import: %d %s", code, b)
	}
	// A marker event on DEV, seen by both streams, ends the window.
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"marker"}`)

	collect := func(ch <-chan ev) []ev {
		var got []ev
		for {
			select {
			case e, ok := <-ch:
				if !ok {
					return got
				}
				if strings.Contains(e.data, "marker") {
					return got
				}
				var m struct {
					Type string `json:"type"`
				}
				_ = json.Unmarshal([]byte(e.data), &m)
				if m.Type == "" { // the connected greeting
					continue
				}
				e.name = m.Type
				got = append(got, e)
			case <-ctx.Done():
				t.Fatalf("no marker event; got %v", got)
			}
		}
	}
	gotAll := collect(all)
	if len(gotAll) != 1 || gotAll[0].name != "project.created" || !strings.Contains(gotAll[0].data, `"key":"NEW"`) {
		t.Fatalf("admin events before the marker: %+v", gotAll)
	}
	if gotDev := collect(dev); len(gotDev) != 0 {
		t.Fatalf("DEV-limited token got events of NEW: %+v", gotDev)
	}
}

// A project imported without states of some categories, through HTTP:
// next, claim, the batch import and the GitHub webhook.
func TestQAImportDefaultStatesMissingCategoriesHTTP(t *testing.T) {
	ts, srv := newTestServer(t)
	const secret = "s3cret"
	srv.GitHubWebhookSecret = secret
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)

	// No unstarted, no completed.
	code, b := call(t, "POST", ts.URL+"/api/projects/import", admin,
		`{"project":{"key":"ODD","name":"Odd"},"states":[{"name":"Doing","category":"started","position":2},{"name":"Ideas","category":"backlog","position":1}],
		  "issues":[{"identifier":"O-1","title":"a"},{"identifier":"O-2","title":"b","state_name":"Doing"}]}`)
	if code != http.StatusCreated {
		t.Fatalf("import: %d %s", code, b)
	}
	code, b = call(t, "GET", ts.URL+"/api/issues/next?project=ODD", admin, "")
	if code != http.StatusOK || strings.TrimSpace(b) != "null" {
		t.Fatalf("next with no unstarted state: %d %s", code, b)
	}
	code, b = call(t, "POST", ts.URL+"/api/issues/ODD-1/claim", admin, "")
	if code != http.StatusOK || !strings.Contains(b, `"state_name":"Doing"`) {
		t.Fatalf("claim: %d %s", code, b)
	}
	code, b = call(t, "POST", ts.URL+"/api/projects/ODD/import", admin, `{"source":"qa","issues":[{"external_id":"x#1","title":"plain"},{"external_id":"x#2","title":"c","state_category":"completed"}]}`)
	if code != http.StatusBadRequest || !strings.Contains(b, "x#2") || !strings.Contains(b, "completed") {
		t.Fatalf("batch issue in a missing category: %d %s", code, b)
	}
	code, b = call(t, "POST", ts.URL+"/api/projects/ODD/import", admin, `{"source":"qa","issues":[{"external_id":"x#1","title":"plain"}]}`)
	if code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("batch import: %d %s", code, b)
	}
	if iss, err := srv.store.GetIssue("ODD-3"); err != nil || iss.StateName != "Ideas" {
		t.Fatalf("batch issue with no state: %+v %v", iss, err)
	}

}

// Bug (pre-existing on main, where a PATCHed category gives the same
// project; the import makes it a one-step bundle): a push saying "Fixes"
// for an issue of a project with no completed state answers 404 and stops,
// so the other issues the push closes stay open. The delivery should
// succeed, comment on ODD-1, leave it in Doing, and close STD-1.
func TestQAWebhookCloseInImportedProjectWithoutCompletedState(t *testing.T) {
	ts, srv := newTestServer(t)
	const secret = "s3cret"
	srv.GitHubWebhookSecret = secret
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	if code, b := call(t, "POST", ts.URL+"/api/projects/import", admin,
		`{"project":{"key":"ODD","name":"Odd"},"states":[{"name":"Doing","category":"started"}],"issues":[{"identifier":"O-1","title":"a"}]}`); code != http.StatusCreated {
		t.Fatalf("import ODD: %d %s", code, b)
	}
	if code, b := call(t, "POST", ts.URL+"/api/projects/import", admin, `{"project":{"key":"STD","name":"Std"},"issues":[{"identifier":"O-1","title":"a"}]}`); code != http.StatusCreated {
		t.Fatalf("import STD: %d %s", code, b)
	}

	push := `{"ref":"refs/heads/main","repository":{"default_branch":"main"},"commits":[
		{"id":"abc1234def","message":"Fixes ODD-1, fixes STD-1","url":"https://github.com/o/r/commit/abc1234def",
		 "author":{"name":"Dev","email":"admin@velo.dev"}}]}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(push))
	req, _ := http.NewRequest("POST", ts.URL+"/api/webhooks/github", strings.NewReader(push))
	req.Header.Set("X-GitHub-Event", "push")
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	odd, _ := srv.store.GetIssue("ODD-1")
	std, _ := srv.store.GetIssue("STD-1")
	cms, _ := srv.store.ListComments(odd.ID)
	if res.StatusCode != http.StatusOK || odd.StateName != "Doing" || len(cms) != 1 || std.StateName != "Done" {
		t.Fatalf("push closing an issue of a project with no completed state: status %d, ODD-1 in %s with %d comment(s), STD-1 in %s; want 200, Doing, 1, Done",
			res.StatusCode, odd.StateName, len(cms), std.StateName)
	}
}
