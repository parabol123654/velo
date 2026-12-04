package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// postRetry sends a JSON body and returns the status and the Retry-After header.
func postRetry(t *testing.T, url, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode, resp.Header.Get("Retry-After")
}

// Refused setups and unknown invite codes count as failures for the client
// IP, as wrong passwords do, so one client cannot keep these public
// endpoints busy (former Known gap 6 of the 2026-12-03 audit).
func TestSetupAndAcceptInviteThrottledPerIP(t *testing.T) {
	t.Run("setup", func(t *testing.T) {
		ts, srv := newTestServer(t)
		now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		srv.logins.now = func() time.Time { return now }
		setup := `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`
		if code, _ := postRetry(t, ts.URL+"/api/auth/setup", setup); code != http.StatusCreated {
			t.Fatalf("first setup: %d", code)
		}
		for i := 1; i <= 5; i++ {
			if code, _ := postRetry(t, ts.URL+"/api/auth/setup", setup); code != http.StatusConflict {
				t.Fatalf("refused setup %d: %d, want 409", i, code)
			}
		}
		code, ra := postRetry(t, ts.URL+"/api/auth/setup", setup)
		if n, _ := strconv.Atoi(ra); code != http.StatusTooManyRequests || n < 1 {
			t.Fatalf("6th setup: %d Retry-After %q, want 429 with a wait", code, ra)
		}
		if code, _ := postRetry(t, ts.URL+"/api/auth/accept-invite", `{"code":"nosuch","email":"x@velo.dev","name":"X","password":"password123"}`); code != http.StatusTooManyRequests {
			t.Fatalf("invite from the same IP: %d, want 429", code)
		}
	})

	t.Run("accept-invite", func(t *testing.T) {
		ts, srv := newTestServer(t)
		_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
		var setup struct {
			SessionToken string `json:"session_token"`
		}
		if err := json.Unmarshal([]byte(body), &setup); err != nil {
			t.Fatal(err)
		}
		_, body = call(t, "POST", ts.URL+"/api/invites", setup.SessionToken, `{"role":"member"}`)
		var inv struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal([]byte(body), &inv); err != nil || inv.Code == "" {
			t.Fatalf("invite: %v %s", err, body)
		}
		now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
		srv.logins.now = func() time.Time { return now }

		accept := func(code string) (int, string) {
			return postRetry(t, ts.URL+"/api/auth/accept-invite", `{"code":"`+code+`","email":"m@velo.dev","name":"M","password":"password123"}`)
		}
		for i := 1; i <= 5; i++ {
			if code, _ := accept("nosuch" + strconv.Itoa(i)); code != http.StatusNotFound {
				t.Fatalf("unknown code %d: %d, want 404", i, code)
			}
		}
		code, ra := accept("nosuch6")
		if n, _ := strconv.Atoi(ra); code != http.StatusTooManyRequests || n < 1 {
			t.Fatalf("6th unknown code: %d Retry-After %q, want 429 with a wait", code, ra)
		}
		if code, _ := accept(inv.Code); code != http.StatusTooManyRequests {
			t.Fatalf("valid code while locked: %d, want 429", code)
		}
		now = now.Add(15 * time.Minute)
		if code, _ := accept(inv.Code); code != http.StatusCreated {
			t.Fatalf("valid code after the window: %d, want 201", code)
		}
	})
}
