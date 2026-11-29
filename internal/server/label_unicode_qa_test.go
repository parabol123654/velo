package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// QA tests for the Unicode-case label conflict through HTTP.

func qaLabelJSON(name string) string {
	b, _ := json.Marshal(map[string]string{"name": name})
	return string(b)
}

// The 409 is JSON with an "error" naming the stored label, also when the
// request trims to it or uses other scripts.
func TestQALabelConflictBodyHTTP(t *testing.T) {
	url, _, admin := importQASetup(t)
	for _, c := range []struct{ first, second string }{
		{"lỗi", "  LỖI\t"},
		{"Ошибка", "оШИБКА"},
		{"Τέλος", "ΤΈΛΟΣ"},
		{"straße", "STRAẞE"},
		{"🐛 Lỗi", "🐛 lỖI"},
	} {
		if code, b := call(t, "POST", url+"/api/projects/DEV/labels", admin, qaLabelJSON(c.first)); code != http.StatusCreated {
			t.Fatalf("create %q: %d %s", c.first, code, b)
		}
		code, b := call(t, "POST", url+"/api/projects/DEV/labels", admin, qaLabelJSON(c.second))
		var body map[string]string
		_ = json.Unmarshal([]byte(b), &body)
		if code != http.StatusConflict || !strings.Contains(body["error"], fmt.Sprintf("%q", c.first)) {
			t.Errorf("create %q next to %q: %d %s, want 409 naming %q", c.second, c.first, code, b, c.first)
		}
		// The same name in another project is fine.
		if code, b := call(t, "POST", url+"/api/projects/OPS/labels", admin, qaLabelJSON(c.second)); code != http.StatusCreated {
			t.Errorf("create %q in OPS: %d %s", c.second, code, b)
		}
	}
	// Label list for DEV has no duplicates by fold.
	_, b := call(t, "GET", url+"/api/projects/DEV/labels", admin, "")
	if strings.Contains(b, "LỖI") || strings.Contains(b, "ОШИБКА") {
		t.Errorf("a refused label was stored: %s", b)
	}
}

// Parallel HTTP creates of case variants: one 201, the rest 409, no 500 or
// lock error, one label stored, and one label.created event.
func TestQALabelConcurrentHTTP(t *testing.T) {
	url, srv, admin := importQASetup(t)
	next := sseTypes(t, url, admin)
	time.Sleep(100 * time.Millisecond)
	variants := []string{"lỗi", "LỖI", "Lỗi", "lỖi", "LỗI", " lỗi ", "lỗI", "LỖi"}
	const n = 24
	var wg sync.WaitGroup
	codes := make([]int, n)
	bodies := make([]string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i], bodies[i] = call(t, "POST", url+"/api/projects/DEV/labels", admin, qaLabelJSON(variants[i%len(variants)]))
		}(i)
	}
	wg.Wait()
	created := 0
	for i, code := range codes {
		switch code {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
		default:
			t.Errorf("request %d: %d %s", i, code, bodies[i])
		}
	}
	if created != 1 {
		t.Errorf("want one 201, got %d", created)
	}
	p, _ := srv.store.GetProject("DEV")
	labels, _ := srv.store.ListLabels(p.ID)
	if len(labels) != 5 {
		t.Errorf("labels: %+v, want 4 defaults + 1", labels)
	}
	// Marker so the stream has an end.
	call(t, "POST", url+"/api/projects/OPS/labels", admin, qaLabelJSON("marker"))
	var events int
	for {
		ev := next()
		if strings.Contains(ev, "marker") {
			break
		}
		if strings.Contains(ev, `"type":"label.created"`) {
			events++
		}
	}
	if events != 1 {
		t.Errorf("label.created events for DEV: %d, want 1", events)
	}
}

// A refused create sends no event; a project-restricted token does not see
// another project's label.created.
func TestQALabelSSE(t *testing.T) {
	url, srv, admin := importQASetup(t)
	users, _ := srv.store.ListUsers()
	ops, _, _ := srv.store.CreateAPIToken(users[0].ID, "ops", db.TokenScope{Projects: []string{"OPS"}})
	adminNext := sseTypes(t, url, admin)
	opsNext := sseTypes(t, url, ops)
	time.Sleep(100 * time.Millisecond)

	if code, b := call(t, "POST", url+"/api/projects/DEV/labels", admin, qaLabelJSON("lỗi")); code != 201 {
		t.Fatalf("create: %d %s", code, b)
	}
	if code, b := call(t, "POST", url+"/api/projects/DEV/labels", admin, qaLabelJSON("LỖI")); code != 409 {
		t.Fatalf("variant: %d %s", code, b)
	}
	if code, b := call(t, "POST", url+"/api/projects/OPS/labels", admin, qaLabelJSON("LỖI")); code != 201 {
		t.Fatalf("OPS: %d %s", code, b)
	}
	if ev := adminNext(); !strings.Contains(ev, `"type":"label.created"`) || !strings.Contains(ev, `"name":"lỗi"`) {
		t.Fatalf("admin first event: %s", ev)
	}
	if ev := adminNext(); !strings.Contains(ev, `"type":"label.created"`) || !strings.Contains(ev, `"name":"LỖI"`) {
		t.Fatalf("admin second event (want the OPS create, not the refused one): %s", ev)
	}
	p, _ := srv.store.GetProject("OPS")
	if ev := opsNext(); !strings.Contains(ev, `"name":"LỖI"`) || !strings.Contains(ev, p.ID) {
		t.Fatalf("OPS token first event: %s", ev)
	}
}

