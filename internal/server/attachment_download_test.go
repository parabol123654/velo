package server

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"
	"testing"
)

// An attachment that is not shown inline is a plain download: served as
// application/octet-stream whatever its name, with a sandboxing CSP.
func TestAttachmentDownloadIsOctetStream(t *testing.T) {
	ts, _ := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)
	for _, tc := range []struct{ name, partType string }{
		{"x.html", "text/html"},
		{"x.svg", "image/svg+xml"},
		{"notes.txt", "text/plain"},
	} {
		att, code := uploadTyped(t, ts.URL, admin, "", tc.name, tc.partType, "<script>alert(1)</script>")
		if code != http.StatusCreated {
			t.Fatalf("%s: upload %d", tc.name, code)
		}
		resp, _ := fetchAtt(t, "GET", ts.URL+att.URL, admin, "")
		if ct := resp.Header.Get("Content-Type"); ct != "application/octet-stream" {
			t.Errorf("%s: Content-Type %q, want application/octet-stream", tc.name, ct)
		}
		if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment") {
			t.Errorf("%s: Content-Disposition %q", tc.name, cd)
		}
		if csp := resp.Header.Get("Content-Security-Policy"); !strings.HasSuffix(csp, "; sandbox") {
			t.Errorf("%s: CSP %q, want it to end with sandbox", tc.name, csp)
		}
	}
	// An SVG is offered as a link, not embedded as an image it would not be.
	_, svgBody := uploadRaw(t, ts.URL, admin, "x.svg", "image/svg+xml")
	if !strings.Contains(svgBody, `"markdown":"[x.svg]`) {
		t.Errorf("svg upload markdown: %s", svgBody)
	}
	// A real image is still shown inline, with its checked type.
	att, _ := uploadTyped(t, ts.URL, admin, "", "a.png", "image/png", "\x89PNG\r\n\x1a\n")
	resp, _ := fetchAtt(t, "GET", ts.URL+att.URL, admin, "")
	if resp.Header.Get("Content-Type") != "image/png" || resp.Header.Get("Content-Disposition") != "" {
		t.Errorf("png: %q %q", resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition"))
	}
}

func uploadRaw(t *testing.T, ts, auth, name, partType string) (int, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+name+`"`)
	h.Set("Content-Type", partType)
	fw, _ := mw.CreatePart(h)
	fw.Write([]byte("<svg/>"))
	mw.Close()
	req, _ := http.NewRequest("POST", ts+"/api/attachments", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+auth)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}
