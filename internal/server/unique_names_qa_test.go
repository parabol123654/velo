package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// qaUniqueEnv is a server with an admin session and projects DEV and OPS.
type qaUniqueEnv struct {
	url   string
	admin string
	srv   *Server
	dev   string // project ID
}

func newQAUniqueEnv(t *testing.T) *qaUniqueEnv {
	t.Helper()
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	e := &qaUniqueEnv{url: ts.URL, admin: sessionOf(t, body), srv: srv}
	for _, k := range []string{"DEV", "OPS"} {
		if code, b := call(t, "POST", ts.URL+"/api/projects", e.admin, `{"key":"`+k+`","name":"`+k+`"}`); code != http.StatusCreated {
			t.Fatalf("project %s: %d %s", k, code, b)
		}
	}
	p, err := srv.store.GetProject("DEV")
	if err != nil {
		t.Fatal(err)
	}
	e.dev = p.ID
	return e
}

func (e *qaUniqueEnv) names(t *testing.T, kind string) []string {
	t.Helper()
	code, b := call(t, "GET", e.url+"/api/projects/DEV/"+kind, e.admin, "")
	if code != http.StatusOK {
		t.Fatalf("list %s: %d %s", kind, code, b)
	}
	var rows []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(b), &rows); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		out = append(out, r.Name)
	}
	return out
}

// Many parallel creates of one name, in different cases: exactly one wins,
// every other is a 409, and the project ends with one row of that name.
func TestQAUniqueNamesParallelCreates(t *testing.T) {
	for _, kind := range []string{"cycles", "states"} {
		t.Run(kind, func(t *testing.T) {
			e := newQAUniqueEnv(t)
			variants := []string{"Sprint Ω", "SPRINT Ω", "sprint ω", " Sprint ω ", "sPrInT Ω"}
			const n = 30
			codes := make([]int, n)
			var wg sync.WaitGroup
			for i := range n {
				wg.Add(1)
				go func() {
					defer wg.Done()
					body := fmt.Sprintf(`{"name":%q,"category":"started"}`, variants[i%len(variants)])
					codes[i], _ = call(t, "POST", e.url+"/api/projects/DEV/"+kind, e.admin, body)
				}()
			}
			wg.Wait()
			won, conflicts := 0, 0
			for _, c := range codes {
				switch c {
				case http.StatusCreated:
					won++
				case http.StatusConflict:
					conflicts++
				}
			}
			if won != 1 || conflicts != n-1 {
				t.Errorf("parallel creates: %d won, %d conflicts, codes %v", won, conflicts, codes)
			}
			count := 0
			for _, name := range e.names(t, kind) {
				if strings.EqualFold(strings.TrimSpace(name), "sprint ω") {
					count++
				}
			}
			if count != 1 {
				t.Errorf("%d rows named sprint ω", count)
			}
		})
	}
}

// Parallel renames of different rows onto one free name: one wins.
func TestQAUniqueNamesParallelRenames(t *testing.T) {
	e := newQAUniqueEnv(t)
	const n = 12
	ids := make([]string, n)
	for i := range n {
		code, b := call(t, "POST", e.url+"/api/projects/DEV/cycles", e.admin, fmt.Sprintf(`{"name":"C%d"}`, i))
		if code != http.StatusCreated {
			t.Fatalf("cycle: %d %s", code, b)
		}
		ids[i] = idOf(b)
	}
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i], _ = call(t, "PATCH", e.url+"/api/cycles/"+ids[i], e.admin, `{"name":"Release"}`)
		}()
	}
	wg.Wait()
	won := 0
	for _, c := range codes {
		if c == http.StatusOK {
			won++
		} else if c != http.StatusConflict {
			t.Errorf("unexpected code %d", c)
		}
	}
	if won != 1 {
		t.Errorf("parallel renames onto one name: %d won, codes %v", won, codes)
	}
}

