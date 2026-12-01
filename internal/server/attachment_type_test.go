package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// An attachment shown inline is served with the type that decided it is safe
// inline, not one guessed from the file name: an .svg uploaded as image/png
// must not reach the browser as image/svg+xml.
func TestInlineAttachmentKeepsItsCheckedType(t *testing.T) {
	ts, srv := newTestServer(t)
	_, body := call(t, "POST", ts.URL+"/api/auth/setup", "", `{"email":"admin@velo.dev","name":"Admin","password":"password123"}`)
	admin := sessionOf(t, body)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="x.svg"`)
	h.Set("Content-Type", "image/png")
	fw, _ := mw.CreatePart(h)
	fw.Write([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`))
	mw.Close()
	req, _ := http.NewRequest("POST", ts.URL+"/api/attachments", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+admin)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Attachment db.Attachment `json:"attachment"`
	}
	json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("upload: %d", resp.StatusCode)
	}

	req, _ = http.NewRequest("GET", ts.URL+out.Attachment.URL, nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	ct, cd := resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition")
	if cd == "" && ct != "image/png" {
		t.Fatalf("served inline as %q; only the checked type image/png may be served inline", ct)
	}

	// A real PNG still shows inline, as image/png.
	_, pngURL, _ := upload(t, ts.URL, srv, admin, "")
	req, _ = http.NewRequest("GET", ts.URL+pngURL, nil)
	req.Header.Set("Authorization", "Bearer "+admin)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if ct, cd := resp.Header.Get("Content-Type"), resp.Header.Get("Content-Disposition"); cd != "" || ct != "image/png" {
		t.Fatalf("a PNG is served as %q with disposition %q, want inline image/png", ct, cd)
	}
}
