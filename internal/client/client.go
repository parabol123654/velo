package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

type Config struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func ConfigPath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "velo", "config.json")
}

func LoadConfig(flagURL, flagToken string) Config {
	cfg := Config{
		URL:   "http://127.0.0.1:8080",
		Token: "",
	}
	if b, err := os.ReadFile(ConfigPath()); err == nil {
		var saved Config
		if json.Unmarshal(b, &saved) == nil {
			if saved.URL != "" {
				cfg.URL = saved.URL
			}
			if saved.Token != "" {
				cfg.Token = saved.Token
			}
		}
	}
	if envURL := strings.TrimSpace(os.Getenv("VELO_URL")); envURL != "" {
		cfg.URL = envURL
	}
	if envTok := strings.TrimSpace(os.Getenv("VELO_TOKEN")); envTok != "" {
		cfg.Token = envTok
	}
	if strings.TrimSpace(flagURL) != "" {
		cfg.URL = strings.TrimSpace(flagURL)
	}
	if strings.TrimSpace(flagToken) != "" {
		cfg.Token = strings.TrimSpace(flagToken)
	}
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	return cfg
}

func SaveConfig(cfg Config) error {
	p := ConfigPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o600)
}

type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// APIError is an error answer from the server.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("API %d: %s", e.Status, e.Message) }

func New(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   strings.TrimSpace(token),
		http:    &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *Client) do(method, path string, in any, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	raw, err := c.doRaw(method, path, body)
	if err != nil {
		return err
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// busyTries is how many times a request is sent while the server answers
// 503 with Retry-After: it is busy with a large import and wrote nothing,
// so sending again is safe (Known gap 34).
const busyTries = 4

// busyWait sleeps before a retry; tests replace it.
var busyWait = time.Sleep

// doRaw sends an optional JSON body and returns the raw response body.
func (c *Client) doRaw(method, path string, body io.Reader) ([]byte, error) {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = io.ReadAll(body); err != nil {
			return nil, err
		}
	}
	for try := 1; ; try++ {
		raw, status, retryAfter, err := c.send(method, path, payload, body != nil)
		if err != nil {
			return nil, err
		}
		if status == http.StatusServiceUnavailable && retryAfter > 0 && try < busyTries {
			busyWait(min(retryAfter, 5*time.Second))
			continue
		}
		return checkStatus(raw, status)
	}
}

// send makes one request and reads the whole response.
func (c *Client) send(method, path string, payload []byte, hasBody bool) (raw []byte, status int, retryAfter time.Duration, err error) {
	var body io.Reader
	if hasBody {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequest(method, c.baseURL+path, body)
	if err != nil {
		return nil, 0, 0, err
	}
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("request %s %s failed: %w", method, path, err)
	}
	defer resp.Body.Close()
	if raw, err = io.ReadAll(resp.Body); err != nil {
		return nil, 0, 0, err
	}
	if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
		retryAfter = time.Duration(n) * time.Second
	}
	return raw, resp.StatusCode, retryAfter, nil
}

// checkStatus turns an error status into an *APIError.
func checkStatus(raw []byte, status int) ([]byte, error) {
	if status >= 400 {
		var apiErr struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &apiErr) == nil && apiErr.Error != "" {
			return nil, &APIError{Status: status, Message: apiErr.Error}
		}
		return nil, &APIError{Status: status, Message: strings.TrimSpace(string(raw))}
	}
	return raw, nil
}

// Whoami returns the user the token belongs to, or nil when the server does
// not accept the token.
func (c *Client) Whoami() (*db.User, error) {
	var out struct {
		User *db.User `json:"user"`
	}
	if err := c.do("GET", "/api/auth/status", nil, &out); err != nil {
		return nil, err
	}
	return out.User, nil
}

// Setup makes the first admin of a server that has no users yet, and
// returns a session token for it (see CreateToken and Logout).
func (c *Client) Setup(email, name, password string) (*db.User, string, error) {
	return c.session("/api/auth/setup", map[string]string{"email": email, "name": name, "password": password})
}