// Scopes are unchanged: no login 401, read-only 403, other project 403, a
// disabled user's token 401; a member and an OPS token in OPS can create.
// A forbidden caller never learns of the existing label through a 409.
func TestQALabelPermissionsHTTP(t *testing.T) {
	url, srv, admin := importQASetup(t)
	if code, b := call(t, "POST", url+"/api/projects/DEV/labels", admin, qaLabelJSON("lỗi")); code != 201 {
		t.Fatalf("seed: %d %s", code, b)
	}
	users, _ := srv.store.ListUsers()
	adminID := users[0].ID
	if _, err := srv.store.CreateUserDirect("mem@velo.dev", "Mem", "password123", "member"); err != nil {
		t.Fatal(err)
	}
	_, lb := call(t, "POST", url+"/api/auth/login", "", `{"email":"mem@velo.dev","password":"password123"}`)
	member := sessionOf(t, lb)
	off, _ := srv.store.CreateUserDirect("off@velo.dev", "Off", "password123", "member")
	offTok, _, _ := srv.store.CreateAPIToken(off.ID, "off", db.TokenScope{})
	if _, err := srv.store.UpdateUser(adminID, off.ID, db.UpdateUserInput{Disabled: func() *bool { b := true; return &b }()}); err != nil {
		t.Fatal(err)
	}
	read, _, _ := srv.store.CreateAPIToken(adminID, "r", db.TokenScope{Access: "read", Projects: []string{"DEV"}})
	opsTok, _, _ := srv.store.CreateAPIToken(adminID, "o", db.TokenScope{Projects: []string{"OPS"}})
	for name, tc := range map[string]struct {
		tok  string
		want int
	}{
		"no login":            {"", 401},
		"disabled user token": {offTok, 401},
		"read-only token":     {read, 403},
		"other project token": {opsTok, 403},
	} {
		if code, b := call(t, "POST", url+"/api/projects/DEV/labels", tc.tok, qaLabelJSON("LỖI")); code != tc.want {
			t.Errorf("%s: %d %s, want %d", name, code, b, tc.want)
		}
	}
	if code, b := call(t, "POST", url+"/api/projects/DEV/labels", member, qaLabelJSON("LỖI")); code != 409 {
		t.Errorf("member variant: %d %s, want 409", code, b)
	}
	if code, b := call(t, "POST", url+"/api/projects/OPS/labels", opsTok, qaLabelJSON("LỖI")); code != 201 {
		t.Errorf("OPS token in OPS: %d %s", code, b)
	}
}

// Bad bodies stay 400s.
func TestQALabelBadBodiesHTTP(t *testing.T) {
	url, _, admin := importQASetup(t)
	for name, body := range map[string]string{
		"empty":        ``,
		"name number":  `{"name":5}`,
		"name blank":   `{"name":"  "}`,
		"name missing": `{}`,
		"nbsp only":    qaLabelJSON(" 　"),
	} {
		if code, b := call(t, "POST", url+"/api/projects/DEV/labels", admin, body); code != 400 {
			t.Errorf("%s: %d %s, want 400", name, code, b)
		}
	}
	if code, b := call(t, "POST", url+"/api/projects/NOPE/labels", admin, qaLabelJSON("lỗi")); code != 404 {
		t.Errorf("unknown project: %d %s, want 404", code, b)
	}
}

// After a 409 that says label "lỗi" exists, using the other case on an issue
// must work: otherwise a client (an MCP agent) is told the label exists when
// creating it and that it does not exist when using it.
func TestQALabelIssueByOtherUnicodeCaseHTTP(t *testing.T) {
	url, _, admin := importQASetup(t)
	call(t, "POST", url+"/api/projects/DEV/labels", admin, qaLabelJSON("lỗi"))
	if code, b := call(t, "POST", url+"/api/projects/DEV/labels", admin, qaLabelJSON("LỖI")); code != 409 {
		t.Fatalf("variant: %d %s", code, b)
	}
	code, b := call(t, "POST", url+"/api/issues", admin, `{"project_ref":"DEV","title":"x","label_ids":["LỖI"]}`)
	if code != http.StatusCreated || !strings.Contains(b, `"name":"lỗi"`) {
		t.Fatalf("issue with label LỖI after the 409 said lỗi exists: %d %s", code, b)
	}
}
