package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

func qaSizeSetup(t *testing.T) (*Server, string, string) {
	t.Helper()
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	return srv, ts.URL, sessionOf(t, body)
}

// qaPadded returns a small valid bundle for key, padded with JSON whitespace
// (before or after it) so the whole body is exactly size bytes.
func qaPadded(t *testing.T, key string, size int, after bool) string {
	t.Helper()
	b := `{"version":1,"project":{"key":"` + key + `","name":"Pad"},"issues":[{"identifier":"OLD-1","number":1,"title":"Padded"}]}`
	if size < len(b) {
		t.Fatalf("size %d below bundle %d", size, len(b))
	}
	pad := strings.Repeat(" ", size-len(b))
	if after {
		return b + pad
	}
	return pad + b
}

// qaNoLen hides the length of a reader so the request goes chunked.
type qaNoLen struct{ io.Reader }

func qaCallChunked(t *testing.T, url, bearer, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", url, qaNoLen{strings.NewReader(body)})
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if req.ContentLength != 0 && resp.Request != nil && resp.Request.ContentLength > 0 {
		t.Fatalf("request was not chunked")
	}
	return resp.StatusCode, string(b)
}

func qaErrMsg(t *testing.T, body string) string {
	t.Helper()
	var v struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		t.Fatalf("not a JSON error: %.200s", body)
	}
	return v.Error
}

// Body size boundaries of POST /api/projects/import: exactly the limit
// imports (padding before or after the bundle), one byte over is a 400 that
// says the file is larger than 32 MB, with Content-Length or chunked, and
// leaves no project.
func TestQAImportProjectSizeBoundaries(t *testing.T) {
	srv, url, admin := qaSizeSetup(t)
	n := 0
	for _, after := range []bool{false, true} {
		for _, chunked := range []bool{false, true} {
			if after && chunked {
				// json.Decoder rescans trailing whitespace on every refill,
				// so this case alone takes seconds; covered without chunking.
				continue
			}
			n++
			okKey, badKey := fmt.Sprintf("OK%d", n), fmt.Sprintf("BAD%d", n)
			send := call
			if chunked {
				send = func(t *testing.T, _, u, b, body string) (int, string) { return qaCallChunked(t, u, b, body) }
			}
			name := fmt.Sprintf("after=%v chunked=%v", after, chunked)
			if code, out := send(t, "POST", url+"/api/projects/import", admin, qaPadded(t, okKey, maxImportBody, after)); code != http.StatusCreated {
				t.Fatalf("%s: exactly 32 MB: %d %.200s", name, code, out)
			}
			if _, err := srv.store.GetProject(okKey); err != nil {
				t.Fatalf("%s: project %s missing: %v", name, okKey, err)
			}
			code, out := send(t, "POST", url+"/api/projects/import", admin, qaPadded(t, badKey, maxImportBody+1, after))
			if code != http.StatusBadRequest {
				t.Fatalf("%s: 32 MB + 1: %d %.200s", name, code, out)
			}
			// The message with the padding after the bundle is checked in
			// TestQAImportOverLimitAfterValueSaysSo.
			if msg := qaErrMsg(t, out); !after && !strings.Contains(msg, "the project file is larger than 32 MB") {
				t.Fatalf("%s: message %q", name, msg)
			}
			if _, err := srv.store.GetProject(badKey); err == nil {
				t.Fatalf("%s: oversized import created %s", name, badKey)
			}
		}
	}
	// Just under the limit too.
	if code, out := call(t, "POST", url+"/api/projects/import", admin, qaPadded(t, "UNDER", maxImportBody-1, false)); code != http.StatusCreated {
		t.Fatalf("32 MB - 1: %d %.200s", code, out)
	}
}