// Unicode case pairs fold as labels do; what foldKey does not fold (ß/SS,
// NFC/NFD, inner spaces, zero-width space) stays a different name.
func TestQAUniqueNamesUnicodeVariants(t *testing.T) {
	e := newQAUniqueEnv(t)
	cases := []struct {
		first, second string
		conflict      bool
	}{
		{"straße", "STRAẞE", true},
		{"İstanbul", "istanbul", true},
		{"ılık", "ILIK", true},
		{"τέλος", "ΤΈΛΟΣ", true},
		{"ǅemal", "ǆemal", true},
		{"Kelvin K", "kelvin K", true},
		{"Tab\t", " tab", true}, // TrimSpace takes NBSP too
		{"Mass", "MASS", true},
		{"Gasse", "GAßE", false}, // ß has no one-letter upper case
		{"Café", "Café", false},
		{"Two  spaces", "two spaces", false},
		{"Zero", "Zero​", false},
	}
	for _, kind := range []string{"cycles", "states"} {
		for _, c := range cases {
			post := func(name string) (int, string) {
				b, _ := json.Marshal(map[string]string{"name": name, "category": "started"})
				return call(t, "POST", e.url+"/api/projects/DEV/"+kind, e.admin, string(b))
			}
			if code, b := post(c.first); code != http.StatusCreated {
				t.Fatalf("%s %q: %d %s", kind, c.first, code, b)
			}
			code, b := post(c.second)
			want := http.StatusCreated
			if c.conflict {
				want = http.StatusConflict
			}
			if code != want {
				t.Errorf("%s %q after %q: %d %s, want %d", kind, c.second, c.first, code, b, want)
			}
			if c.conflict && !strings.Contains(b, strings.TrimSpace(c.first)) {
				t.Errorf("%s 409 does not name %q: %s", kind, c.first, b)
			}
		}
	}
}

// Renames: own name with other fields; a name in another project; a legacy
// pair renamed onto each other's name; a 409 leaves the row untouched.
func TestQAUniqueNamesRenames(t *testing.T) {
	e := newQAUniqueEnv(t)
	code, b := call(t, "POST", e.url+"/api/projects/DEV/cycles", e.admin, `{"name":"Alpha","description":"d","start_date":"2026-01-01"}`)
	if code != http.StatusCreated {
		t.Fatalf("%d %s", code, b)
	}
	alpha := idOf(b)
	_, b = call(t, "POST", e.url+"/api/projects/DEV/cycles", e.admin, `{"name":"Beta"}`)
	beta := idOf(b)
	if code, b := call(t, "POST", e.url+"/api/projects/OPS/cycles", e.admin, `{"name":"Gamma"}`); code != http.StatusCreated {
		t.Fatalf("%d %s", code, b)
	}

	if code, b := call(t, "PATCH", e.url+"/api/cycles/"+alpha, e.admin, `{"name":"  ALPHA  ","status":"completed","description":""}`); code != http.StatusOK ||
		!strings.Contains(b, `"name":"ALPHA"`) || !strings.Contains(b, `"status":"completed"`) || !strings.Contains(b, `"start_date":"2026-01-01"`) {
		t.Errorf("own name with other fields: %d %s", code, b)
	}
	if code, b := call(t, "PATCH", e.url+"/api/cycles/"+beta, e.admin, `{"name":"gamma"}`); code != http.StatusOK {
		t.Errorf("a name another project uses: %d %s", code, b)
	}
	code, b = call(t, "PATCH", e.url+"/api/cycles/"+beta, e.admin, `{"name":"alpha","status":"completed","description":"changed"}`)
	if code != http.StatusConflict || !strings.Contains(b, "ALPHA") {
		t.Errorf("rename onto alpha: %d %s", code, b)
	}
	if code, b := call(t, "GET", e.url+"/api/projects/DEV/cycles", e.admin, ""); code != http.StatusOK || strings.Contains(b, "changed") {
		t.Errorf("a refused rename wrote other fields: %s", b)
	}

	// States: the defaults, a state of another project.
	states, _ := e.srv.store.ListWorkflowStates(e.dev)
	todo := states[1].ID
	if code, b := call(t, "PATCH", e.url+"/api/states/"+todo, e.admin, `{"name":"done","color":"#000000"}`); code != http.StatusConflict || !strings.Contains(b, "Done") {
		t.Errorf("state rename onto Done: %d %s", code, b)
	}
	if code, b := call(t, "PATCH", e.url+"/api/states/"+todo, e.admin, `{"name":"TODO","category":"started"}`); code != http.StatusOK || !strings.Contains(b, `"category":"started"`) {
		t.Errorf("state own name with category: %d %s", code, b)
	}

	// A legacy pair: each takes the other's name (it is its own, ignoring case).
	if _, err := e.srv.store.DB().Exec(`INSERT INTO cycles (id, project_id, name, description, start_date, end_date, status, created_at) VALUES ('legacy-qa', ?, 'Beta Two', '', '', '', 'active', CURRENT_TIMESTAMP)`, e.dev); err != nil {
		t.Fatal(err)
	}
	if _, err := e.srv.store.DB().Exec(`INSERT INTO cycles (id, project_id, name, description, start_date, end_date, status, created_at) VALUES ('legacy-qa2', ?, 'BETA TWO', '', '', '', 'active', CURRENT_TIMESTAMP)`, e.dev); err != nil {
		t.Fatal(err)
	}
	if code, b := call(t, "PATCH", e.url+"/api/cycles/legacy-qa", e.admin, `{"name":"BETA TWO","status":"upcoming"}`); code != http.StatusOK {
		t.Errorf("legacy pair, other's name: %d %s", code, b)
	}
	if code, b := call(t, "PATCH", e.url+"/api/cycles/legacy-qa2", e.admin, `{"name":"Beta Three"}`); code != http.StatusOK {
		t.Errorf("legacy pair, renamed away: %d %s", code, b)
	}
	if code, b := call(t, "PATCH", e.url+"/api/cycles/legacy-qa2", e.admin, `{"name":"beta two"}`); code != http.StatusConflict {
		t.Errorf("renamed back onto the pair's name: %d %s, want 409", code, b)
	}
	// Whitespace-only state name means "keep it": no 409 against anything.
	if code, b := call(t, "PATCH", e.url+"/api/states/"+todo, e.admin, `{"name":"   ","color":"#111111"}`); code != http.StatusOK {
		t.Errorf("blank state name: %d %s", code, b)
	}
}

