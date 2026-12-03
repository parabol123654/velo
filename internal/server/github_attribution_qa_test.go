package server

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA tests for GitHub webhook attribution: every webhook comment and close is
// made by the built-in GitHub user, whatever the commit's author email.

const qaGHSecret = "qa-secret"

func qaGHSend(t *testing.T, url, event, body string) (int, string) {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(qaGHSecret))
	mac.Write([]byte(body))
	req, _ := http.NewRequest("POST", url+"/api/webhooks/github", strings.NewReader(body))
	req.Header.Set("X-GitHub-Event", event)
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Errorf("webhook: %v", err)
		return 0, ""
	}
	defer res.Body.Close()
	var b strings.Builder
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		b.WriteString(sc.Text())
	}
	return res.StatusCode, b.String()
}

type qaCommit struct {
	ID      string `json:"id"`
	Message string `json:"message"`
	URL     string `json:"url"`
	Author  struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	} `json:"author"`
}

func qaPush(ref string, commits []qaCommit) string {
	b, _ := json.Marshal(map[string]any{
		"ref":        ref,
		"repository": map[string]string{"default_branch": "main"},
		"commits":    commits,
	})
	return string(b)
}

func qaNewCommit(id, msg, name, email string) qaCommit {
	c := qaCommit{ID: id, Message: msg, URL: "https://github.com/o/r/commit/" + id}
	c.Author.Name = name
	c.Author.Email = email
	return c
}

// qaGHSetup starts a server with the webhook on, an admin session and the
// given projects, each with n issues.
func qaGHSetup(t *testing.T, n int, keys ...string) (url string, srv *Server, admin string) {
	t.Helper()
	ts, srv := newTestServer(t)
	srv.GitHubWebhookSecret = qaGHSecret
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin = sessionOf(t, body)
	for _, k := range keys {
		if code, b := call(t, "POST", ts.URL+"/api/projects", admin, `{"key":"`+k+`","name":"`+k+`"}`); code != http.StatusCreated {
			t.Fatalf("create project %s: %d %s", k, code, b)
		}
		for i := 0; i < n; i++ {
			if code, b := call(t, "POST", ts.URL+"/api/issues", admin, fmt.Sprintf(`{"project_ref":%q,"title":"issue %d"}`, k, i+1)); code != http.StatusCreated {
				t.Fatalf("create issue: %d %s", code, b)
			}
		}
	}
	return ts.URL, srv, admin
}

func qaBotUsers(t *testing.T, srv *Server) []db.User {
	t.Helper()
	users, err := srv.store.ListUsers()
	if err != nil {
		t.Fatal(err)
	}
	var out []db.User
	for _, u := range users {
		if u.Email == "github-bot@velo.local" {
			out = append(out, u)
		}
	}
	return out
}

func qaComments(t *testing.T, srv *Server, ref string) []db.Comment {
	t.Helper()
	iss, err := srv.store.GetIssue(ref)
	if err != nil {
		t.Fatal(err)
	}
	cms, err := srv.store.ListComments(iss.ID)
	if err != nil {
		t.Fatal(err)
	}
	return cms
}

