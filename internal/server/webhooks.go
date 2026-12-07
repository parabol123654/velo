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
	"sync/atomic"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

// Outgoing webhooks (#8). Every issue.* and comment.* event the SSE hub
// broadcasts is POSTed, off the request path, to each enabled webhook whose
// project matches (none: every project). Each webhook has its own worker and
// bounded in-memory queue, so a slow URL holds up only its own deliveries; a
// failed attempt is retried after each of retryDelays. Nothing survives a
// restart.
type webhooks struct {
	store       *db.Store
	timeout     time.Duration   // per attempt
	retryDelays []time.Duration // a failed attempt is retried after each, in turn
	queueSize   int

	ctx    context.Context
	cancel context.CancelFunc

	reloadMu sync.Mutex // one reload at a time, so an older read never replaces a newer one

	mu      sync.Mutex
	targets []db.WebhookTarget
	queues  map[string]*hookQueue // by webhook id; started on its first delivery
	closed  bool
}

// hookQueue is one webhook's queue and worker. Its context ends when the
// webhook is deleted or disabled, or when all webhooks close.
type hookQueue struct {
	ch      chan *delivery
	ctx     context.Context
	cancel  context.CancelFunc
	dropped atomic.Bool // a drop is recorded; cleared by the next recorded attempt
}

type delivery struct {
	webhookID string
	projectID string // of the event, checked again when it is sent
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
		queues:      map[string]*hookQueue{},
	}
	w.reload()
	return w
}

// reload reads the enabled webhooks again, after one was added, changed or
// removed, and stops the workers of those no longer enabled. A failure keeps
// the previous list.
func (w *webhooks) reload() {
	w.reloadMu.Lock()
	defer w.reloadMu.Unlock()
	t, err := w.store.WebhookTargets()
	if err != nil {
		log.Printf("webhooks: %v", err)
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.targets = t
	for id, q := range w.queues {
		if w.targetLocked(id) == nil {
			q.cancel()
			delete(w.queues, id)
		}
	}
}

// target returns the current settings of an enabled webhook, or nil.
func (w *webhooks) target(id string) *db.WebhookTarget {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.targetLocked(id)
}

func (w *webhooks) targetLocked(id string) *db.WebhookTarget {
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
		w.enqueue(&delivery{webhookID: id, projectID: projectID, event: eventType, body: body})
	}
}

func webhookBody(eventType string, payload any) ([]byte, error) {
	return json.Marshal(struct {
		Type    string    `json:"type"`
		Payload any       `json:"payload"`
		SentAt  time.Time `json:"sent_at"`
	}{eventType, payload, time.Now().UTC()})
}

// enqueue queues d on its webhook's worker, starting it if needed. A full
// queue drops d; the first drop since the last recorded attempt is recorded,
// off the caller's goroutine.
func (w *webhooks) enqueue(d *delivery) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.targetLocked(d.webhookID) == nil {
		return
	}
	q := w.queues[d.webhookID]
	if q == nil {
		q = &hookQueue{ch: make(chan *delivery, w.queueSize)}
		q.ctx, q.cancel = context.WithCancel(w.ctx)
		w.queues[d.webhookID] = q
		go w.work(q)
	}
	select {
	case q.ch <- d:
	default:
		if q.dropped.CompareAndSwap(false, true) {
			go w.record(d.webhookID, 0, fmt.Errorf("delivery queue full: %s event dropped", d.event))
		}
	}
}

func (w *webhooks) work(q *hookQueue) {
	for {
		select {
		case <-q.ctx.Done():
			return
		case d := <-q.ch:
			w.deliver(q, d)
		}
	}
}

func (w *webhooks) deliver(q *hookQueue, d *delivery) {
	// The current URL and secret, also for a retry. Drop the event if the
	// webhook was deleted, disabled or moved to another project meanwhile.
	t := w.target(d.webhookID)
	if t == nil || (t.ProjectID != "" && t.ProjectID != d.projectID) {
		return
	}
	status, err := w.send(q.ctx, t, d.event, d.body)
	if q.ctx.Err() != nil {
		return // closing, deleted or disabled: nothing to record
	}
	w.record(d.webhookID, status, err)
	q.dropped.Store(false)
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
			msg = strings.ToValidUTF8(msg[:500], "")
		}
	}
	if err := w.store.RecordWebhookDelivery(id, status, msg, time.Now()); err != nil {
		log.Printf("webhooks: record delivery: %v", err)
	}
}

// Close stops every worker: it drops queued and retrying deliveries and
// cancels the ones in progress, so shutdown does not wait on a slow URL.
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
