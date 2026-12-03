package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// QA for the 72-byte password limit. Passwords are put into JSON bodies with
// jsonStr so the exact bytes the server decodes are under the test's control.

func jsonStr(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type qaPW struct {
	t     *testing.T
	url   string
	srv   *Server
	admin string
}

// newQAPW sets up an admin (password "password123") and lifts the login
// limiter so failed logins in a test do not turn into 429s.
func newQAPW(t *testing.T) *qaPW {
	t.Helper()
	ts, srv := newTestServer(t)
	srv.logins.maxFails = 1 << 20
	code, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	if code != http.StatusCreated {
		t.Fatalf("setup: %d %s", code, body)
	}
	return &qaPW{t: t, url: ts.URL, srv: srv, admin: sessionOf(t, body)}
}

func (q *qaPW) login(email, pw string) (int, string) {
	q.t.Helper()
	return call(q.t, "POST", q.url+"/api/auth/login", "", `{"email":`+jsonStr(q.t, email)+`,"password":`+jsonStr(q.t, pw)+`}`)
}

func (q *qaPW) createUser(email, pw string) (int, string) {
	q.t.Helper()
	return call(q.t, "POST", q.url+"/api/users", q.admin, `{"email":`+jsonStr(q.t, email)+`,"name":"U","password":`+jsonStr(q.t, pw)+`}`)
}

func (q *qaPW) mustUser(email, pw string) string {
	q.t.Helper()
	code, body := q.createUser(email, pw)
	if code != http.StatusCreated {
		q.t.Fatalf("create %s: %d %s", email, code, body)
	}
	var u struct{ ID string }
	_ = json.Unmarshal([]byte(body), &u)
	return u.ID
}

func (q *qaPW) reset(id, pw string) (int, string) {
	q.t.Helper()
	return call(q.t, "POST", q.url+"/api/users/"+id+"/password", q.admin, `{"password":`+jsonStr(q.t, pw)+`}`)
}

func (q *qaPW) invite() string {
	q.t.Helper()
	code, body := call(q.t, "POST", q.url+"/api/invites", q.admin, `{"role":"member"}`)
	if code != http.StatusCreated {
		q.t.Fatalf("invite: %d %s", code, body)
	}
	var inv struct{ Code string }
	_ = json.Unmarshal([]byte(body), &inv)
	return inv.Code
}

func (q *qaPW) accept(code, email, pw string) (int, string) {
	q.t.Helper()
	return call(q.t, "POST", q.url+"/api/auth/accept-invite", "", `{"code":`+jsonStr(q.t, code)+`,"email":`+jsonStr(q.t, email)+`,"name":"I","password":`+jsonStr(q.t, pw)+`}`)
}

func (q *qaPW) change(session, current, next string) (int, string) {
	q.t.Helper()
	return call(q.t, "POST", q.url+"/api/auth/password", session, `{"current_password":`+jsonStr(q.t, current)+`,"new_password":`+jsonStr(q.t, next)+`}`)
}

// want400Limit checks a refusal is the validation error, not bcrypt's 500.
func want400Limit(t *testing.T, what string, code int, body string) {
	t.Helper()
	if code != http.StatusBadRequest {
		t.Errorf("%s: %d %.200s, want 400", what, code, body)
		return
	}
	if !strings.Contains(body, "72 bytes") || strings.Contains(body, "bcrypt") {
		t.Errorf("%s: body %.200s, want the 72-byte validation message", what, body)
	}
}

func userCount(t *testing.T, q *qaPW) int {
	t.Helper()
	code, body := call(t, "GET", q.url+"/api/users", q.admin, "")
	if code != http.StatusOK {
		t.Fatalf("list users: %d %s", code, body)
	}
	var us []json.RawMessage
	if err := json.Unmarshal([]byte(body), &us); err != nil {
		t.Fatalf("list users: %v %s", err, body)
	}
	return len(us)
}

// Every setter: 72 bytes works and logs in, 73 is a 400 that writes nothing.
func TestQAPasswordBoundary72And73OnEverySetter(t *testing.T) {
	p72 := strings.Repeat("x", 72)
	p73 := strings.Repeat("y", 73)

	t.Run("setup", func(t *testing.T) {
		ts, _ := newTestServer(t)
		code, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"a@velo.dev","name":"A","password":"`+p73+`"}`)
		want400Limit(t, "setup 73", code, body)
		// Nothing was written: setup is still open.
		code, body = call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"a@velo.dev","name":"A","password":"`+p72+`"}`)
		if code != http.StatusCreated {
			t.Fatalf("setup 72 after refused 73: %d %s", code, body)
		}
		if code, body := call(t, "POST", ts.URL+"/api/auth/login", "", `{"email":"a@velo.dev","password":"`+p72+`"}`); code != http.StatusOK {
			t.Errorf("login with 72-byte setup password: %d %s", code, body)
		}
	})

	t.Run("create user", func(t *testing.T) {
		q := newQAPW(t)
		before := userCount(t, q)
		code, body := q.createUser("c@velo.dev", p73)
		want400Limit(t, "create 73", code, body)
		if n := userCount(t, q); n != before {
			t.Errorf("users after refused create: %d, want %d", n, before)
		}
		q.mustUser("c@velo.dev", p72) // the email is still free
		if code, body := q.login("c@velo.dev", p72); code != http.StatusOK {
			t.Errorf("login 72: %d %s", code, body)
		}
	})

	t.Run("accept invite", func(t *testing.T) {
		q := newQAPW(t)
		inv := q.invite()
		before := userCount(t, q)
		code, body := q.accept(inv, "i@velo.dev", p73)
		want400Limit(t, "accept 73", code, body)
		if n := userCount(t, q); n != before {
			t.Errorf("users after refused accept: %d, want %d", n, before)
		}
		// The invite is not consumed: it still works with a valid password.
		code, body = q.accept(inv, "i@velo.dev", p72)
		if code != http.StatusCreated {
			t.Fatalf("accept 72 with the same invite after a refused 73: %d %s", code, body)
		}
		if code, body := q.login("i@velo.dev", p72); code != http.StatusOK {
			t.Errorf("login 72: %d %s", code, body)
		}
	})

	t.Run("change password", func(t *testing.T) {
		q := newQAPW(t)
		q.mustUser("m@velo.dev", "oldpass1")
		_, body := q.login("m@velo.dev", "oldpass1")
		s1 := sessionOf(t, body)
		_, body = q.login("m@velo.dev", "oldpass1")
		s2 := sessionOf(t, body)

		code, body := q.change(s1, "oldpass1", p73)
		want400Limit(t, "change 73", code, body)
		// No partial write: the old password and the other session still work.
		if code, body := q.login("m@velo.dev", "oldpass1"); code != http.StatusOK {
			t.Errorf("old password after refused change: %d %s", code, body)
		}
		if code, body := call(t, "GET", q.url+"/api/tokens", s2, ""); code != http.StatusOK {
			t.Errorf("other session after refused change: %d %s", code, body)
		}

		if code, body := q.change(s1, "oldpass1", p72); code != http.StatusOK {
			t.Fatalf("change 72: %d %s", code, body)
		}
		if code, body := q.login("m@velo.dev", p72); code != http.StatusOK {
			t.Errorf("login 72 after change: %d %s", code, body)
		}
	})

	t.Run("admin reset", func(t *testing.T) {
		q := newQAPW(t)
		id := q.mustUser("r@velo.dev", "oldpass1")
		_, body := q.login("r@velo.dev", "oldpass1")
		sess := sessionOf(t, body)

		code, body := q.reset(id, p73)
		want400Limit(t, "reset 73", code, body)
		if code, body := q.login("r@velo.dev", "oldpass1"); code != http.StatusOK {
			t.Errorf("old password after refused reset: %d %s", code, body)
		}
		if code, body := call(t, "GET", q.url+"/api/tokens", sess, ""); code != http.StatusOK {
			t.Errorf("session after refused reset (must not be signed out): %d %s", code, body)
		}

		if code, body := q.reset(id, p72); code != http.StatusOK {
			t.Fatalf("reset 72: %d %s", code, body)
		}
		if code, body := q.login("r@velo.dev", p72); code != http.StatusOK {
			t.Errorf("login 72 after reset: %d %s", code, body)
		}
	})

	t.Run("reset of an unknown user with a long password", func(t *testing.T) {
		q := newQAPW(t)
		code, body := q.reset("no-such-user", p73)
		if code != http.StatusNotFound && code != http.StatusBadRequest {
			t.Errorf("reset unknown user 73: %d %s, want 404 or 400", code, body)
		}
	})
}