// Malformed project files of every size are "invalid JSON body", never the
// size message and never a project: trailing data, a second bundle,
// truncated JSON, a non-object, empty, and a truncated body over 4 MB.
func TestQAImportProjectMalformed(t *testing.T) {
	srv, url, admin := qaSizeSetup(t)
	good := `{"version":1,"project":{"key":"MAL","name":"Mal"},"issues":[{"identifier":"OLD-1","number":1,"title":"x"}]}`
	big := `{"version":1,"project":{"key":"MAL","name":"Mal"},"issues":[{"identifier":"OLD-1","number":1,"title":"x","description":"` + strings.Repeat("ữ", 2<<20) + `"}]}`
	for name, body := range map[string]string{
		"trailing brace":  good + `}`,
		"trailing text":   good + ` garbage`,
		"second bundle":   good + good,
		"truncated":       good[:len(good)-3],
		"truncated big":   big[:len(big)-5],
		"trailing big":    big + `[]`,
		"array":           `[` + good + `]`,
		"empty":           ``,
		"wrong type":      `{"version":1,"project":{"key":"MAL","name":"Mal"},"issues":"nope"}`,
		"half a rune big": big[:len(big)-len(`"}]}`)-1] + `"}]}`,
	} {
		code, out := call(t, "POST", url+"/api/projects/import", admin, body)
		if name == "half a rune big" {
			// Invalid UTF-8 is replaced by encoding/json, not refused; it
			// must not be a 500 and must not be the size message.
			if code == http.StatusInternalServerError || strings.Contains(out, "larger than") {
				t.Fatalf("%s: %d %.200s", name, code, out)
			}
			if code == http.StatusCreated {
				if _, _, err := srv.store.DeleteProject("MAL"); err != nil {
					t.Logf("cleanup: %v", err)
				}
			}
			continue
		}
		if code != http.StatusBadRequest {
			t.Fatalf("%s: %d %.200s", name, code, out)
		}
		if msg := qaErrMsg(t, out); !strings.HasSuffix(msg, "invalid JSON body") && !strings.Contains(msg, "required") {
			t.Fatalf("%s: message %q", name, msg)
		}
		if strings.Contains(out, "larger than") {
			t.Fatalf("%s: size message for a malformed body: %s", name, out)
		}
		if _, err := srv.store.GetProject("MAL"); err == nil {
			t.Fatalf("%s: malformed import created the project", name)
		}
	}
}

// A real project bigger than 4 MB (many issues, comments, multibyte text,
// parents, labels, links) exported through the API imports back under
// another key and exports with the same content.
func TestQAImportProjectBigExportRoundTrip(t *testing.T) {
	srv, url, admin := qaSizeSetup(t)
	st := srv.store
	users, err := st.ListUsers()
	if err != nil || len(users) != 1 {
		t.Fatal(users, err)
	}
	adminUser := users[0]
	if _, err := st.CreateProject("SRC", "Nguồn lớn 🚀", "mô tả"); err != nil {
		t.Fatal(err)
	}
	desc := strings.Repeat("Tiếng Việt có dấu — ✓ 🚀 <b>&amp;</b> \"quoted\"\n", 600) // ~30 KB
	comment := strings.Repeat("Bình luận 💬 dài ", 400)                               // ~7 KB
	var prev string
	for i := 0; i < 120; i++ {
		in := db.CreateIssueInput{ProjectRef: "SRC", Title: fmt.Sprintf("Việc %d ✓", i), Description: fmt.Sprintf("%d\n%s", i, desc), Priority: i % 5}
		if i%10 != 0 {
			in.ParentRef = prev
		}
		is, err := st.CreateIssue(adminUser.ID, in)
		if err != nil {
			t.Fatal(err)
		}
		if i%10 == 0 {
			prev = is.Identifier
		}
		for c := 0; c < 2; c++ {
			if _, err := st.AddComment(adminUser.ID, is.Identifier, fmt.Sprintf("%d/%d %s", i, c, comment)); err != nil {
				t.Fatal(err)
			}
		}
	}
	code, exported := call(t, "GET", url+"/api/projects/SRC/export?format=json", admin, "")
	if code != http.StatusOK {
		t.Fatalf("export: %d %.200s", code, exported)
	}
	if len(exported) <= 4<<20 || len(exported) > maxImportBody {
		t.Fatalf("export is %d bytes, want between 4 MB and 32 MB", len(exported))
	}
	var bundle map[string]any
	if err := json.Unmarshal([]byte(exported), &bundle); err != nil {
		t.Fatal(err)
	}
	bundle["project"].(map[string]any)["key"] = "CPY"
	raw, _ := json.Marshal(bundle)
	code, out := call(t, "POST", url+"/api/projects/import", admin, string(raw))
	if code != http.StatusCreated {
		t.Fatalf("import: %d %.300s", code, out)
	}
	code, again := call(t, "GET", url+"/api/projects/CPY/export?format=json", admin, "")
	if code != http.StatusOK {
		t.Fatalf("export copy: %d", code)
	}
	var a, b db.ExportBundle
	if err := json.Unmarshal([]byte(exported), &a); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(again), &b); err != nil {
		t.Fatal(err)
	}
	if len(a.Issues) != 120 || len(b.Issues) != len(a.Issues) {
		t.Fatalf("issues: %d then %d", len(a.Issues), len(b.Issues))
	}
	strip := func(id string) string { return strings.TrimPrefix(strings.TrimPrefix(id, "SRC-"), "CPY-") }
	for i := range a.Issues {
		x, y := a.Issues[i], b.Issues[i]
		if strip(x.Identifier) != strip(y.Identifier) || strip(x.ParentIdent) != strip(y.ParentIdent) ||
			x.Title != y.Title || x.Description != y.Description || x.Priority != y.Priority ||
			x.StateName != y.StateName || !x.CreatedAt.Equal(y.CreatedAt) || len(x.Comments) != len(y.Comments) {
			t.Fatalf("issue %d differs:\n%+v\n%+v", i, x.Title, y.Title)
		}
		for c := range x.Comments {
			if x.Comments[c].Body != y.Comments[c].Body || !x.Comments[c].CreatedAt.Equal(y.Comments[c].CreatedAt) {
				t.Fatalf("issue %d comment %d differs", i, c)
			}
		}
	}
	if a.Project.Name != b.Project.Name || a.Project.Description != b.Project.Description {
		t.Fatalf("project: %+v vs %+v", a.Project, b.Project)
	}
}