func TestQAGitHubPushAuthorEmailNeverPicksUser(t *testing.T) {
	url, srv, admin := qaGHSetup(t, 8, "DEV")
	if _, err := srv.store.CreateUserDirect("member@velo.dev", "Member", "password123", "member"); err != nil {
		t.Fatal(err)
	}
	off, err := srv.store.CreateUserDirect("off@velo.dev", "Off", "password123", "member")
	if err != nil {
		t.Fatal(err)
	}
	if code, b := call(t, "PATCH", url+"/api/users/"+off.ID, admin, `{"disabled":true}`); code != http.StatusOK {
		t.Fatalf("disable: %d %s", code, b)
	}
	gone, err := srv.store.CreateUserDirect("gone@velo.dev", "Gone", "password123", "member")
	if err != nil {
		t.Fatal(err)
	}
	if code, b := call(t, "DELETE", url+"/api/users/"+gone.ID, admin, ""); code != http.StatusOK && code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", code, b)
	}

	emails := []string{
		"admin@velo.dev",
		"  ADMIN@Velo.Dev  ",
		"member@velo.dev",
		"off@velo.dev",
		"gone@velo.dev",
		"github-bot@velo.local",
		"",
		"stranger@else.dev",
	}
	var commits []qaCommit
	for i, e := range emails {
		commits = append(commits, qaNewCommit(fmt.Sprintf("c%02d00000000", i), fmt.Sprintf("Fixes DEV-%d\n\nbody", i+1), fmt.Sprintf("Author %d", i), e))
	}
	if code, b := qaGHSend(t, url, "push", qaPush("refs/heads/main", commits)); code != http.StatusOK {
		t.Fatalf("push: %d %s", code, b)
	}

	bots := qaBotUsers(t, srv)
	if len(bots) != 1 {
		t.Fatalf("bot users = %+v, want exactly one", bots)
	}
	bot := bots[0]
	if bot.Name != "GitHub" || bot.Role != "member" || bot.DisabledAt != nil {
		t.Fatalf("bot user = %+v", bot)
	}
	for i, e := range emails {
		ref := fmt.Sprintf("DEV-%d", i+1)
		cms := qaComments(t, srv, ref)
		if len(cms) != 1 || cms[0].AuthorID != bot.ID || cms[0].AuthorName != "GitHub" || cms[0].Via != "" {
			t.Fatalf("%s (email %q) comments = %+v", ref, e, cms)
		}
		if !strings.Contains(cms[0].Body, fmt.Sprintf("(Author %d): Fixes %s", i, ref)) {
			t.Fatalf("%s comment does not name the author: %q", ref, cms[0].Body)
		}
		iss, _ := srv.store.GetIssue(ref)
		if iss.StateName != "Done" {
			t.Fatalf("%s state = %q", ref, iss.StateName)
		}
		acts, err := srv.store.ListActivities(iss.ID)
		if err != nil {
			t.Fatal(err)
		}
		var found bool
		for _, a := range acts {
			if a.Field == "state" {
				found = true
				if a.ActorID != bot.ID || a.ActorName != "GitHub" {
					t.Fatalf("%s close activity by %q (%s), want GitHub", ref, a.ActorName, a.ActorID)
				}
			}
		}
		if !found {
			t.Fatalf("%s: no state activity in %+v", ref, acts)
		}
	}

	// Comments are also listed as GitHub's through the HTTP API.
	_, b := call(t, "GET", url+"/api/issues/DEV-1/comments", admin, "")
	if !strings.Contains(b, `"author_name":"GitHub"`) || strings.Contains(b, `"author_name":"Admin"`) {
		t.Fatalf("API comments: %s", b)
	}

	// The GitHub user cannot log in, with any password.
	for _, pw := range []string{"!", "", "password123", "github"} {
		code, body := call(t, "POST", url+"/api/auth/login", "", fmt.Sprintf(`{"email":"github-bot@velo.local","password":%q}`, pw))
		if code == http.StatusOK || strings.Contains(body, "session_token") {
			t.Fatalf("GitHub user logged in with %q: %d %s", pw, code, body)
		}
	}
}

func TestQAGitHubNoReferencesCreatesNoBot(t *testing.T) {
	url, srv, _ := qaGHSetup(t, 1, "DEV")
	push := qaPush("refs/heads/main", []qaCommit{
		qaNewCommit("aaaa000000", "plain commit", "A", "admin@velo.dev"),
		qaNewCommit("bbbb000000", "lowercase dev-1 is not a mention", "B", "b@x"),
	})
	if code, b := qaGHSend(t, url, "push", push); code != http.StatusOK {
		t.Fatalf("push: %d %s", code, b)
	}
	if code, b := qaGHSend(t, url, "push", qaPush("refs/heads/main", nil)); code != http.StatusOK {
		t.Fatalf("empty push: %d %s", code, b)
	}
	pr := `{"action":"opened","repository":{"default_branch":"main"},"pull_request":{"number":1,"title":"no refs","body":"","html_url":"https://github.com/o/r/pull/1","merged":false,"base":{"ref":"main"}}}`
	if code, b := qaGHSend(t, url, "pull_request", pr); code != http.StatusOK {
		t.Fatalf("pr: %d %s", code, b)
	}
	if code, b := qaGHSend(t, url, "ping", `{"zen":"x"}`); code != http.StatusOK {
		t.Fatalf("ping: %d %s", code, b)
	}
	if bots := qaBotUsers(t, srv); len(bots) != 0 {
		t.Fatalf("bot user created without any reference: %+v", bots)
	}
	if cms := qaComments(t, srv, "DEV-1"); len(cms) != 0 {
		t.Fatalf("comments = %+v", cms)
	}
}

