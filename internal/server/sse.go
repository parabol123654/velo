package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

type Event struct {
	Type    string `json:"type"`
	Payload any    `json:"payload"`
	// projectID scopes the event for project-restricted API tokens; "" means
	// not tied to a project (user events). Not sent to clients.
	projectID string
	// userID, if set, is the only user whose streams get the event.
	userID string
}

// hiddenProject marks an event whose project could not be determined: only
// unrestricted clients receive it.
const hiddenProject = "?"

type sseClient struct {
	userID   string
	projects []string // nil: every project
	// The credential that opened the stream, so revoking it ends the stream:
	// an API token's ID, or else a hash of the session token.
	tokenID string
	session string
}

// sessionKey is how a stream remembers its session without keeping the token.
func sessionKey(raw string) string {
	if raw == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (c sseClient) wants(ev Event) bool {
	if ev.userID != "" && ev.userID != c.userID {
		return false
	}
	if c.projects == nil || ev.projectID == "" {
		return true
	}
	for _, id := range c.projects {
		if id == ev.projectID {
			return true
		}
	}
	return false
}

type SSEHub struct {
	mu      sync.Mutex
	clients map[chan Event]sseClient
	closed  bool // set by Close: new streams end at once
	// onBroadcast, if set, also gets every event (outgoing webhooks).
	onBroadcast func(eventType, projectID string, payload any)
	// stillValid, if set, checks the request's credential again once its
	// stream is registered, and at each keepalive (see ServeHTTP).
	stillValid func(*http.Request) bool
	keepalive  time.Duration // 25 s; tests shorten it
}

func NewSSEHub() *SSEHub {
	return &SSEHub{
		clients:   make(map[chan Event]sseClient),
		keepalive: 25 * time.Second,
	}
}

// Subscribe registers a stream; projects limits it to those project IDs (nil: all).
func (h *SSEHub) Subscribe(userID string, projects []string) (chan Event, func()) {
	return h.subscribe(sseClient{userID: userID, projects: projects})
}

func (h *SSEHub) subscribe(c sseClient) (chan Event, func()) {
	// Room for a burst from one request (a blocker refreshes every issue it
	// blocks); a stream that still falls behind is closed by Broadcast.
	ch := make(chan Event, 256)
	h.mu.Lock()
	if h.closed {
		close(ch)
	} else {
		h.clients[ch] = c
	}
	h.mu.Unlock()
	return ch, func() { h.remove(ch) }
}

// Close ends every open stream and any opened later, so a server shutdown
// does not wait on them; clients reconnect to the next process.
func (h *SSEHub) Close() {
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.disconnect(func(sseClient) bool { return true })
}

// remove closes ch once; safe to call again after DisconnectUser closed it.
func (h *SSEHub) remove(ch chan Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[ch]; ok {
		delete(h.clients, ch)
		close(ch)
	}
}

// DisconnectUser ends every open stream of a user (disabled, deleted or
// password reset), so they stop receiving events without waiting to reconnect.
func (h *SSEHub) DisconnectUser(userID string) {
	h.disconnect(func(c sseClient) bool { return c.userID == userID })
}

// DisconnectToken ends the streams opened with a deleted API token.
func (h *SSEHub) DisconnectToken(tokenID string) {
	h.disconnect(func(c sseClient) bool { return c.tokenID == tokenID })
}

// DisconnectSessions ends a user's session streams except those of the
// session keep (raw token, "" for none). API token streams are not sessions.
func (h *SSEHub) DisconnectSessions(userID, keep string) {
	k := sessionKey(keep)
	h.disconnect(func(c sseClient) bool { return c.userID == userID && c.session != "" && c.session != k })
}

// DisconnectSession ends the streams of one session (raw token), e.g. on logout.
func (h *SSEHub) DisconnectSession(raw string) {
	k := sessionKey(raw)
	h.disconnect(func(c sseClient) bool { return k != "" && c.session == k })
}

func (h *SSEHub) disconnect(match func(sseClient) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch, c := range h.clients {
		if match(c) {
			delete(h.clients, ch)
			close(ch)
		}
	}
}

// Broadcast sends an event to every stream allowed to see projectID.
func (h *SSEHub) Broadcast(eventType, projectID string, payload any) {
	if h.onBroadcast != nil {
		h.onBroadcast(eventType, projectID, payload)
	}
	h.send(Event{Type: eventType, Payload: payload, projectID: projectID})
}

// BroadcastToUser sends an event only to userID's streams allowed to see
// projectID. An empty userID reaches nobody. It triggers no webhook.
func (h *SSEHub) BroadcastToUser(eventType, userID, projectID string, payload any) {
	if userID == "" {
		return
	}
	h.send(Event{Type: eventType, Payload: payload, projectID: projectID, userID: userID})
}

func (h *SSEHub) send(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch, c := range h.clients {
		if !c.wants(ev) {
			continue
		}
		select {
		case ch <- ev:
		default:
			// The client is too slow and would miss this event. End its
			// stream instead: it reconnects, and the web UI reloads once on
			// every reconnect, so nothing stays out of date.
			delete(h.clients, ch)
			close(ch)
		}
	}
}

func (h *SSEHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	c := sseClient{projects: allowedProjects(r)}
	if u := currentUser(r); u != nil {
		c.userID = u.ID
	}
	if t := currentToken(r); t != nil {
		c.tokenID = t.ID
	} else {
		c.session = sessionKey(requestSession(r))
	}
	ch, unsub := h.subscribe(c)
	defer unsub()
	// The credential was checked before the stream was registered. A
	// revocation in between found nothing to close, so check again now:
	// any later revocation finds the stream.
	if h.stillValid != nil && !h.stillValid(r) {
		writeErr(w, db.ErrUnauthorized)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	fmt.Fprintf(w, "event: connected\ndata: {\"ok\":true}\n\n")
	flusher.Flush()

	ticker := time.NewTicker(h.keepalive)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			// A session that expired ends its stream; nothing else notices.
			if h.stillValid != nil && !h.stillValid(r) {
				return
			}
			fmt.Fprintf(w, ": keepalive\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
			flusher.Flush()
		}
	}
}
