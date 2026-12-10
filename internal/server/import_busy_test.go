package server

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// Known gap 34: a write that cannot get the database because another
// connection (a large import) holds it gets a 503 with Retry-After and a
// message, not a 500.
func TestWriteDuringImportIs503(t *testing.T) {
	ts, srv := newTestServer(t)
	resp, err := http.Post(ts.URL+"/api/auth/setup", "application/json",
		strings.NewReader(`{"email":"admin@velo.dev","name":"Admin","password":"password123"}`))
	if err != nil {
		t.Fatal(err)
	}
	var setup struct {
		SessionToken string `json:"session_token"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&setup)
	resp.Body.Close()

	// Hold the write lock from another connection, as an import does.
	other, err := sql.Open("sqlite", "file:"+filepath.Join(filepath.Dir(srv.uploadsDir), "velo.db")+"?_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	tx, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	req, _ := http.NewRequest("POST", ts.URL+"/api/projects", strings.NewReader(`{"key":"NEW","name":"New"}`))
	req.Header.Set("Authorization", "Bearer "+setup.SessionToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" || !strings.Contains(body.Error, "import") {
		t.Fatalf("write while the database is held: %d Retry-After=%q %q, want 503 with Retry-After naming an import",
			resp.StatusCode, resp.Header.Get("Retry-After"), body.Error)
	}
}