// readSSE collects SSE data lines until stop matches a line or ctx ends.
func qaReadSSE(t *testing.T, ctx context.Context, url, bearer string) (lines <-chan string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, "GET", url+"/api/events", nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("events: %d", resp.StatusCode)
	}
	rd := bufio.NewReader(resp.Body)
	if l, _ := rd.ReadString('\n'); !strings.HasPrefix(l, "event: connected") {
		t.Fatalf("first line %q", l)
	}
	ch := make(chan string, 1024)
	go func() {
		defer resp.Body.Close()
		defer close(ch)
		for {
			l, err := rd.ReadString('\n')
			if err != nil {
				return
			}
			if strings.HasPrefix(l, "data: ") {
				ch <- l
			}
		}
	}()
	return ch
}

func TestQAGitHubManyCommitsAcrossProjectsSSEAndRedelivery(t *testing.T) {
	url, srv, admin := qaGHSetup(t, 5, "DEV", "OPS")
	projects, _ := srv.store.ListProjects()
	var devID string
	for _, p := range projects {
		if p.Key == "DEV" {
			devID = p.ID
		}
	}
	users, _ := srv.store.ListUsers()
	devTok, _, err := srv.store.CreateAPIToken(users[0].ID, "dev only", db.TokenScope{Projects: []string{"DEV"}})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	devLines := qaReadSSE(t, ctx, url, devTok)
	allLines := qaReadSSE(t, ctx, url, admin)

	var commits []qaCommit
	for i := 1; i <= 5; i++ {
		commits = append(commits,
			qaNewCommit(fmt.Sprintf("d%d00000000", i), fmt.Sprintf("Fixes DEV-%d, fixes OPS-%d, see DEV-99", i, i), "Dev Person", "admin@velo.dev"),
			qaNewCommit(fmt.Sprintf("e%d00000000", i), fmt.Sprintf("refs OPS-%d DEV-%d", i, i), "Ops Person", "ops@velo.dev"))
	}
	push := qaPush("refs/heads/main", commits)
	if code, b := qaGHSend(t, url, "push", push); code != http.StatusOK {
		t.Fatalf("push: %d %s", code, b)
	}
	// Redelivery adds nothing and is still accepted.
	if code, b := qaGHSend(t, url, "push", push); code != http.StatusOK {
		t.Fatalf("redelivery: %d %s", code, b)
	}
	bots := qaBotUsers(t, srv)
	if len(bots) != 1 {
		t.Fatalf("bot users = %+v", bots)
	}
	for _, k := range []string{"DEV", "OPS"} {
		for i := 1; i <= 5; i++ {
			ref := fmt.Sprintf("%s-%d", k, i)
			cms := qaComments(t, srv, ref)
			if len(cms) != 2 {
				t.Fatalf("%s has %d comments, want 2: %+v", ref, len(cms), cms)
			}
			for _, c := range cms {
				if c.AuthorID != bots[0].ID {
					t.Fatalf("%s comment by %q", ref, c.AuthorName)
				}
			}
			if iss, _ := srv.store.GetIssue(ref); iss.StateName != "Done" {
				t.Fatalf("%s state %q", ref, iss.StateName)
			}
		}
	}

	devIssues := map[string]bool{}
	for i := 1; i <= 5; i++ {
		iss, _ := srv.store.GetIssue(fmt.Sprintf("DEV-%d", i))
		devIssues[iss.ID] = true
	}

	// Sentinel in DEV so both streams have a known last event.
	call(t, "POST", url+"/api/issues", admin, `{"project_ref":"DEV","title":"qa sentinel"}`)

	count := func(name string, lines <-chan string, allowOPS bool) (comments, updates int) {
		t.Helper()
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("%s stream ended early", name)
				}
				var ev struct {
					Type    string          `json:"type"`
					Payload json.RawMessage `json:"payload"`
				}
				if err := json.Unmarshal([]byte(strings.TrimPrefix(l, "data: ")), &ev); err != nil {
					t.Fatalf("bad event %s", l)
				}
				switch ev.Type {
				case "comment.created":
					comments++
					var c db.Comment
					_ = json.Unmarshal(ev.Payload, &c)
					if c.AuthorID != bots[0].ID {
						t.Fatalf("%s: comment event by %q", name, c.AuthorName)
					}
					if !allowOPS && !devIssues[c.IssueID] {
						t.Fatalf("%s: comment event from another project: %s", name, l)
					}
				case "issue.updated":
					updates++
					var iss db.Issue
					_ = json.Unmarshal(ev.Payload, &iss)
					if !allowOPS && iss.ProjectID != devID {
						t.Fatalf("%s: issue.updated from another project: %s", name, l)
					}
				}
				if strings.Contains(l, "qa sentinel") {
					return
				}
			case <-ctx.Done():
				t.Fatalf("%s: timed out", name)
			}
		}
	}
	if c, u := count("dev-only", devLines, false); c != 10 || u != 5 {
		t.Fatalf("dev-only stream: %d comment events, %d updates; want 10, 5", c, u)
	}
	if c, u := count("admin", allLines, true); c != 20 || u != 10 {
		t.Fatalf("admin stream: %d comment events, %d updates; want 20, 10", c, u)
	}
}

