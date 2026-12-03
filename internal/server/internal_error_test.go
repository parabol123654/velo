package server

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/parabol123654/velo/internal/db"
)

// A 500 hides the internal error from the client and logs it instead; other
// statuses keep their message.
// It swaps the global logger, so it must not run in parallel.
func TestWriteErrHidesInternalError(t *testing.T) {
	var logged bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(prev) })

	rec := httptest.NewRecorder()
	writeErr(rec, errors.New("secret db detail"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d", rec.Code)
	}
	if body := strings.TrimSpace(rec.Body.String()); body != `{"error":"internal server error"}` {
		t.Errorf("500 body = %s", body)
	}
	if !strings.Contains(logged.String(), "secret db detail") {
		t.Errorf("the internal error was not logged: %q", logged.String())
	}

	rec = httptest.NewRecorder()
	writeErr(rec, fmt.Errorf("%w: title cannot be empty", db.ErrValidation))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "title cannot be empty") {
		t.Errorf("400: %d %s", rec.Code, rec.Body.String())
	}
}
