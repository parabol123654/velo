package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// uploadMD uploads body as name with part type partType ("-" omits it) and
// returns the attachment URL and the markdown the server suggests.
func uploadMD(t *testing.T, ts, auth, name, partType, body string) (string, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+name+`"`)
	if partType != "-" {
		h.Set("Content-Type", partType)
	}
	fw, _ := mw.CreatePart(h)
	_, _ = fw.Write([]byte(body))
	_ = mw.Close()
	req, _ := http.NewRequest("POST", ts+"/api/attachments", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+auth)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("upload %s: %d %s", name, resp.StatusCode, b)
	}
	var out struct {
		Attachment struct {
			URL string `json:"url"`
		} `json:"attachment"`
		Markdown string `json:"markdown"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Attachment.URL, out.Markdown
}

func qaSandboxed(t *testing.T, label string, resp *http.Response) {
	t.Helper()
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.HasSuffix(csp, "; sandbox") {
		t.Errorf("%s: CSP %q does not end with sandbox", label, csp)
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("%s: nosniff missing", label)
	}
}

// The upload markdown embeds an image exactly when the file is then served
// inline, and links it otherwise; the link target is the attachment URL.
func TestQAUploadMarkdownMatchesServedType(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	cases := []struct {
		name, partType string
		embed          bool
	}{
		{"a.png", "image/png", true},
		{"a.jpg", "image/jpeg", true},
		{"a.gif", "image/gif", true},
		{"a.webp", "image/webp", true},
		{"a.png", "-", true},
		{"a.PNG", "application/octet-stream", true},
		{"a.jpeg", "-", true},
		{"a.webp", "application/octet-stream", true},
		{"a.gif", "", true},
		{"a.svg", "image/svg+xml", false},
		{"a.svg", "-", false},
		{"a.svg", "application/octet-stream", false},
		{"a.bmp", "image/bmp", false},
		{"a.avif", "image/avif", false},
		{"a.ico", "image/x-icon", false},
		{"a.png", "image/png; charset=x", false},
		{"a.png", "IMAGE/PNG", false},
		{"a.jpg", "image/jpg", false},
		{"a.html", "text/html", false},
		{"a.xhtml", "application/xhtml+xml", false},
		{"a.xml", "text/xml", false},
		{"a.pdf", "application/pdf", false},
		{"a.txt", "text/plain", false},
		{"a.js", "text/javascript", false},
		{"a.json", "application/json", false},
		{"noext", "-", false},
		{"index.png", "image/png", true},
	}
	for _, c := range cases {
		url, md := uploadMD(t, ts.URL, admin, c.name, c.partType, "data")
		want := "[" + c.name + "](" + url + ")"
		if c.embed {
			want = "!" + want
		}
		if md != want {
			t.Errorf("%s|%s: markdown %q, want %q", c.name, c.partType, md, want)
		}
		resp, _ := fetchAtt(t, "GET", ts.URL+url, admin, "")
		inline := resp.Header.Get("Content-Disposition") == ""
		if inline != c.embed {
			t.Errorf("%s|%s: served inline=%v (%q) but markdown embed=%v", c.name, c.partType, inline, resp.Header.Get("Content-Type"), c.embed)
		}
		if !c.embed && resp.Header.Get("Content-Type") != "application/octet-stream" {
			t.Errorf("%s|%s: download served as %q", c.name, c.partType, resp.Header.Get("Content-Type"))
		}
		qaSandboxed(t, c.name+"|"+c.partType, resp)
	}
}

// Rows written by earlier versions keep whatever type was stored then; any
// type but the four exact image types is served as a download.
func TestQALegacyStoredTypesServedAsDownload(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	users, _ := srv.store.ListUsers()
	adminID := users[0].ID
	for i, ct := range []string{
		"text/html", "text/html; charset=utf-8", "TEXT/HTML", "image/svg+xml",
		"application/xhtml+xml", "text/xml", "application/xml", "application/pdf",
		"text/plain", "text/javascript", "", " image/png", "image/png ", "Image/Png",
		"image/png;", "multipart/x-mixed-replace; boundary=x",
	} {
		storage := "legacy" + string(rune('a'+i)) + "_page.html"
		if err := os.WriteFile(filepath.Join(srv.uploadsDir, storage), []byte("<html><script>1</script></html>"), 0o644); err != nil {
			t.Fatal(err)
		}
		att, err := srv.store.CreateAttachment(adminID, "", "page.html", ct, storage, 31)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range []string{"GET", "HEAD"} {
			resp, got := fetchAtt(t, m, ts.URL+att.URL, admin, "")
			label := m + " " + ct
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s: status %d", label, resp.StatusCode)
			}
			if got := resp.Header.Get("Content-Type"); got != "application/octet-stream" {
				t.Errorf("%s: Content-Type %q", label, got)
			}
			if cd := resp.Header.Get("Content-Disposition"); cd != `attachment; filename="page.html"` {
				t.Errorf("%s: Content-Disposition %q", label, cd)
			}
			if m == "GET" && !strings.Contains(got, "<html>") {
				t.Errorf("%s: body %q", label, got)
			}
			qaSandboxed(t, label, resp)
		}
	}
}

// Every response of the attachment endpoint, success or not, carries the
// sandboxing CSP: inline, download, Range single and multi, 304, 416, and a
// row whose file is gone.
func TestQAAttachmentSandboxOnEveryResponse(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	pngURL, _ := uploadMD(t, ts.URL, admin, "a.png", "image/png", "\x89PNG\r\n\x1a\n0123456789")
	htmlURL, _ := uploadMD(t, ts.URL, admin, "a.html", "text/html", "<html>0123456789</html>")
	for _, u := range []string{pngURL, htmlURL} {
		for _, rng := range []string{"", "bytes=0-1", "bytes=0-0,2-3", "bytes=-3", "bytes=5-"} {
			resp, got := fetchAtt(t, "GET", ts.URL+u, admin, rng)
			label := u + " " + rng
			if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
				t.Errorf("%s: status %d", label, resp.StatusCode)
			}
			qaSandboxed(t, label, resp)
			if u == htmlURL {
				ct := resp.Header.Get("Content-Type")
				if strings.HasPrefix(ct, "multipart/byteranges") {
					if strings.Count(got, "Content-Type: application/octet-stream\r\n") != 2 || strings.Contains(got, "text/html") {
						t.Errorf("%s: parts %q", label, got)
					}
				} else if ct != "application/octet-stream" {
					t.Errorf("%s: Content-Type %q", label, ct)
				}
			}
		}
		for _, rng := range []string{"bytes=9999-", "bytes=abc", "bytes=5-2"} {
			resp, got := fetchAtt(t, "GET", ts.URL+u, admin, rng)
			label := u + " " + rng
			if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
				if ct := resp.Header.Get("Content-Type"); strings.HasPrefix(ct, "image/") || strings.Contains(ct, "html") {
					t.Errorf("%s: 416 typed %q", label, ct)
				}
				if strings.Contains(got, "PNG") || strings.Contains(got, "<html>") {
					t.Errorf("%s: 416 body %q", label, got)
				}
			}
			qaSandboxed(t, label, resp)
		}
		resp, _ := fetchAtt(t, "GET", ts.URL+u, admin, "")
		lm := resp.Header.Get("Last-Modified")
		if lm == "" {
			t.Fatalf("%s: no Last-Modified", u)
		}
		req, _ := http.NewRequest("GET", ts.URL+u, nil)
		req.Header.Set("Authorization", "Bearer "+admin)
		req.Header.Set("If-Modified-Since", lm)
		r2, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r2.Body.Close()
		if r2.StatusCode != http.StatusNotModified {
			t.Errorf("%s: conditional GET %d", u, r2.StatusCode)
		}
		qaSandboxed(t, u+" 304", r2)
		// If-Range with a stale date ignores the Range: whole file, same type.
		req, _ = http.NewRequest("GET", ts.URL+u, nil)
		req.Header.Set("Authorization", "Bearer "+admin)
		req.Header.Set("Range", "bytes=0-1")
		req.Header.Set("If-Range", "Mon, 02 Jan 2006 15:04:05 GMT")
		r3, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r3.Body.Close()
		if r3.StatusCode != http.StatusOK {
			t.Errorf("%s: If-Range stale: %d", u, r3.StatusCode)
		}
		if u == htmlURL && r3.Header.Get("Content-Type") != "application/octet-stream" {
			t.Errorf("If-Range html: %q", r3.Header.Get("Content-Type"))
		}
		qaSandboxed(t, u+" If-Range", r3)
	}
	// A row whose file is missing: a 404 that is neither the stored type nor a page.
	users, _ := srv.store.ListUsers()
	gone, err := srv.store.CreateAttachment(users[0].ID, "", "gone.html", "text/html", "nofile_gone.html", 1)
	if err != nil {
		t.Fatal(err)
	}
	resp, _ := fetchAtt(t, "GET", ts.URL+gone.URL, admin, "")
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("missing file: %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); strings.Contains(ct, "html") {
		t.Errorf("missing file: %q", ct)
	}
	qaSandboxed(t, "missing file", resp)
}

// Who may download a non-image upload is unchanged by the new type: the
// uploader and admins for an unowned upload, the project's readers once an
// issue owns it; restricted tokens follow their projects.
func TestQADownloadPermissions(t *testing.T) {
	e := newQAEnv(t)
	ref := e.issue(e.admin, "DEV", "dev", "", "")
	iss, err := e.srv.store.GetIssue(ref)
	if err != nil {
		t.Fatal(err)
	}
	owned, code := uploadTyped(t, e.ts, e.member, iss.ID, "a.html", "text/html", "<html>x</html>")
	if code != http.StatusCreated {
		t.Fatalf("upload owned: %d", code)
	}
	mine, code := uploadTyped(t, e.ts, e.member, "", "b.html", "text/html", "<html>y</html>")
	if code != http.StatusCreated {
		t.Fatalf("upload unowned: %d", code)
	}
	adminOwn, code := uploadTyped(t, e.ts, e.admin, "", "c.html", "text/html", "<html>z</html>")
	if code != http.StatusCreated {
		t.Fatalf("upload admin unowned: %d", code)
	}
	cases := []struct {
		label, url, auth string
		want             int
	}{
		{"no auth owned", owned.URL, "", http.StatusUnauthorized},
		{"admin owned", owned.URL, e.admin, http.StatusOK},
		{"member owned", owned.URL, e.member, http.StatusOK},
		{"read-only owned", owned.URL, e.adminRO, http.StatusOK},
		{"DEV token owned", owned.URL, e.memberDev, http.StatusOK},
		{"OPS token owned", owned.URL, e.adminOps, http.StatusForbidden},
		{"uploader unowned", mine.URL, e.member, http.StatusOK},
		{"admin unowned", mine.URL, e.admin, http.StatusOK},
		{"uploader DEV token unowned", mine.URL, e.memberDev, http.StatusNotFound},
		{"other member unowned", adminOwn.URL, e.member, http.StatusNotFound},
	}
	for _, c := range cases {
		resp, got := fetchAtt(t, "GET", e.ts+c.url, c.auth, "")
		if resp.StatusCode != c.want {
			t.Errorf("%s: %d, want %d", c.label, resp.StatusCode, c.want)
		}
		ct := resp.Header.Get("Content-Type")
		if c.want == http.StatusOK {
			if ct != "application/octet-stream" || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
				t.Errorf("%s: %q %q", c.label, ct, resp.Header.Get("Content-Disposition"))
			}
		} else if strings.Contains(got, "<html>") || strings.Contains(ct, "html") {
			t.Errorf("%s: refusal leaks %q %q", c.label, ct, got)
		}
	}
}

// An upload named index.html (any type): the URL the server hands out must
// serve the file, not redirect elsewhere.
func TestQAAttachmentNamedIndexHTML(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, c := range []struct{ name, partType, body string }{
		{"index.html", "text/html", "<html>idx</html>"},
		{"index.html", "image/png", "\x89PNG\r\n\x1a\nidx"},
	} {
		url, md := uploadMD(t, ts.URL, admin, c.name, c.partType, c.body)
		if !strings.Contains(md, url) {
			t.Errorf("markdown %q lacks %q", md, url)
		}
		req, _ := http.NewRequest("GET", ts.URL+url, nil)
		req.Header.Set("Authorization", "Bearer "+admin)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(got), "idx") {
			t.Errorf("%s as %s: GET %s = %d Location %q, want 200 with the file", c.name, c.partType, url, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
}
