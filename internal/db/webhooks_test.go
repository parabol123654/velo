package db

import (
	"errors"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)


// #8: outgoing webhooks are stored with a server-made secret that only
// CreateWebhook and WebhookTargets return.
func TestWebhooks(t *testing.T) {
	st := newTestStore(t)
	dev, err := st.CreateProject("DEV", "Dev", "")
	if err != nil {
		t.Fatal(err)
	}

	for _, raw := range []string{"", "   ", "ftp://example.com/x", "http://", "https://", "example.com/hook", "not a url", "javascript:alert(1)", "http:///path"} {
		if _, err := st.CreateWebhook(WebhookInput{URL: ptr(raw)}); !errors.Is(err, ErrValidation) {
			t.Errorf("url %q: want ErrValidation, got %v", raw, err)
		}
	}
	if _, err := st.CreateWebhook(WebhookInput{}); !errors.Is(err, ErrValidation) {
		t.Errorf("no url: want ErrValidation, got %v", err)
	}
	if _, err := st.CreateWebhook(WebhookInput{URL: ptr("https://example.com/h"), Project: ptr("NOPE")}); !errors.Is(err, ErrValidation) {
		t.Errorf("unknown project: want ErrValidation, got %v", err)
	}

	global, err := st.CreateWebhook(WebhookInput{URL: ptr(" https://example.com/all ")})
	if err != nil {
		t.Fatal(err)
	}
	if global.URL != "https://example.com/all" || global.ProjectID != "" || !global.Enabled {
		t.Fatalf("global: %+v", global)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(global.Secret) {
		t.Fatalf("secret %q: want 64 hex characters", global.Secret)
	}
	scoped, err := st.CreateWebhook(WebhookInput{URL: ptr("http://10.0.0.5:8080/velo"), Project: ptr("dev")})
	if err != nil {
		t.Fatal(err)
	}
	if scoped.ProjectID != dev.ID || scoped.ProjectKey != "DEV" || scoped.Secret == global.Secret {
		t.Fatalf("scoped: %+v", scoped)
	}

	list, err := st.ListWebhooks()
	if err != nil || len(list) != 2 {
		t.Fatalf("list: %v %v", list, err)
	}
	for _, w := range list {
		if w.Secret != "" {
			t.Fatalf("ListWebhooks returned a secret: %+v", w)
		}
	}
	got, err := st.GetWebhook(scoped.ID)
	if err != nil || got.Secret != "" || got.ProjectKey != "DEV" {
		t.Fatalf("get: %+v %v", got, err)
	}

	// Update: disable, move to all projects, change the URL; the secret stays.
	up, err := st.UpdateWebhook(scoped.ID, WebhookInput{Enabled: ptr(false), Project: ptr(""), URL: ptr("https://hooks.example.com/x")})
	if err != nil || up.Enabled || up.ProjectID != "" || up.URL != "https://hooks.example.com/x" || up.Secret != "" {
		t.Fatalf("update: %+v %v", up, err)
	}
	if _, err := st.UpdateWebhook(scoped.ID, WebhookInput{URL: ptr("ftp://x")}); !errors.Is(err, ErrValidation) {
		t.Fatalf("bad url on update: %v", err)
	}
	if _, err := st.UpdateWebhook("missing", WebhookInput{Enabled: ptr(true)}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}

	// Targets: enabled ones only, with their secret.
	targets, err := st.WebhookTargets()
	if err != nil || len(targets) != 1 || targets[0].ID != global.ID || targets[0].Secret != global.Secret || targets[0].URL != global.URL {
		t.Fatalf("targets: %+v %v", targets, err)
	}
	one, err := st.WebhookTarget(scoped.ID) // disabled, still found for a test delivery
	if err != nil || one.Secret != scoped.Secret {
		t.Fatalf("target: %+v %v", one, err)
	}

	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	if err := st.RecordWebhookDelivery(global.ID, 500, "HTTP 500", at); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetWebhook(global.ID)
	if got.LastStatus != 500 || got.LastError != "HTTP 500" || got.LastDeliveryAt == nil || !got.LastDeliveryAt.Equal(at) {
		t.Fatalf("recorded: %+v", got)
	}
	if err := st.RecordWebhookDelivery("missing", 200, "", at); err != nil {
		t.Fatalf("recording for a deleted webhook must be a no-op: %v", err)
	}

	if err := st.DeleteWebhook(global.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteWebhook(global.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}

	// A project webhook goes with its project.
	again, err := st.CreateWebhook(WebhookInput{URL: ptr("https://example.com/dev"), Project: ptr("DEV")})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.DeleteProject("DEV"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetWebhook(again.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("webhook of a deleted project: %v", err)
	}
}

// A database made before webhooks gets the table when it is opened.
func TestWebhooksMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "velo.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().Exec(`DROP TABLE webhooks`); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.CreateWebhook(WebhookInput{URL: ptr("https://example.com/h")}); err != nil {
		t.Fatalf("after migrate: %v", err)
	}
}
