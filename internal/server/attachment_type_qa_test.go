package server

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

const qaSVG = `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`

// uploadTyped uploads body as name with the part Content-Type partType
// (omitted when partType is "-"), optionally into issueID.
func uploadTyped(t *testing.T, ts, auth, issueID, name, partType, body string) (db.Attachment, int) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if issueID != "" {
		_ = mw.WriteField("issue_id", issueID)
	}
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
	var out struct {
		Attachment db.Attachment `json:"attachment"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return out.Attachment, resp.StatusCode
}

func fetchAtt(t *testing.T, method, url, auth, rng string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, nil)
	if auth != "" {
		req.Header.Set("Authorization", "Bearer "+auth)
	}
	if rng != "" {
		req.Header.Set("Range", rng)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

var qaSafeInline = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// Every combination of file name and claimed part type: an attachment is
// either served inline with exactly one of the four checked image types, or
// as a download. GET, HEAD, single and multi Range requests all agree, and
// the CSP and nosniff headers are always present.
func TestQAAttachmentServedTypeMatrix(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)

	cases := []struct {
		name, partType, body string
		inline               bool
		wantType             string // when inline
	}{
		{"x.svg", "image/png", qaSVG, true, "image/png"},
		{"x.SVG", "image/png", qaSVG, true, "image/png"},
		{"x.svgz", "image/png", qaSVG, true, "image/png"},
		{"x.html", "image/jpeg", "<script>alert(1)</script>", true, "image/jpeg"},
		{"x.htm", "image/gif", "<script>alert(1)</script>", true, "image/gif"},
		{"x.js", "image/gif", "alert(1)", true, "image/gif"},
		{"x.pdf", "image/webp", "%PDF-1.4", true, "image/webp"},
		{"x.txt", "image/png", "hello", true, "image/png"},
		{"x.xml", "image/png", qaSVG, true, "image/png"},
		{"noext", "image/png", qaSVG, true, "image/png"},
		{"x.png", "-", "\x89PNG\r\n\x1a\n", true, "image/png"},
		{"x.PNG", "application/octet-stream", "\x89PNG\r\n\x1a\n", true, "image/png"},
		{"x.jpg", "image/jpeg", "\xff\xd8\xff", true, "image/jpeg"},
		{"x.gif", "image/gif", "GIF89a", true, "image/gif"},
		{"x.webp", "image/webp", "RIFF....WEBP", true, "image/webp"},
		{"x.png.svg", "image/png", qaSVG, true, "image/png"},
		// Not one of the four exact types: always a download.
		{"x.svg", "-", qaSVG, false, ""},
		{"x.svg", "application/octet-stream", qaSVG, false, ""},
		{"x.png", "image/svg+xml", qaSVG, false, ""},
		{"x.png", "text/html", "<script>alert(1)</script>", false, ""},
		{"x.png", "image/png; charset=utf-8", qaSVG, false, ""},
		{"x.png", "IMAGE/PNG", qaSVG, false, ""},
		{"x.png", "Image/Png", qaSVG, false, ""},
		{"x.png", "image/pngx", qaSVG, false, ""},
		{"x.png", "image/x-png", qaSVG, false, ""},
		{"x.html", "text/html", "<script>alert(1)</script>", false, ""},
		{"x.html", "-", "<script>alert(1)</script>", false, ""},
		{"noext", "-", "data", false, ""},
		{"x.jpg", "image/bmp", "BM", false, ""},
	}
	for _, c := range cases {
		t.Run(c.name+"|"+c.partType, func(t *testing.T) {
			att, code := uploadTyped(t, ts.URL, admin, "", c.name, c.partType, c.body)
			if code != http.StatusCreated {
				t.Fatalf("upload: %d", code)
			}
			url := ts.URL + att.URL
			checks := []struct{ method, rng string }{
				{"GET", ""}, {"HEAD", ""}, {"GET", "bytes=0-1"}, {"GET", "bytes=0-0,2-3"},
			}
			for _, k := range checks {
				resp, got := fetchAtt(t, k.method, url, admin, k.rng)
				label := k.method + " " + k.rng
				if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
					t.Fatalf("%s: status %d", label, resp.StatusCode)
				}
				if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
					t.Errorf("%s: nosniff missing", label)
				}
				if !strings.HasPrefix(resp.Header.Get("Content-Security-Policy"), "default-src 'none'") {
					t.Errorf("%s: CSP missing: %q", label, resp.Header.Get("Content-Security-Policy"))
				}
				ct, cd := resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition")
				if c.inline {
					if cd != "" {
						t.Errorf("%s: want inline, got disposition %q", label, cd)
					}
					if k.rng == "bytes=0-0,2-3" {
						// multipart/byteranges: each part carries the checked type.
						if !strings.HasPrefix(ct, "multipart/byteranges") {
							t.Errorf("%s: type %q", label, ct)
						}
						if !strings.Contains(got, "Content-Type: "+c.wantType+"\r\n") {
							t.Errorf("%s: parts lack type %s:\n%q", label, c.wantType, got)
						}
						continue
					}
					if ct != c.wantType {
						t.Errorf("%s: served inline as %q, want %q", label, ct, c.wantType)
					}
				} else {
					if !strings.HasPrefix(cd, "attachment") {
						t.Errorf("%s: want download, got disposition %q (type %q)", label, cd, ct)
					}
					if ct != "application/octet-stream" && !strings.HasPrefix(ct, "multipart/byteranges") {
						t.Errorf("%s: download served as %q, want application/octet-stream", label, ct)
					}
				}
				// Never inline with a type outside the four.
				if cd == "" && !qaSafeInline[ct] && !strings.HasPrefix(ct, "multipart/byteranges") {
					t.Errorf("%s: inline with unchecked type %q", label, ct)
				}
			}
		})
	}
}

// Error responses keep their own type: unknown ids, uploads the caller may
// not see, and tokens for another project all get a 404 that is not dressed
// as an image. An out-of-range Range request on an inline file is a 416, not
// an image either.
func TestQAAttachmentErrorsNotServedAsImage(t *testing.T) {
	e := newQAEnv(t)
	ref := e.issue(e.admin, "OPS", "ops", "", "")
	iss, err := e.srv.store.GetIssue(ref)
	if err != nil {
		t.Fatal(err)
	}
	linked, code := uploadTyped(t, e.ts, e.admin, iss.ID, "x.svg", "image/png", qaSVG)
	if code != http.StatusCreated {
		t.Fatalf("upload linked: %d", code)
	}
	unowned, code := uploadTyped(t, e.ts, e.admin, "", "x.svg", "image/png", qaSVG)
	if code != http.StatusCreated {
		t.Fatalf("upload unowned: %d", code)
	}

	notImage := func(label string, resp *http.Response, body string, want int) {
		t.Helper()
		if resp.StatusCode != want {
			t.Errorf("%s: status %d, want %d", label, resp.StatusCode, want)
		}
		if ct := resp.Header.Get("Content-Type"); strings.HasPrefix(ct, "image/") {
			t.Errorf("%s: error served as %q", label, ct)
		}
		if strings.Contains(body, "<svg") {
			t.Errorf("%s: error body leaks the file", label)
		}
	}
	for _, m := range []string{"GET", "HEAD"} {
		resp, b := fetchAtt(t, m, e.ts+"/api/attachments/nope/x.svg", e.admin, "")
		notImage(m+" unknown id", resp, b, http.StatusNotFound)
		resp, b = fetchAtt(t, m, e.ts+unowned.URL, e.member, "")
		notImage(m+" member on admin's unowned", resp, b, http.StatusNotFound)
		resp, b = fetchAtt(t, m, e.ts+unowned.URL, e.adminOps, "")
		notImage(m+" restricted token on unowned", resp, b, http.StatusNotFound)
		// Other-project tokens get the API's usual 403 (checkProject).
		resp, b = fetchAtt(t, m, e.ts+linked.URL, e.adminDev, "")
		notImage(m+" DEV token on OPS attachment", resp, b, http.StatusForbidden)
		resp, b = fetchAtt(t, m, e.ts+linked.URL, "", "")
		if resp.StatusCode == http.StatusOK || strings.HasPrefix(resp.Header.Get("Content-Type"), "image/") || strings.Contains(b, "<svg") {
			t.Errorf("%s no auth: %d %q", m, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	resp, b := fetchAtt(t, "GET", e.ts+linked.URL, e.admin, "bytes=9999-")
	notImage("unsatisfiable range", resp, b, http.StatusRequestedRangeNotSatisfiable)

	// The allowed readers still get it inline as the checked type.
	for _, auth := range []string{e.admin, e.adminOps, e.member, e.adminRO} {
		resp, _ := fetchAtt(t, "GET", e.ts+linked.URL, auth, "")
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" || resp.Header.Get("Content-Disposition") != "" {
			t.Errorf("allowed reader: %d %q %q", resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition"))
		}
	}
	resp, _ = fetchAtt(t, "GET", e.ts+unowned.URL, e.admin, "")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" {
		t.Errorf("uploader on own unowned: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	// A conditional request answered 304 carries no stale image type body.
	resp, _ = fetchAtt(t, "GET", e.ts+linked.URL, e.admin, "")
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		req, _ := http.NewRequest("GET", e.ts+linked.URL, nil)
		req.Header.Set("Authorization", "Bearer "+e.admin)
		req.Header.Set("If-Modified-Since", lm)
		r2, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r2.Body.Close()
		if r2.StatusCode != http.StatusNotModified {
			t.Errorf("conditional GET: %d", r2.StatusCode)
		}
	}
}