// Login signs in with an email and password and returns a session token.
func (c *Client) Login(email, password string) (*db.User, string, error) {
	return c.session("/api/auth/login", map[string]string{"email": email, "password": password})
}

func (c *Client) session(path string, in map[string]string) (*db.User, string, error) {
	var out struct {
		User         *db.User `json:"user"`
		SessionToken string   `json:"session_token"`
	}
	if err := c.do("POST", path, in, &out); err != nil {
		return nil, "", err
	}
	if out.User == nil || out.SessionToken == "" {
		return nil, "", fmt.Errorf("decode response: no user or session in the answer")
	}
	return out.User, out.SessionToken, nil
}

// CreateToken makes an API token with full access; the client must hold a
// session token (API tokens cannot make tokens).
// It returns the token and its ID (for DeleteToken).
func (c *Client) CreateToken(name string) (token, id string, err error) {
	var out struct {
		Token string `json:"token"`
		Meta  struct {
			ID string `json:"id"`
		} `json:"token_meta"`
	}
	if err := c.do("POST", "/api/tokens", map[string]string{"name": name}, &out); err != nil {
		return "", "", err
	}
	if out.Token == "" || out.Meta.ID == "" {
		return "", "", fmt.Errorf("decode response: no token in the answer")
	}
	return out.Token, out.Meta.ID, nil
}

// DeleteToken revokes one of the client's user's API tokens; like
// CreateToken it needs a session.
func (c *Client) DeleteToken(id string) error {
	return c.do("DELETE", "/api/tokens/"+url.PathEscape(id), nil, nil)
}

// Logout ends the client's session. The server reads the session from its
// cookie here, as a browser sends it.
func (c *Client) Logout() error {
	req, err := http.NewRequest("POST", c.baseURL+"/api/auth/logout", nil)
	if err != nil {
		return err
	}
	req.AddCookie(&http.Cookie{Name: "velo_session", Value: c.token})
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &APIError{Status: resp.StatusCode, Message: "logout failed"}
	}
	return nil
}

func (c *Client) ListProjects() ([]db.Project, error) {
	var out []db.Project
	return out, c.do("GET", "/api/projects", nil, &out)
}

func (c *Client) CreateProject(key, name, description string) (*db.Project, error) {
	var out db.Project
	err := c.do("POST", "/api/projects", map[string]string{
		"key":         key,
		"name":        name,
		"description": description,
	}, &out)
	return &out, err
}

// IssueQuery filters ListIssues. Empty fields are ignored. Assignee takes an
// ID, email, "me" or "none"; Cycle an ID, name or "none"; Parent an ID,
// identifier or "root"; Label an ID or name.
type IssueQuery struct {
	Project, State, Category, Query string
	Assignee, Cycle, Label, Parent  string
	Priority                        *int
	Limit                           int
	Unblocked                       bool // only issues with no unfinished blockers
}