// The limit is on UTF-8 bytes after JSON decoding, including multi-byte
// characters straddling byte 72.
func TestQAPasswordMultiByteBoundaries(t *testing.T) {
	q := newQAPW(t)
	id := q.mustUser("u@velo.dev", "start123")
	emoji := "\U0001F600" // 4 bytes

	cases := []struct {
		name string
		pw   string
		ok   bool
	}{
		{"68 ASCII + emoji = 72", strings.Repeat("a", 68) + emoji, true},
		{"69 ASCII + emoji = 73 (straddles 72)", strings.Repeat("a", 69) + emoji, false},
		{"70 ASCII + emoji = 74 (straddles 72)", strings.Repeat("a", 70) + emoji, false},
		{"71 ASCII + emoji = 75 (starts at byte 72)", strings.Repeat("a", 71) + emoji, false},
		{"18 emoji = 72", strings.Repeat(emoji, 18), true},
		{"18 emoji + 1 = 73", strings.Repeat(emoji, 18) + "a", false},
		{"24 euro = 72", strings.Repeat("€", 24), true},
		{"24 euro + é = 74", strings.Repeat("€", 24) + "é", false},
		{"72 NUL bytes", strings.Repeat("\x00", 72), true},
		{"73 NUL bytes", strings.Repeat("\x00", 73), false},
		{"72 spaces", strings.Repeat(" ", 72), true},
		{"73 spaces", strings.Repeat(" ", 73), false},
		{"8 chars + 65 trailing spaces = 73 (not trimmed under)", "secret12" + strings.Repeat(" ", 65), false},
		{"tabs and newlines 73", strings.Repeat("\t\n", 36) + "\r", false},
	}
	for _, c := range cases {
		code, body := q.reset(id, c.pw)
		if !c.ok {
			want400Limit(t, c.name, code, body)
			continue
		}
		if code != http.StatusOK {
			t.Errorf("%s: reset %d %s, want 200", c.name, code, body)
			continue
		}
		if code, body := q.login("u@velo.dev", c.pw); code != http.StatusOK {
			t.Errorf("%s: login with the exact password %d %s", c.name, code, body)
		}
	}
}

