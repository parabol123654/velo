package server

import (
	"io/fs"
	"net/http"
	"testing"

	"github.com/parabol123654/velo/web"
)

// Gap 31: the font ships as woff2, served with a font type.
func TestFontsAreWoff2(t *testing.T) {
	ts, _ := newTestServer(t)
	dist, err := web.DistFS()
	if err != nil {
		t.Fatal(err)
	}
	if css, _ := fs.Glob(dist, "assets/*.css"); len(css) == 0 {
		t.Skip("web/dist has no built assets; run make build first")
	}
	if ttf, _ := fs.Glob(dist, "fonts/*.ttf"); len(ttf) > 0 {
		t.Errorf("TTF fonts still embedded: %v", ttf)
	}
	woff2, _ := fs.Glob(dist, "fonts/*.woff2")
	if len(woff2) != 3 {
		t.Fatalf("want 3 woff2 fonts, got %v", woff2)
	}
	for _, f := range woff2 {
		resp, err := http.Get(ts.URL + "/" + f)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "font/woff2" {
			t.Errorf("/%s: %d %q, want 200 font/woff2", f, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
}
