package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// qaTxCall is call without t, safe from any goroutine.
func qaTxCall(method, url, bearer, body string) (int, string, error) {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		return 0, "", err
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), err
}

// qaTxBundleJSON is a project file with n issues, each assigned to assignee,
// with a comment by someone else, a parent and a link.
func qaTxBundleJSON(key string, n int, assignee string) string {
	var issues, links []string
	for i := 1; i <= n; i++ {
		parent := ""
		if i > 1 {
			parent = fmt.Sprintf(`,"parent_identifier":"OLD-%d"`, i/2)
			links = append(links, fmt.Sprintf(`{"source":"OLD-%d","kind":"relates","target":"OLD-%d"}`, i-1, i))
		}
		issues = append(issues, fmt.Sprintf(`{"identifier":"OLD-%d","number":%d,"title":"t%d","assignee":%q%s,
			"comments":[{"author":"Somebody Else","body":"c%d"},{"author":"Admin","body":"mine %d"}]}`, i, i, i, assignee, parent, i, i))
	}
	return `{"project":{"key":"` + key + `","name":"N ` + key + `"},
		"labels":[{"name":"bug"}],"cycles":[{"name":"S1"}],
		"issues":[` + strings.Join(issues, ",") + `],"links":[` + strings.Join(links, ",") + `]}`
}

// Over HTTP: imports run while other clients read, write and check health.
// Nothing fails or deadlocks; each key is imported once (the rest get 409,
// leaving no partial project); the member assigned to every imported issue
// gets no notification, in the inbox or as an event; and the admin's stream
// gets one project.created per imported project.
func TestQAImportTxConcurrentHTTP(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	code := qaInvite(t, ts, admin)
	c, b := call(t, "POST", ts.URL+"/api/auth/accept-invite", "", `{"code":"`+code+`","email":"member@velo.dev","name":"Member","password":"password123"}`)
	if c != http.StatusCreated {
		t.Fatalf("accept invite: %d %s", c, b)
	}
	member := sessionOf(t, b)
	if c, b := call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`); c != http.StatusCreated {
		t.Fatalf("create DEV: %d %s", c, b)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute) // a guard against a hang only
	defer cancel()
	stream := func(tok string) *bufio.Reader {
		req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/api/events", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		r := bufio.NewReader(resp.Body)
		r.ReadString('\n') // connected
		return r
	}
	adminEvents, memberEvents := stream(admin), stream(member)

	const n = 150
	keys := []string{"AA", "BB", "AA", "CC", "BB", "AA"}
	var wg sync.WaitGroup
	var mu sync.Mutex
	var problems []string
	report := func(format string, args ...any) {
		mu.Lock()
		problems = append(problems, fmt.Sprintf(format, args...))
		mu.Unlock()
	}
	created := map[string]int{}
	for _, k := range keys {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, b, err := qaTxCall("POST", ts.URL+"/api/projects/import", admin, qaTxBundleJSON(k, n, "member@velo.dev"))
			switch {
			case err != nil:
				report("import %s: %v", k, err)
			case c == http.StatusCreated:
				mu.Lock()
				created[k]++
				mu.Unlock()
			case c != http.StatusConflict:
				report("import %s: %d %s", k, c, b)
			}
		}()
	}
	for i := range 8 {
		wg.Add(3)
		go func() {
			defer wg.Done()
			// A write that meets a running import gets a 503 and writes
			// nothing (gap 34); send it again, as the CLI and MCP do.
			for {
				c, b, err := qaTxCall("POST", ts.URL+"/api/issues", member, fmt.Sprintf(`{"project_ref":"DEV","title":"during %d"}`, i))
				if err == nil && c == http.StatusServiceUnavailable && ctx.Err() == nil {
					time.Sleep(50 * time.Millisecond)
					continue
				}
				if err != nil || c != http.StatusCreated {
					report("create issue: %d %s %v", c, b, err)
				}
				break
			}
		}()
		go func() {
			defer wg.Done()
			if c, b, err := qaTxCall("GET", ts.URL+"/api/health", "", ""); err != nil || c != http.StatusOK {
				report("health: %d %s %v", c, b, err)
			}
		}()
		go func() {
			defer wg.Done()
			c, b, err := qaTxCall("GET", ts.URL+"/api/projects", member, "")
			if err != nil || c != http.StatusOK {
				report("list projects: %d %s %v", c, b, err)
				return
			}
			var ps []struct {
				Key        string `json:"key"`
				IssueCount int    `json:"issue_count"`
			}
			_ = json.Unmarshal([]byte(b), &ps)
			for _, p := range ps {
				if p.Key != "DEV" && p.IssueCount != n {
					report("saw %s with %d of %d issues", p.Key, p.IssueCount, n)
				}
			}
		}()
	}
	wg.Wait()
	for _, p := range problems {
		t.Error(p)
	}
	for _, k := range []string{"AA", "BB", "CC"} {
		if created[k] != 1 {
			t.Errorf("%s imported %d times", k, created[k])
		}
		c, b := call(t, "GET", ts.URL+"/api/projects/"+k, member, "")
		if c != http.StatusOK || !strings.Contains(b, fmt.Sprintf(`"issue_count":%d`, n)) {
			t.Errorf("%s: %d %s", k, c, b)
		}
	}
	// The resent creates wrote each issue once: a 503 wrote nothing.
	if c, b := call(t, "GET", ts.URL+"/api/projects/DEV", member, ""); c != http.StatusOK || !strings.Contains(b, `"issue_count":8`) {
		t.Errorf("DEV after the creates: %d %s", c, b)
	}
	if c, b := call(t, "GET", ts.URL+"/api/notifications", member, ""); c != http.StatusOK || strings.Contains(b, `"kind"`) {
		t.Errorf("member's inbox after the imports: %d %s", c, b)
	}

	// A sentinel the member hears of: a comment by the admin on an issue the
	// member created watches. Any event before it came from the imports.
	c, b = call(t, "POST", ts.URL+"/api/issues/DEV-1/comments", admin, `{"body":"sentinel"}`)
	if c != http.StatusCreated {
		t.Fatalf("sentinel comment: %d %s", c, b)
	}
	for {
		line, err := memberEvents.ReadString('\n')
		if err != nil {
			t.Fatalf("member stream: %v", err)
		}
		if !strings.HasPrefix(line, "data:") || !strings.Contains(line, "notification.created") {
			continue
		}
		if !strings.Contains(line, "DEV-1") {
			t.Fatalf("the member got a notification from an import: %s", line)
		}
		break
	}
	seen := map[string]int{}
	for len(seen) < 3 {
		line, err := adminEvents.ReadString('\n')
		if err != nil {
			t.Fatalf("admin stream: %v (saw %v)", err, seen)
		}
		if !strings.HasPrefix(line, "data:") || !strings.Contains(line, "project.created") {
			continue
		}
		for _, k := range []string{"AA", "BB", "CC"} {
			if strings.Contains(line, `"key":"`+k+`"`) {
				seen[k]++
			}
		}
	}
}