// An oversized project file sends no project.created; a valid big one does.
func TestQAImportProjectOversizedNoSSE(t *testing.T) {
	_, url, admin := qaSizeSetup(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	lines := qaReadSSE(t, ctx, url, admin)
	if code, out := call(t, "POST", url+"/api/projects/import", admin, qaPadded(t, "HUGE", maxImportBody+1, false)); code != http.StatusBadRequest {
		t.Fatalf("oversized: %d %.200s", code, out)
	}
	big := `{"version":1,"project":{"key":"BIG","name":"Big"},"issues":[{"identifier":"OLD-1","number":1,"title":"x","description":"` + strings.Repeat("ẞ", 2<<20) + `"}]}`
	if code, out := call(t, "POST", url+"/api/projects/import", admin, big); code != http.StatusCreated {
		t.Fatalf("big: %d %.200s", code, out)
	}
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatal("SSE stream closed")
			}
			if strings.Contains(l, `"HUGE"`) {
				t.Fatalf("event for the refused import: %.200s", l)
			}
			if strings.Contains(l, "project.created") && strings.Contains(l, `"BIG"`) {
				return
			}
		case <-ctx.Done():
			t.Fatal("no project.created for BIG")
		}
	}
}

// Ordinary endpoints keep the 4 MB cap: a 5 MB issue or project create is
// a 400 "invalid JSON body" and creates nothing.
func TestQAOrdinaryEndpointsKeep4MB(t *testing.T) {
	srv, url, admin := qaSizeSetup(t)
	if code, out := call(t, "POST", url+"/api/projects", admin, `{"key":"DEV","name":"Dev"}`); code != http.StatusCreated {
		t.Fatalf("project: %d %s", code, out)
	}
	big := strings.Repeat("x", 5<<20)
	code, out := call(t, "POST", url+"/api/issues", admin, `{"project_ref":"DEV","title":"t","description":"`+big+`"}`)
	if code != http.StatusBadRequest || !strings.Contains(out, "invalid JSON body") {
		t.Fatalf("5 MB issue: %d %.200s", code, out)
	}
	code, out = call(t, "POST", url+"/api/projects", admin, `{"key":"BIG","name":"Big","description":"`+big+`"}`)
	if code != http.StatusBadRequest || !strings.Contains(out, "invalid JSON body") {
		t.Fatalf("5 MB project: %d %.200s", code, out)
	}
	if _, err := srv.store.GetProject("BIG"); err == nil {
		t.Fatal("5 MB project create made a project")
	}
	issues, _ := srv.store.ListIssues(db.IssueFilter{ProjectRef: "DEV"})
	if len(issues) != 0 {
		t.Fatalf("5 MB issue create made %d issues", len(issues))
	}
}