func TestQAGitHubPullRequestPostedAsGitHub(t *testing.T) {
	url, srv, _ := qaGHSetup(t, 2, "DEV")
	pr := func(action string, merged bool, base string) string {
		return fmt.Sprintf(`{"action":%q,"sender":{"login":"admin"},"repository":{"default_branch":"main"},"pull_request":{"number":9,
			"title":"Fix DEV-2","body":"Closes DEV-1","html_url":"https://github.com/o/r/pull/9","merged":%v,"base":{"ref":%q},
			"user":{"login":"admin","email":"admin@velo.dev"}}}`, action, merged, base)
	}
	for _, p := range []string{pr("opened", false, "main"), pr("opened", false, "main"), pr("closed", true, "main"), pr("closed", true, "main")} {
		if code, b := qaGHSend(t, url, "pull_request", p); code != http.StatusOK {
			t.Fatalf("pr: %d %s", code, b)
		}
	}
	bot := qaBotUsers(t, srv)
	if len(bot) != 1 {
		t.Fatalf("bots %+v", bot)
	}
	c1 := qaComments(t, srv, "DEV-1")
	if len(c1) != 2 || c1[0].AuthorID != bot[0].ID || c1[1].AuthorID != bot[0].ID {
		t.Fatalf("DEV-1 comments %+v", c1)
	}
	c2 := qaComments(t, srv, "DEV-2")
	if len(c2) != 2 || c2[0].AuthorID != bot[0].ID || c2[1].AuthorID != bot[0].ID {
		t.Fatalf("DEV-2 comments %+v", c2)
	}
	iss, _ := srv.store.GetIssue("DEV-1")
	if iss.StateName != "Done" {
		t.Fatalf("DEV-1 state %q", iss.StateName)
	}
	acts, _ := srv.store.ListActivities(iss.ID)
	for _, a := range acts {
		if a.Field == "state" && a.ActorID != bot[0].ID {
			t.Fatalf("close activity by %q", a.ActorName)
		}
	}
	// "Fix DEV-2" in the title closes only on merge into the default branch; merged above.
	if iss2, _ := srv.store.GetIssue("DEV-2"); iss2.StateName != "Done" {
		t.Fatalf("DEV-2 state %q", iss2.StateName)
	}
}

// Parallel redeliveries of one push must still leave one comment per issue.
func TestQAGitHubConcurrentRedeliveryIsIdempotent(t *testing.T) {
	url, srv, _ := qaGHSetup(t, 3, "DEV")
	push := qaPush("refs/heads/main", []qaCommit{
		qaNewCommit("f100000000", "Fixes DEV-1, refs DEV-2 DEV-3", "A", "nobody@else.dev"),
	})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, b := qaGHSend(t, url, "push", push); code != http.StatusOK {
				t.Errorf("push: %d %s", code, b)
			}
		}()
	}
	wg.Wait()
	if bots := qaBotUsers(t, srv); len(bots) != 1 {
		t.Fatalf("bot users = %+v", bots)
	}
	for _, ref := range []string{"DEV-1", "DEV-2", "DEV-3"} {
		if cms := qaComments(t, srv, ref); len(cms) != 1 {
			t.Errorf("%s has %d comments after parallel redelivery, want 1", ref, len(cms))
		}
	}
}