// A 409 is not shown before the token's own checks: a read-only token or a
// token for another project gets refused for that, and nothing is written.
func TestQAUniqueNamesPermissionsBeforeConflict(t *testing.T) {
	e := newQAUniqueEnv(t)
	call(t, "POST", e.url+"/api/projects/DEV/cycles", e.admin, `{"name":"Secret"}`)
	users, _ := e.srv.store.ListUsers()
	ro, _, err := e.srv.store.CreateAPIToken(users[0].ID, "ro", db.TokenScope{Access: "read"})
	if err != nil {
		t.Fatal(err)
	}
	ops, _, err := e.srv.store.CreateAPIToken(users[0].ID, "ops", db.TokenScope{Projects: []string{"OPS"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{ro, ops, ""} {
		for _, kind := range []string{"cycles", "states"} {
			code, b := call(t, "POST", e.url+"/api/projects/DEV/"+kind, tok, `{"name":"secret","category":"started"}`)
			if code == http.StatusConflict || code < 400 {
				t.Errorf("%s with a token that may not write DEV: %d %s", kind, code, b)
			}
		}
	}
}

// The batch import finds an existing cycle by any case of its name and
// creates no second one; names differing only in case within one batch make
// one cycle.
func TestQAUniqueNamesBatchImport(t *testing.T) {
	e := newQAUniqueEnv(t)
	if code, b := call(t, "POST", e.url+"/api/projects/DEV/cycles", e.admin, `{"name":"Sprint Đ"}`); code != http.StatusCreated {
		t.Fatalf("%d %s", code, b)
	}
	batch := `{"source":"qa","cycles":[{"name":"NEW one","status":"active"}],"issues":[
		{"external_id":"1","title":"a","cycle":"SPRINT đ"},
		{"external_id":"2","title":"b","cycle":"new ONE"},
		{"external_id":"3","title":"c","cycle":" New One "},
		{"external_id":"4","title":"d","state":"TODO"}]}`
	code, b := call(t, "POST", e.url+"/api/projects/DEV/import", e.admin, batch)
	if code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("import: %d %s", code, b)
	}
	names := e.names(t, "cycles")
	if len(names) != 2 {
		t.Errorf("cycles after import: %q, want Sprint Đ and one new", names)
	}
	// A new cycle may not then take a name the import created.
	if code, b := call(t, "POST", e.url+"/api/projects/DEV/cycles", e.admin, `{"name":"new one"}`); code != http.StatusConflict {
		t.Errorf("create onto an imported cycle's name: %d %s", code, b)
	}
}