func (c *Client) ListIssues(f IssueQuery) ([]db.Issue, error) {
	q := url.Values{}
	for k, v := range map[string]string{
		"project": f.Project, "state": f.State, "category": f.Category, "q": f.Query,
		"assignee": f.Assignee, "cycle": f.Cycle, "label": f.Label, "parent": f.Parent,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
	if f.Priority != nil {
		q.Set("priority", strconv.Itoa(*f.Priority))
	}
	if f.Limit > 0 {
		q.Set("limit", strconv.Itoa(f.Limit))
	}
	if f.Unblocked {
		q.Set("unblocked", "true")
	}
	path := "/api/issues"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out []db.Issue
	return out, c.do("GET", path, nil, &out)
}

type IssueDetail struct {
	Issue      db.Issue      `json:"issue"`
	Comments   []db.Comment  `json:"comments"`
	Activities []db.Activity `json:"activities"`
}

func (c *Client) GetIssueDetail(ref string) (*IssueDetail, error) {
	var out IssueDetail
	err := c.do("GET", "/api/issues/"+url.PathEscape(ref)+"?detail=1", nil, &out)
	return &out, err
}

func (c *Client) CreateIssue(in db.CreateIssueInput) (*db.Issue, error) {
	var out db.Issue
	err := c.do("POST", "/api/issues", in, &out)
	return &out, err
}

func (c *Client) UpdateIssue(ref string, patch db.UpdateIssueInput) (*db.Issue, error) {
	var out db.Issue
	err := c.do("PATCH", "/api/issues/"+url.PathEscape(ref), patch, &out)
	return &out, err
}

func (c *Client) AddComment(ref, body string) (*db.Comment, error) {
	var out db.Comment
	err := c.do("POST", "/api/issues/"+url.PathEscape(ref)+"/comments", map[string]string{"body": body}, &out)
	return &out, err
}

func (c *Client) SearchIssues(query string, limit int) ([]db.Issue, error) {
	q := url.Values{}
	q.Set("q", query)
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out []db.Issue
	return out, c.do("GET", "/api/search?"+q.Encode(), nil, &out)
}

// ListNotifications reads the token user's inbox, newest first (#7).
func (c *Client) ListNotifications(unreadOnly bool, limit int) (*db.NotificationList, error) {
	q := url.Values{}
	if unreadOnly {
		q.Set("unread", "1")
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	var out db.NotificationList
	return &out, c.do("GET", "/api/notifications?"+q.Encode(), nil, &out)
}

func (c *Client) DeleteIssue(ref string) error {
	return c.do("DELETE", "/api/issues/"+url.PathEscape(ref), nil, nil)
}

func (c *Client) ListUsers() ([]db.User, error) {
	var out []db.User
	return out, c.do("GET", "/api/users", nil, &out)
}

// ProjectBundle is a project with its workflow states, labels and cycles.
type ProjectBundle struct {
	Project db.Project         `json:"project"`
	States  []db.WorkflowState `json:"states"`
	Labels  []db.Label         `json:"labels"`
	Cycles  []db.Cycle         `json:"cycles"`
}

func (c *Client) GetProject(ref string) (*ProjectBundle, error) {
	var out ProjectBundle
	return &out, c.do("GET", "/api/projects/"+url.PathEscape(ref), nil, &out)
}

func (c *Client) CreateLabel(project, name, color string) (*db.Label, error) {
	var out db.Label
	err := c.do("POST", "/api/projects/"+url.PathEscape(project)+"/labels",
		map[string]string{"name": name, "color": color}, &out)
	return &out, err
}

func (c *Client) CreateCycle(project, name, startDate, endDate, status string) (*db.Cycle, error) {
	var out db.Cycle
	err := c.do("POST", "/api/projects/"+url.PathEscape(project)+"/cycles", map[string]string{
		"name": name, "start_date": startDate, "end_date": endDate, "status": status,
	}, &out)
	return &out, err
}

// UpdateCycle changes the fields set in patch; the others stay as they are.
func (c *Client) UpdateCycle(id string, patch db.UpdateCycleInput) (*db.Cycle, error) {
	var out db.Cycle
	err := c.do("PATCH", "/api/cycles/"+url.PathEscape(id), patch, &out)
	return &out, err
}

// FindCycle returns the cycle of project whose ID is ref or whose name is ref
// (any case). A name shared by several cycles is an error: use the ID.
func (c *Client) FindCycle(project, ref string) (*db.Cycle, error) {
	var cycles []db.Cycle
	if err := c.do("GET", "/api/projects/"+url.PathEscape(project)+"/cycles", nil, &cycles); err != nil {
		return nil, err
	}
	ref = strings.TrimSpace(ref)
	var found []db.Cycle
	for _, cy := range cycles {
		if cy.ID == ref {
			return &cy, nil
		}
		if strings.EqualFold(cy.Name, ref) {
			found = append(found, cy)
		}
	}
	switch len(found) {
	case 0:
		return nil, fmt.Errorf("no cycle %q in project %s", ref, project)
	case 1:
		return &found[0], nil
	default:
		return nil, fmt.Errorf("%d cycles in project %s are named %q; use the cycle ID", len(found), project, ref)
	}
}

// ExportProject returns the project as Markdown ("markdown") or a JSON bundle ("json").
// A big project takes a while, so this call waits as long as an import.
func (c *Client) ExportProject(ref, format string) ([]byte, error) {
	return c.long().doRaw("GET", "/api/projects/"+url.PathEscape(ref)+"/export?format="+url.QueryEscape(format), nil)
}

// ImportProject creates a project from a JSON bundle made by ExportProject.
// It waits as long as the export.
func (c *Client) ImportProject(bundle []byte) (*db.ImportedProject, error) {
	raw, err := c.long().doRaw("POST", "/api/projects/import", bytes.NewReader(bundle))
	if err != nil {
		return nil, err
	}
	var out db.ImportedProject
	return &out, json.Unmarshal(raw, &out)
}

// ImportIssues posts a batch of issues from another tracker to a project
// (POST /api/projects/{ref}/import). A big batch takes a while, so this call
// waits longer than the others.
func (c *Client) ImportIssues(project string, batch *db.ImportBatch, dryRun bool) (*db.ImportResult, error) {
	path := "/api/projects/" + url.PathEscape(project) + "/import"
	if dryRun {
		path += "?dry_run=1"
	}
	var out db.ImportResult
	if err := c.long().do("POST", path, batch, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// long returns a copy of c for calls that may take minutes.
func (c *Client) long() *Client {
	l := *c
	h := *c.http
	h.Timeout = 10 * time.Minute
	l.http = &h
	return &l
}

// LinkIssues records "ref kind target", kind being blocks, blocked_by,
// relates, duplicates or duplicated_by.
func (c *Client) LinkIssues(ref, kind, target string) (*db.Issue, error) {
	var out db.Issue
	err := c.do("POST", "/api/issues/"+url.PathEscape(ref)+"/links", map[string]string{"kind": kind, "target": target}, &out)
	return &out, err
}

// UnlinkIssues removes every link between two issues.
func (c *Client) UnlinkIssues(ref, target string) (*db.Issue, error) {
	var out db.Issue
	err := c.do("DELETE", "/api/issues/"+url.PathEscape(ref)+"/links/"+url.PathEscape(target), nil, &out)
	return &out, err
}

// NextIssue returns the next issue to start (waiting, unassigned, unblocked,
// most urgent first), or nil when there is none.
func (c *Client) NextIssue(project, label string) (*db.Issue, error) {
	q := url.Values{}
	if project != "" {
		q.Set("project", project)
	}
	if label != "" {
		q.Set("label", label)
	}
	var out *db.Issue
	return out, c.do("GET", "/api/issues/next?"+q.Encode(), nil, &out)
}

// ClaimIssue assigns the issue to the caller and starts it.
func (c *Client) ClaimIssue(ref string) (*db.Issue, error) {
	var out db.Issue
	err := c.do("POST", "/api/issues/"+url.PathEscape(ref)+"/claim", nil, &out)
	return &out, err
}

// CheckItem checks or unchecks a checklist item, chosen by text or 1-based
// index. With an index, a non-empty expect is the text that item must still
// have (ignoring case), else the call fails and nothing changes.
func (c *Client) CheckItem(ref, item string, index int, expect string, checked bool) (*db.Issue, error) {
	body := map[string]any{"item": item, "index": index, "checked": checked}
	if expect != "" {
		body["expect"] = expect
	}
	var out db.Issue
	err := c.do("POST", "/api/issues/"+url.PathEscape(ref)+"/checklist", body, &out)
	return &out, err
}

// Events opens the server's SSE stream (GET /api/events). The caller reads
// it until ctx ends or the server closes it, then closes the body.
func (c *Client) Events(ctx context.Context) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.baseURL+"/api/events", nil)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := (&http.Client{}).Do(req) // no timeout: the stream stays open
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("events: API %d", resp.StatusCode)
	}
	return resp.Body, nil
}