// Invalid UTF-8 never reaches the store as such: encoding/json turns lone
// surrogate escapes and raw invalid bytes into U+FFFD (3 bytes each), and the
// limit applies to that decoded form.
func TestQAPasswordInvalidUTF8ViaJSON(t *testing.T) {
	q := newQAPW(t)
	id := q.mustUser("u@velo.dev", "start123")
	send := func(raw string) (int, string) {
		return call(t, "POST", q.url+"/api/users/"+id+"/password", q.admin, `{"password":"`+raw+`"}`)
	}

	// 24 lone surrogates = 24 x U+FFFD = 72 bytes.
	if code, body := send(strings.Repeat(`\udc00`, 24)); code != http.StatusOK {
		t.Errorf("24 lone surrogates (72 bytes decoded): %d %s, want 200", code, body)
	} else if code, body := q.login("u@velo.dev", strings.Repeat("�", 24)); code != http.StatusOK {
		t.Errorf("login with the decoded form: %d %s", code, body)
	}
	code, body := send(strings.Repeat(`\udc00`, 25))
	want400Limit(t, "25 lone surrogates (75 bytes decoded, 150 bytes of escapes)", code, body)

	// Raw invalid bytes in the body: 24 x 0xff decodes to 72 bytes, 25 to 75.
	if code, body := send(strings.Repeat("\xff", 24)); code != http.StatusOK {
		t.Errorf("24 raw 0xff: %d %s, want 200", code, body)
	}
	code, body = send(strings.Repeat("\xff", 25))
	want400Limit(t, "25 raw 0xff", code, body)

	// 24 raw 0xff bytes are only 24 bytes on the wire but 72 decoded; 30 short
	// escapes A are 180 bytes on the wire but 30 decoded.
	if code, body := send(strings.Repeat(`A`, 30)); code != http.StatusOK {
		t.Errorf("30 escaped 'A' (30 bytes decoded): %d %s, want 200", code, body)
	}
}

// A NUL inside a password is kept: neither truncated at the NUL nor dropped.
func TestQAPasswordWithNULIsExact(t *testing.T) {
	q := newQAPW(t)
	id := q.mustUser("u@velo.dev", "start123")
	pw := "abc\x00defgh"
	if code, body := q.reset(id, pw); code != http.StatusOK {
		t.Fatalf("reset with NUL: %d %s", code, body)
	}
	if code, body := q.login("u@velo.dev", pw); code != http.StatusOK {
		t.Errorf("login with the NUL password: %d %s", code, body)
	}
	for _, wrong := range []string{"abc", "abcdefgh", "abc\x00", "abc\x00defg"} {
		if code, body := q.login("u@velo.dev", wrong); code != http.StatusUnauthorized {
			t.Errorf("login with %q: %d %s, want 401", wrong, code, body)
		}
	}
}

