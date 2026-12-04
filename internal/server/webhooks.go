package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// Outgoing webhooks (#8). Every issue.* and comment.* event the SSE hub
// broadcasts is POSTed, off the request path, to each enabled webhook whose
// project matches (none: every project). One worker sends from a bounded
// in-memory queue; a failure is retried after each of retryDelays. Nothing
// survives a restart.
type webhooks struct {
	store       *db.Store
	timeout     time.Duration   // per attempt
	retryDelays []time.Duration // a failed attempt is retried after each, in turn
	queueSize   int

	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
	queue  chan *delivery

	mu      sync.Mutex
	targets []db.WebhookTarget
	closed  bool
}

type delivery struct {
	webhookID string
	event     string
	body      []byte
	retries   int // retries already used
}

func newWebhooks(store *db.Store) *webhooks {
	ctx, cancel := context.WithCancel(context.Background())
	w := &webhooks{
		store:       store,
		timeout:     10 * time.Second,
		retryDelays: []time.Duration{time.Second, 10 * time.Second, time.Minute},
		queueSize:   256,
		ctx:         ctx,
		cancel:      cancel,
	}
	w.reload()
	return w
}

// reload reads the enabled webhooks again, after one was added, changed or
// removed. A failure keeps the previous list.
func (w *webhooks) reload() {
	t, err := w.store.WebhookTargets()
	if err != nil {
		log.Printf("webhooks: %v", err)
		return
	}
	w.mu.Lock()
	w.targets = t
	w.mu.Unlock()
}

// target returns the current settings of an enabled webhook, or nil.
func (w *webhooks) target(id string) *db.WebhookTarget {
	w.mu.Lock()
	defer w.mu.Unlock()
	for i := range w.targets {
		if w.targets[i].ID == id {
			t := w.targets[i]
			return &t
		}
	}
	return nil
}

// event is called by SSEHub.Broadcast. The payload is encoded at once, so a
// later change to it is not sent.
func (w *webhooks) event(eventType, projectID string, payload any) {
	if !strings.HasPrefix(eventType, "issue.") && !strings.HasPrefix(eventType, "comment.") {
		return
	}
	var ids []string
	w.mu.Lock()
	if !w.closed {
		for _, t := range w.targets {
			if t.ProjectID == "" || t.ProjectID == projectID {
				ids = append(ids, t.ID)
			}
		}
	}
	w.mu.Unlock()
	if len(ids) == 0 {
		return
	}
	body, err := webhookBody(eventType, payload)
	if err != nil {
		log.Printf("webhooks: encode %s: %v", eventType, err)
		return
	}
	for _, id := range ids {
		w.enqueue(&delivery{webhookID: id, event: eventType, body: body})
	}
}

func webhookBody(eventType string, payload any) ([]byte, error) {
	return json.Marshal(struct {
		Type    string    `json:"type"`
		Payload any       `json:"payload"`
		SentAt  time.Time `json:"sent_at"`
	}{eventType, payload, time.Now().UTC()})
}

func (w *webhooks) enqueue(d *delivery) {
	w.once.Do(w.start)
	w.mu.Lock()
	closed, queued := w.closed, false
	if !closed {
		select {
		case w.queue <- d:
			queued = true
		default:
		}
	}
	w.mu.Unlock()
	if !closed && !queued {
		w.record(d.webhookID, 0, fmt.Errorf("delivery queue full: %s event dropped", d.event))
	}
}

func (w *webhooks) start() {
	w.queue = make(chan *delivery, w.queueSize)
	go func() {
		for {
			select {
			case <-w.ctx.Done():
				return
			case d := <-w.queue:
				w.deliver(d)
			}
		}
	}()
}

func (w *webhooks) deliver(d *delivery) {
	t := w.target(d.webhookID)
	if t == nil { // deleted or disabled meanwhile
		return
	}
	status, err := w.send(w.ctx, t, d.event, d.body)
	if w.ctx.Err() != nil {
		return // closing: nothing to record
	}
	w.record(d.webhookID, status, err)
	if err == nil || d.retries >= len(w.retryDelays) {
		return
	}
	delay := w.retryDelays[d.retries]
	d.retries++
	time.AfterFunc(delay, func() { w.enqueue(d) })
}

// send makes one attempt. Anything but a 2xx answer is a failure; a
// redirect is not followed.
func (w *webhooks) send(ctx context.Context, t *db.WebhookTarget, event string, body []byte) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.URL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	mac := hmac.New(sha256.New, []byte(t.Secret))
	mac.Write(body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Velo-Webhook")
	req.Header.Set("X-Velo-Event", event)
	req.Header.Set("X-Velo-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	client := &http.Client{
		Timeout:       w.timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

func (w *webhooks) record(id string, status int, err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
		if len(msg) > 500 {
			msg = msg[:500]
		}
	}
	if err := w.store.RecordWebhookDelivery(id, status, msg, time.Now()); err != nil {
		log.Printf("webhooks: record delivery: %v", err)
	}
}

// Close drops queued and retrying deliveries and cancels the one in
// progress, so shutdown does not wait on a slow URL.
func (w *webhooks) Close() {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	w.cancel()
}

func (s *Server) handleListWebhooks(w http.ResponseWriter, r *http.Request) {
	out, err := s.store.ListWebhooks()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetWebhook(w http.ResponseWriter, r *http.Request) {
	out, err := s.store.GetWebhook(r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateWebhook(w http.ResponseWriter, r *http.Request) {
	var in db.WebhookInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	out, err := s.store.CreateWebhook(in)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.webhooks.reload()
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) handleUpdateWebhook(w http.ResponseWriter, r *http.Request) {
	var in db.WebhookInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	out, err := s.store.UpdateWebhook(r.PathValue("id"), in)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.webhooks.reload()
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteWebhook(r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	s.webhooks.reload()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleTestWebhook sends one webhook.test event now, enabled or not, with no
// retry, and answers with the outcome, which is also recorded.
func (s *Server) handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	t, err := s.store.WebhookTarget(r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	body, err := webhookBody("webhook.test", map[string]string{"id": t.ID})
	if err != nil {
		writeErr(w, err)
		return
	}
	status, sendErr := s.webhooks.send(r.Context(), t, "webhook.test", body)
	s.webhooks.record(t.ID, status, sendErr)
	msg := ""
	if sendErr != nil {
		msg = sendErr.Error()
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": status, "error": msg})
}
