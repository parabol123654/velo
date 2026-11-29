package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

func qaLabelNames(t *testing.T, body string) []string {
	t.Helper()
	var labels []db.Label
	if err := json.Unmarshal([]byte(body), &labels); err != nil {
		t.Fatalf("labels JSON: %v: %s", err, body)
	}
	var out []string
	for _, l := range labels {
		out = append(out, l.Name+"/"+l.Color)
	}
	return out
}

// Through HTTP: wrong types and blank names in labels are 400s that create
// nothing; [] gives no labels (GET /labels and the board's project view),
// null and a missing key the defaults; an issue naming a default the list
// omits is a 400 naming it; label: queries work on the imported project.
func TestQAImportLabelsHTTP(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)

	for _, labels := range []string{`{}`, `"bug"`, `[1]`, `[{"name":5}]`, `[{"name":"x","color":7}]`, `[null]`, `[{"name":"  "}]`, `[{"name":"ok"},{}]`} {
		code, b := call(t, "POST", ts.URL+"/api/projects/import", admin, `{"project":{"key":"BAD","name":"Bad"},"labels":`+labels+`}`)
		if code != http.StatusBadRequest {
			t.Fatalf("labels %s: %d %s", labels, code, b)
		}
		if code, _ := call(t, "GET", ts.URL+"/api/projects/BAD", admin, ""); code != http.StatusNotFound {
			t.Fatalf("labels %s: refused import created the project: %d", labels, code)
		}
	}

	code, b := call(t, "POST", ts.URL+"/api/projects/import", admin, `{"project":{"key":"BAD","name":"Bad"},"labels":[],"issues":[{"identifier":"O-1","title":"a"},{"identifier":"O-2","title":"b","labels":["chore"]}]}`)
	if code != http.StatusBadRequest || !strings.Contains(b, `O-2: \"chore\"`) || strings.Contains(b, "O-1") {
		t.Fatalf("labels: [] with an issue labeled chore: %d %s", code, b)
	}
	if code, _ := call(t, "GET", ts.URL+"/api/projects/BAD", admin, ""); code != http.StatusNotFound {
		t.Fatalf("refused import created the project: %d", code)
	}

	code, b = call(t, "POST", ts.URL+"/api/projects/import", admin, `{"project":{"key":"NONE","name":"None"},"labels":[],"issues":[{"identifier":"O-1","title":"a","labels":[]}]}`)
	if code != http.StatusCreated {
		t.Fatalf("labels: []: %d %s", code, b)
	}
	if _, b := call(t, "GET", ts.URL+"/api/projects/NONE/labels", admin, ""); strings.TrimSpace(b) != "[]" {
		t.Fatalf("labels of NONE: %s", b)
	}
	_, b = call(t, "GET", ts.URL+"/api/projects/NONE", admin, "")
	var view struct {
		Labels []db.Label `json:"labels"`
	}
	if err := json.Unmarshal([]byte(b), &view); err != nil || view.Labels == nil || len(view.Labels) != 0 {
		t.Fatalf("project view of NONE: %v %s", err, b)
	}

	for _, key := range []string{"NUL", "MISS"} {
		labels := `"labels":null,`
		if key == "MISS" {
			labels = ""
		}
		code, b := call(t, "POST", ts.URL+"/api/projects/import", admin, `{"project":{"key":"`+key+`","name":"x"},`+labels+`"issues":[{"identifier":"O-1","title":"a","labels":["BUG"]}]}`)
		if code != http.StatusCreated {
			t.Fatalf("%s: %d %s", key, code, b)
		}
		_, b = call(t, "GET", ts.URL+"/api/projects/"+key+"/labels", admin, "")
		if got := qaLabelNames(t, b); !slices.Equal(got, []string{"bug/#ef4444", "chore/#64748b", "feature/#6366f1", "improvement/#0ea5e9"}) {
			t.Fatalf("%s labels: %v", key, got)
		}
	}

	code, b = call(t, "POST", ts.URL+"/api/projects/import", admin, `{"project":{"key":"UNI","name":"Uni"},
		"labels":[{"name":" lỗi ","color":"#101010"},{"name":"LỖI","color":"#202020"},{"name":"infra"}],
		"issues":[{"identifier":"O-1","title":"a","labels":["LỖI","INFRA"]},{"identifier":"O-2","title":"b","labels":["infra"]}]}`)
	if code != http.StatusCreated {
		t.Fatalf("UNI: %d %s", code, b)
	}
	_, b = call(t, "GET", ts.URL+"/api/projects/UNI/labels", admin, "")
	if got := qaLabelNames(t, b); !slices.Equal(got, []string{"infra/#6366f1", "lỗi/#101010"}) {
		t.Fatalf("UNI labels: %v", got)
	}
	count := func(q string) int {
		t.Helper()
		code, b := call(t, "GET", ts.URL+"/api/issues?project=UNI&q="+q, admin, "")
		var list []db.Issue
		if err := json.Unmarshal([]byte(b), &list); code != http.StatusOK || err != nil {
			t.Fatalf("q=%s: %d %s", q, code, b)
		}
		return len(list)
	}
	if n := count("label:infra"); n != 2 {
		t.Fatalf("label:infra: %d", n)
	}
	if n := count("label:l%E1%BB%97i"); n != 1 {
		t.Fatalf("label:lỗi: %d", n)
	}
	if n := count("label:bug"); n != 0 {
		t.Fatalf("label:bug on a project without bug: %d", n)
	}

	// The batch import and POST /labels into it use the default color.
	code, b = call(t, "POST", ts.URL+"/api/projects/NONE/import", admin, `{"source":"qa","issues":[{"external_id":"x#1","title":"a","labels":["bug","Bug"]}]}`)
	if code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("batch: %d %s", code, b)
	}
	if code, b := call(t, "POST", ts.URL+"/api/projects/NONE/labels", admin, `{"name":"chore"}`); code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("create label: %d %s", code, b)
	}
	_, b = call(t, "GET", ts.URL+"/api/projects/NONE/labels", admin, "")
	if got := qaLabelNames(t, b); !slices.Equal(got, []string{"bug/#6366f1", "chore/#6366f1"}) {
		t.Fatalf("NONE labels after batch and create: %v", got)
	}
}