// Very large passwords (well under the 4 MB JSON limit) are a 400 on every
// setter. bcrypt itself refuses > 72 bytes with a 500, so a 400 carrying the
// validation message shows the check ran before hashing.
func TestQAPasswordVeryLargeIs400OnEverySetter(t *testing.T) {
	q := newQAPW(t)
	big := strings.Repeat("z", 1<<20)
	id := q.mustUser("u@velo.dev", "start123")
	_, body := q.login("u@velo.dev", "start123")
	sess := sessionOf(t, body)
	inv := q.invite()

	code, body := q.createUser("big@velo.dev", big)
	want400Limit(t, "create 1 MB", code, body)
	code, body = q.accept(inv, "big@velo.dev", big)
	want400Limit(t, "accept 1 MB", code, body)
	code, body = q.change(sess, "start123", big)
	want400Limit(t, "change 1 MB", code, body)
	code, body = q.reset(id, big)
	want400Limit(t, "reset 1 MB", code, body)

	ts, _ := newTestServer(t)
	code, body = call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"a@velo.dev","name":"A","password":"`+big+`"}`)
	want400Limit(t, "setup 1 MB", code, body)

	// Over the 4 MB body limit: still a 400, never a 500.
	huge := strings.Repeat("z", 5<<20)
	if code, body := q.reset(id, huge); code != http.StatusBadRequest {
		t.Errorf("reset 5 MB: %d %.200s, want 400", code, body)
	}

	// Nothing was written: invite still usable, old password still works.
	if code, body := q.accept(inv, "big@velo.dev", "valid123"); code != http.StatusCreated {
		t.Errorf("invite after refused 1 MB accept: %d %s", code, body)
	}
	if code, body := q.login("u@velo.dev", "start123"); code != http.StatusOK {
		t.Errorf("old password after refused 1 MB change/reset: %d %s", code, body)
	}
	if code, body := call(t, "GET", q.url+"/api/tokens", sess, ""); code != http.StatusOK {
		t.Errorf("session after refused 1 MB change/reset: %d %s", code, body)
	}
}

// Login and the current password of a change take any length: a long one is
// just wrong (401 / current password is incorrect), never a 500.
func TestQALongPasswordAtLoginAndAsCurrentPassword(t *testing.T) {
	q := newQAPW(t)
	q.mustUser("u@velo.dev", "start123")
	_, body := q.login("u@velo.dev", "start123")
	sess := sessionOf(t, body)

	for _, pw := range []string{strings.Repeat("a", 73), strings.Repeat("\U0001F600", 19), strings.Repeat("a", 1<<20), "start123" + strings.Repeat("a", 100)} {
		for _, email := range []string{"u@velo.dev", "nobody@velo.dev", "admin@velo.dev"} {
			if code, body := q.login(email, pw); code != http.StatusUnauthorized {
				t.Errorf("login %s with %d bytes: %d %.200s, want 401", email, len(pw), code, body)
			}
		}
		code, body := q.change(sess, pw, "newpass123")
		if code != http.StatusBadRequest || !strings.Contains(body, "current password is incorrect") {
			t.Errorf("change with %d-byte current: %d %.200s, want 400 current password is incorrect", len(pw), code, body)
		}
		// Long current and long new: the current check wins, and nothing changes.
		code, body = q.change(sess, pw, pw)
		if code != http.StatusBadRequest || strings.Contains(body, "bcrypt") {
			t.Errorf("change with %d-byte current and new: %d %.200s, want 400", len(pw), code, body)
		}
	}
	if code, body := q.login("u@velo.dev", "start123"); code != http.StatusOK {
		t.Errorf("password changed by a refused request: %d %s", code, body)
	}
}

// bcrypt reads only the first 72 bytes. A user whose password is exactly 72
// bytes must not be able to log in with that password plus extra bytes: no
// such password can be set, so a login with one is wrong by definition.
func TestQALoginRefusesOver72BytesEvenWhenPrefixMatches(t *testing.T) {
	q := newQAPW(t)
	p72 := strings.Repeat("k", 72)
	q.mustUser("u@velo.dev", p72)
	for _, suffix := range []string{"!", "anything at all", strings.Repeat("q", 1000)} {
		if code, body := q.login("u@velo.dev", p72+suffix); code != http.StatusUnauthorized {
			t.Errorf("login with the 72-byte password + %d extra bytes: %d %.120s, want 401", len(suffix), code, body)
		}
	}
	_, body := q.login("u@velo.dev", p72)
	sess := sessionOf(t, body)
	if code, body := q.change(sess, p72+"!", "newpass123"); code != http.StatusBadRequest {
		t.Errorf("change with current = 72-byte password + 1: %d %s, want 400", code, body)
	}
}

// SPEC: "6 characters to 72 bytes". The minimum is in characters, so a
// password of 3 two-byte characters (6 bytes) is too short.
func TestQAPasswordMinimumCountsCharacters(t *testing.T) {
	q := newQAPW(t)
	for i, pw := range []string{"ééé", "\U0001F600\U0001F600", "€€"} {
		code, body := q.createUser(string(rune('a'+i))+"@velo.dev", pw)
		if code != http.StatusBadRequest {
			t.Errorf("create with %q (%d characters, %d bytes): %d %s, want 400", pw, len([]rune(pw)), len(pw), code, body)
		}
	}
	// 6 characters in any script is enough.
	if code, body := q.createUser("v@velo.dev", "éééééé"); code != http.StatusCreated {
		t.Errorf("create with 6 two-byte characters: %d %s, want 201", code, body)
	}
}