// The GitHub user's email must not be one a person can sign up with: if
// someone registers it before the first webhook, webhook comments and closes
// are made in that person's account, which can log in.
func TestQAGitHubBotEmailCannotBeClaimedByAPerson(t *testing.T) {
	url, srv, admin := qaGHSetup(t, 1, "DEV")
	code, b := call(t, "POST", url+"/api/invites", admin, `{"role":"member"}`)
	if code != http.StatusCreated {
		t.Fatalf("invite: %d %s", code, b)
	}
	var inv db.Invite
	_ = json.Unmarshal([]byte(b), &inv)
	code, b = call(t, "POST", url+"/api/auth/accept-invite", "", fmt.Sprintf(`{"code":%q,"email":"GitHub-Bot@velo.local","name":"Person","password":"password123"}`, inv.Code))
	if code != http.StatusBadRequest {
		t.Fatalf("registering the GitHub user's email: %d %s, want 400", code, b)
	}
	push := qaPush("refs/heads/main", []qaCommit{qaNewCommit("aa11000000", "Fixes DEV-1", "Someone", "x@y")})
	if code, b := qaGHSend(t, url, "push", push); code != http.StatusOK {
		t.Fatalf("push: %d %s", code, b)
	}
	cms := qaComments(t, srv, "DEV-1")
	if len(cms) != 1 {
		t.Fatalf("comments %+v", cms)
	}
	if cms[0].AuthorName != "GitHub" {
		t.Fatalf("the webhook comment was posted as %q (%s)", cms[0].AuthorName, cms[0].AuthorID)
	}
	// Whoever owns that email must not be able to log in.
	code, b = call(t, "POST", url+"/api/auth/login", "", `{"email":"github-bot@velo.local","password":"password123"}`)
	if code == http.StatusOK {
		t.Fatalf("the account webhook comments are posted as can log in: %s", b)
	}
}

// SPEC: the GitHub user cannot log in. An admin password reset must not
// change that.
func TestQAGitHubBotPasswordResetDoesNotEnableLogin(t *testing.T) {
	url, srv, admin := qaGHSetup(t, 1, "DEV")
	push := qaPush("refs/heads/main", []qaCommit{qaNewCommit("bb22000000", "refs DEV-1", "Someone", "x@y")})
	if code, b := qaGHSend(t, url, "push", push); code != http.StatusOK {
		t.Fatalf("push: %d %s", code, b)
	}
	bots := qaBotUsers(t, srv)
	if len(bots) != 1 {
		t.Fatalf("bots %+v", bots)
	}
	if code, b := call(t, "POST", url+"/api/users/"+bots[0].ID+"/password", admin, `{"password":"newpass123"}`); code != http.StatusBadRequest {
		t.Fatalf("resetting the GitHub user's password: %d %s, want 400", code, b)
	}
	code, b := call(t, "POST", url+"/api/auth/login", "", `{"email":"github-bot@velo.local","password":"newpass123"}`)
	if code == http.StatusOK {
		t.Fatalf("GitHub user logged in after an admin password reset: %s", b)
	}
}

// Observation: a disabled GitHub user still posts (no assertion on the policy,
// only that the webhook keeps working and does not fall back to another user).
func TestQAGitHubDisabledBotStillAttributedToBot(t *testing.T) {
	url, srv, admin := qaGHSetup(t, 2, "DEV")
	push := qaPush("refs/heads/main", []qaCommit{qaNewCommit("cc33000000", "refs DEV-1", "Someone", "nobody@else.dev")})
	if code, b := qaGHSend(t, url, "push", push); code != http.StatusOK {
		t.Fatalf("push: %d %s", code, b)
	}
	bots := qaBotUsers(t, srv)
	if code, b := call(t, "PATCH", url+"/api/users/"+bots[0].ID, admin, `{"disabled":true}`); code != http.StatusOK {
		t.Fatalf("disable bot: %d %s", code, b)
	}
	push = qaPush("refs/heads/main", []qaCommit{qaNewCommit("dd44000000", "Fixes DEV-2", "Someone", "nobody@else.dev")})
	if code, b := qaGHSend(t, url, "push", push); code != http.StatusOK {
		t.Fatalf("push: %d %s", code, b)
	}
	cms := qaComments(t, srv, "DEV-2")
	if len(cms) != 1 || cms[0].AuthorID != bots[0].ID {
		t.Fatalf("DEV-2 comments %+v", cms)
	}
	if n := len(qaBotUsers(t, srv)); n != 1 {
		t.Fatalf("%d bot users", n)
	}
}