// Read-only and project-limited tokens cannot import; no project is made.
func TestQAImportLabelsHTTPPermissions(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	users, _ := srv.store.ListUsers()
	ro, _, _ := srv.store.CreateAPIToken(users[0].ID, "ro", db.TokenScope{Access: "read"})
	dev, _, _ := srv.store.CreateAPIToken(users[0].ID, "dev", db.TokenScope{Projects: []string{"DEV"}})
	bundle := `{"project":{"key":"TOK","name":"Tok"},"labels":[{"name":"x"}]}`
	if code, b := call(t, "POST", ts.URL+"/api/projects/import", "", bundle); code != http.StatusUnauthorized {
		t.Fatalf("no login: %d %s", code, b)
	}
	for name, tok := range map[string]string{"read-only": ro, "project-limited": dev} {
		if code, b := call(t, "POST", ts.URL+"/api/projects/import", tok, bundle); code != http.StatusForbidden {
			t.Fatalf("%s token: %d %s", name, code, b)
		}
	}
	if _, err := srv.store.GetProject("TOK"); err == nil {
		t.Fatal("refused import created the project")
	}
}

// An import with labels sends only project.created (no label events); a
// token limited to another project gets nothing; a refused import sends
// nothing.
func TestQAImportLabelsSSE(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`)
	users, _ := srv.store.ListUsers()
	devTok, _, _ := srv.store.CreateAPIToken(users[0].ID, "dev only", db.TokenScope{Projects: []string{"DEV"}})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stream := func(auth string) <-chan string {
		req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
		req.Header.Set("Authorization", "Bearer "+auth)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		rd := bufio.NewReader(resp.Body)
		rd.ReadString('\n') // connected: subscribed
		out := make(chan string, 64)
		go func() {
			defer close(out)
			for {
				line, err := rd.ReadString('\n')
				if err != nil {
					return
				}
				if data, ok := strings.CutPrefix(strings.TrimSpace(line), "data:"); ok {
					out <- strings.TrimSpace(data)
				}
			}
		}()
		return out
	}
	all, dev := stream(admin), stream(devTok)

	if code, b := call(t, "POST", ts.URL+"/api/projects/import", admin, `{"project":{"key":"BAD","name":"B"},"labels":[],"issues":[{"identifier":"O-1","title":"a","labels":["bug"]}]}`); code != http.StatusBadRequest {
		t.Fatalf("refused import: %d %s", code, b)
	}
	if code, b := call(t, "POST", ts.URL+"/api/projects/import", admin, `{"project":{"key":"NEW","name":"New"},"labels":[{"name":"a"},{"name":"b"}],"issues":[{"identifier":"O-1","title":"t","labels":["A","b"]}]}`); code != http.StatusCreated {
		t.Fatalf("import: %d %s", code, b)
	}
	call(t, "POST", ts.URL+"/api/issues", admin, `{"project_ref":"DEV","title":"marker"}`)

	collect := func(ch <-chan string) []string {
		var got []string
		for {
			select {
			case data, ok := <-ch:
				if !ok {
					return got
				}
				if strings.Contains(data, "marker") {
					return got
				}
				var m struct {
					Type string `json:"type"`
				}
				_ = json.Unmarshal([]byte(data), &m)
				if m.Type != "" {
					got = append(got, m.Type+" "+data)
				}
			case <-ctx.Done():
				t.Fatalf("no marker; got %v", got)
			}
		}
	}
	gotAll := collect(all)
	if len(gotAll) != 1 || !strings.HasPrefix(gotAll[0], "project.created ") || !strings.Contains(gotAll[0], `"key":"NEW"`) {
		t.Fatalf("admin events: %v", gotAll)
	}
	if got := collect(dev); len(got) != 0 {
		t.Fatalf("DEV-limited token got: %v", got)
	}
}