// The batch import keeps its messages: over 32 MB names the batch and says
// to send fewer issues; trailing data and truncated JSON are "invalid JSON
// body"; exactly 32 MB is accepted.
func TestQABatchImportMessagesUnchanged(t *testing.T) {
	srv, url, admin := qaSizeSetup(t)
	if _, err := srv.store.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	batch := `{"source":"qa","issues":[{"external_id":"1","title":"one"}]}`
	pad := func(size int) string { return strings.Repeat(" ", size-len(batch)) + batch }
	code, out := call(t, "POST", url+"/api/projects/DEV/import", admin, pad(maxImportBody+1))
	if code != http.StatusBadRequest {
		t.Fatalf("over: %d %.200s", code, out)
	}
	if msg := qaErrMsg(t, out); !strings.HasSuffix(msg, "the import batch is larger than 32 MB; send fewer issues at a time") || strings.Contains(msg, "project file") {
		t.Fatalf("over message %q", msg)
	}
	for name, body := range map[string]string{"trailing": batch + `{}`, "truncated": batch[:len(batch)-2], "empty": ``} {
		code, out := call(t, "POST", url+"/api/projects/DEV/import", admin, body)
		if code != http.StatusBadRequest || !strings.HasSuffix(qaErrMsg(t, out), "invalid JSON body") {
			t.Fatalf("%s: %d %.200s", name, code, out)
		}
	}
	if code, out := call(t, "POST", url+"/api/projects/DEV/import?dry_run=1", admin, pad(maxImportBody)); code != http.StatusOK {
		t.Fatalf("exactly 32 MB dry run: %d %.200s", code, out)
	}
}

// Auth runs before the body is read: no login is 401 and a read-only token
// is refused, even with an oversized body, and nothing is created.
func TestQAImportProjectOversizedAuth(t *testing.T) {
	srv, url, admin := qaSizeSetup(t)
	code, out := call(t, "POST", url+"/api/projects/import", "", qaPadded(t, "NOAUTH", maxImportBody+1, false))
	if code != http.StatusUnauthorized {
		t.Fatalf("no login: %d %.200s", code, out)
	}
	_ = admin
	users, _ := srv.store.ListUsers()
	ro, _, err := srv.store.CreateAPIToken(users[0].ID, "ro", db.TokenScope{Access: "read"})
	if err != nil {
		t.Fatal(err)
	}
	code, out = call(t, "POST", url+"/api/projects/import", ro, qaPadded(t, "RO", 5<<20, false))
	if code != http.StatusForbidden {
		t.Fatalf("read-only token: %d %.200s", code, out)
	}
	if _, err := srv.store.GetProject("RO"); err == nil {
		t.Fatal("read-only token created a project")
	}
}

// A body over 32 MB whose JSON value ends before the limit (the rest is
// whitespace, say a file padded or with a long tail) is still bigger than
// the limit, so SPEC.md says the 400 must say so. decodeOne turns the
// MaxBytesError met while looking for EOF into "unexpected data after the
// JSON value", and decodeImport then answers "invalid JSON body".
func TestQAImportOverLimitAfterValueSaysSo(t *testing.T) {
	srv, url, admin := qaSizeSetup(t)
	if _, err := srv.store.CreateProject("DEV", "Dev", ""); err != nil {
		t.Fatal(err)
	}
	code, out := call(t, "POST", url+"/api/projects/import", admin, qaPadded(t, "TAIL", maxImportBody+1, true))
	if code != http.StatusBadRequest || !strings.Contains(qaErrMsg(t, out), "the project file is larger than 32 MB") {
		t.Errorf("project import, 32 MB + 1 with padding after the bundle: %d %.200s", code, out)
	}
	batch := `{"source":"qa","issues":[{"external_id":"1","title":"one"}]}`
	body := batch + strings.Repeat("\n", maxImportBody+1-len(batch))
	code, out = call(t, "POST", url+"/api/projects/DEV/import", admin, body)
	if code != http.StatusBadRequest || !strings.Contains(qaErrMsg(t, out), "the import batch is larger than 32 MB") {
		t.Errorf("batch import, 32 MB + 1 with padding after the batch: %d %.200s", code, out)
	}
}
