package server

import (
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

// A browser write from another site is refused, so a form or script there
// cannot use the session cookie; same-site browser writes, reads and
// non-browser clients are not affected.
func TestCrossOriginWritesAreRefused(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	_, body = call(t, "POST", ts.URL+"/api/tokens", admin, `{"name":"cli"}`)
	tok := between(body, `"token":"`, `"`)

	send := func(method, path, auth string, hdr map[string]string, payload string) int {
		t.Helper()
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		if strings.HasPrefix(auth, "velo_") {
			req.Header.Set("Authorization", "Bearer "+auth)
		} else if auth != "" {
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: auth})
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	crossSite := map[string]string{"Sec-Fetch-Site": "cross-site"}
	evilOrigin := map[string]string{"Origin": "https://evil.example"}
	sameOrigin := map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": ts.URL}

	for _, hdr := range []map[string]string{crossSite, evilOrigin} {
		if code := send("POST", "/api/projects", admin, hdr, `{"key":"EVIL","name":"Evil"}`); code != http.StatusForbidden {
			t.Errorf("cookie write with %v: %d, want 403", hdr, code)
		}
		if code := send("POST", "/api/auth/login", "", hdr, `{"email":"admin@velo.dev","password":"password123"}`); code != http.StatusForbidden {
			t.Errorf("login with %v: %d, want 403", hdr, code)
		}
	}
	// A Basic header (say from a proxy's login) does not replace the cookie,
	// so it must not skip the check.
	basic := map[string]string{"Sec-Fetch-Site": "cross-site", "Authorization": "Basic dXNlcjpwYXNz"}
	if code := send("POST", "/api/projects", admin, basic, `{"key":"BASIC","name":"Basic"}`); code != http.StatusForbidden {
		t.Errorf("cookie write with a Basic header, cross-site: %d, want 403", code)
	}
	if code := send("GET", "/api/projects", admin, crossSite, ""); code != http.StatusOK {
		t.Errorf("cross-site read: %d, want 200", code)
	}
	if code := send("POST", "/api/projects", admin, sameOrigin, `{"key":"SAME","name":"Same"}`); code != http.StatusCreated {
		t.Errorf("same-origin write: %d, want 201", code)
	}
	if code := send("POST", "/api/projects", tok, crossSite, `{"key":"TOK","name":"Tok"}`); code != http.StatusCreated {
		t.Errorf("bearer write with cross-site headers: %d, want 201", code)
	}
	if code := send("POST", "/api/projects", admin, nil, `{"key":"CLI","name":"No browser headers"}`); code != http.StatusCreated {
		t.Errorf("write without browser headers: %d, want 201", code)
	}
}

// The web UI's multipart upload, sent same-origin with the cookie, works.
func TestSameOriginUploadWithCookie(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	var buf strings.Builder
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "note.txt")
	_, _ = fw.Write([]byte("hello"))
	_ = mw.Close()
	for site, want := range map[string]int{"same-origin": http.StatusCreated, "cross-site": http.StatusForbidden} {
		req, _ := http.NewRequest("POST", ts.URL+"/api/attachments", strings.NewReader(buf.String()))
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Sec-Fetch-Site", site)
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: admin})
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s upload: %d, want %d", site, resp.StatusCode, want)
		}
	}
}

func between(s, a, b string) string {
	_, rest, _ := strings.Cut(s, a)
	v, _, _ := strings.Cut(rest, b)
	return v
}
