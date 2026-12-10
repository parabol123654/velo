package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

const (
	sessionCookieName = "velo_session"
	sessionTTL        = 30 * 24 * time.Hour
	maxUploadSize     = 20 << 20 // 20 MB
)

type contextKey int

const userCtxKey contextKey = 1

type Server struct {
	store       *db.Store
	uploadsDir  string
	hub         *SSEHub
	webhooks    *webhooks
	staticFS    fs.FS
	mux         *http.ServeMux
	logins      *loginLimiter
	gitMu       sync.Mutex // one webhook delivery at a time, so redeliveries do not duplicate comments
	crossOrigin *http.CrossOriginProtection

	// GitHubWebhookSecret enables POST /api/webhooks/github when non-empty.
	GitHubWebhookSecret string

	// TrustProxy believes X-Forwarded-Proto and X-Forwarded-For, which only
	// a reverse proxy in front of Velo should set (velo serve --trust-proxy).
	TrustProxy bool
}

func New(store *db.Store, dataDir string, staticFS fs.FS) (*Server, error) {
	uploadsDir := filepath.Join(dataDir, "uploads")
	if err := os.MkdirAll(uploadsDir, 0o755); err != nil {
		return nil, fmt.Errorf("create uploads dir: %w", err)
	}
	s := &Server{
		store:       store,
		uploadsDir:  uploadsDir,
		hub:         NewSSEHub(),
		webhooks:    newWebhooks(store),
		staticFS:    staticFS,
		mux:         http.NewServeMux(),
		logins:      newLoginLimiter(),
		crossOrigin: http.NewCrossOriginProtection(),
	}
	// Sessions that expired while the server was down; later ones end at
	// their next use, and their streams at the next keepalive. Housekeeping
	// only: an expired session is refused anyway, so a failure is logged.
	if _, err := store.DeleteExpiredSessions(); err != nil {
		log.Printf("delete expired sessions: %v", err)
	}
	s.hub.onBroadcast = s.webhooks.event
	if _, err := store.DeleteOldNotifications(); err != nil {
		log.Printf("delete old notifications: %v", err)
	}
	// A notification goes live to its user only (#7).
	store.SetNotifyHook(func(ns []db.Notification) {
		for _, n := range ns {
			s.hub.BroadcastToUser("notification.created", n.UserID, n.ProjectID, n)
		}
	})
	s.hub.stillValid = func(r *http.Request) bool {
		_, _, err := s.authenticateRequest(r)
		return err == nil
	}
	s.routes()
	return s, nil
}

func (s *Server) Hub() *SSEHub {
	return s.hub
}

// Close ends the event streams and the outgoing webhook deliveries, which
// would otherwise keep a shutdown waiting. velo serve calls it on shutdown.
func (s *Server) Close() {
	s.hub.Close()
	s.webhooks.Close()
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	s.serve(rec, r)
	// A refused request leaves a trace: method, path (quoted, so it cannot
	// start a log line of its own; never the query, which can hold search
	// text) and the client, never headers or the body.
	switch rec.status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
		path := r.URL.Path
		if len(path) > maxLoggedPath {
			path = path[:maxLoggedPath] + "…"
		}
		log.Printf("refused: %d %s %q from %s", rec.status, r.Method, path, s.client(r))
	}
}

// maxLoggedPath is the longest path a refused request logs, so one request
// cannot write a megabyte.
const maxLoggedPath = 512

// statusRecorder notes the status a handler answers with.
type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusRecorder) WriteHeader(code int) {
	if !w.wrote {
		w.status, w.wrote = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}

// Flush keeps live updates (SSE) streaming through the recorder.
func (w *statusRecorder) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	// Images load only from Velo, so a remote image in Markdown cannot report
	// who viewed it. Attachments replace this with their own policy.
	h.Set("Content-Security-Policy", "img-src 'self'")
	// A browser write from another site could ride on the session cookie
	// (CSRF). Only a Bearer header replaces the cookie (authenticateRequest),
	// and a browser never adds one by itself, so every other request is
	// checked, one with another scheme such as Basic included.
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Authorization"))), "bearer ") {
		if err := s.crossOrigin.Check(r); err != nil {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "cross-origin request refused"})
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func currentUser(r *http.Request) *db.User {
	u, _ := r.Context().Value(userCtxKey).(*db.User)
	return u
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, db.ErrValidation):
		status = http.StatusBadRequest
	case errors.Is(err, db.ErrUnauthorized):
		status = http.StatusUnauthorized
	case errors.Is(err, db.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, db.ErrConflict):
		status = http.StatusConflict
	case errors.Is(err, db.ErrForbidden):
		status = http.StatusForbidden
	case db.IsBusy(err):
		w.Header().Set("Retry-After", "5")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "the database is busy with a large import; try again shortly"})
		return
	default:
		// The message may hold database or library details: log it, do not send it.
		log.Printf("internal error: %v", err)
		writeJSON(w, status, map[string]string{"error": "internal server error"})
		return
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func decodeJSON(r *http.Request, dst any) error {
	body := io.LimitReader(r.Body, 4<<20)
	if err := decodeOne(json.NewDecoder(body), body, dst); err != nil {
		return fmt.Errorf("%w: invalid JSON body", db.ErrValidation)
	}
	return nil
}

// decodeOne decodes one JSON value from dec, which reads body, and refuses
// anything but whitespace after it. The rest is read byte by byte rather than
// with dec.Token, which rescans trailing whitespace on every refill, and a read
// error such as *http.MaxBytesError is returned as it is.
func decodeOne(dec *json.Decoder, body io.Reader, dst any) error {
	if err := dec.Decode(dst); err != nil {
		return err
	}
	rest := bufio.NewReader(io.MultiReader(dec.Buffered(), body))
	for {
		c, err := rest.ReadByte()
		switch {
		case err == io.EOF:
			return nil
		case err != nil:
			return err
		case c != ' ' && c != '\t' && c != '\n' && c != '\r':
			return errors.New("unexpected data after the JSON value")
		}
	}
}

// authenticateRequest returns the caller and, when an API token was used, the token.
func (s *Server) authenticateRequest(r *http.Request) (*db.User, *db.APIToken, error) {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		tok := strings.TrimSpace(auth[7:])
		if strings.HasPrefix(tok, "vs_") {
			u, err := s.store.GetUserBySession(tok)
			return u, nil, err
		}
		return s.store.GetUserByAPIToken(tok)
	}
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		u, err := s.store.GetUserBySession(c.Value)
		return u, nil, err
	}
	return nil, nil, db.ErrUnauthorized
}

// requireAuth authenticates the request and applies API token limits: a
// read-only token may only use GET, and rule (see scope.go) covers projects.
func (s *Server) requireAuth(rule tokenRule, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, tok, err := s.authenticateRequest(r)
		if err != nil {
			writeErr(w, db.ErrUnauthorized)
			return
		}
		ctx := context.WithValue(r.Context(), userCtxKey, u)
		if tok != nil {
			ctx = context.WithValue(ctx, tokenCtxKey, tok)
		}
		r = r.WithContext(ctx)
		if tok != nil && tok.Access == "read" && r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeErr(w, forbidden("this token is read-only"))
			return
		}
		if rule != nil {
			if err := rule(r); err != nil {
				writeErr(w, err)
				return
			}
		}
		next(w, r)
	}
}

// requireAdmin allows signed-in admins only; API tokens never reach admin actions.
func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.requireAuth(sessionOnly, func(w http.ResponseWriter, r *http.Request) {
		if currentUser(r).Role != "admin" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "admin role required"})
			return
		}
		next(w, r)
	})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, exp time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  exp,
		MaxAge:   int(time.Until(exp).Seconds()),
		HttpOnly: true,
		Secure:   s.isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

// isHTTPS reports whether the browser reached Velo over HTTPS: directly over
// TLS, or, with TrustProxy, through a proxy that says so.
func (s *Server) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !s.TrustProxy {
		return false
	}
	// The last line, like X-Forwarded-For: the one the trusted proxy added.
	v := r.Header.Values("X-Forwarded-Proto")
	return len(v) > 0 && strings.EqualFold(strings.TrimSpace(v[len(v)-1]), "https")
}

func (s *Server) routes() {
	// Health & Auth
	// The health check queries the database, so a server whose database is
	// gone or unreadable is not reported healthy.
	s.mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		if err := s.store.Ping(r.Context()); err != nil {
			log.Printf("health check: %v", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "error", "error": "database unavailable"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	s.mux.HandleFunc("GET /api/auth/status", s.handleAuthStatus)
	s.mux.HandleFunc("POST /api/auth/setup", s.handleAuthSetup)
	s.mux.HandleFunc("POST /api/auth/login", s.handleAuthLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleAuthLogout)
	s.mux.HandleFunc("POST /api/auth/accept-invite", s.handleAcceptInvite)
	s.mux.HandleFunc("POST /api/webhooks/github", s.handleGitHubWebhook)

	// SSE live stream
	s.mux.HandleFunc("GET /api/events", s.requireAuth(filtered, s.hub.ServeHTTP))

	// Users, Tokens & Invites
	s.mux.HandleFunc("GET /api/users", s.requireAuth(filtered, s.handleListUsers))
	s.mux.HandleFunc("POST /api/users", s.requireAdmin(s.handleCreateUser))
	s.mux.HandleFunc("PATCH /api/users/{id}", s.requireAdmin(s.handleUpdateUser))
	s.mux.HandleFunc("DELETE /api/users/{id}", s.requireAdmin(s.handleDeleteUser))
	s.mux.HandleFunc("POST /api/users/{id}/password", s.requireAdmin(s.handleResetPassword))
	s.mux.HandleFunc("POST /api/auth/password", s.requireAuth(sessionOnly, s.handleChangePassword))
	// Saved filters belong to the user, not to a project: any token of the
	// user may use them (read-only tokens only GET, as everywhere).
	s.mux.HandleFunc("GET /api/filters", s.requireAuth(filtered, s.handleListFilters))
	s.mux.HandleFunc("POST /api/filters", s.requireAuth(filtered, s.handleCreateFilter))
	s.mux.HandleFunc("PATCH /api/filters/{id}", s.requireAuth(filtered, s.handleUpdateFilter))
	s.mux.HandleFunc("DELETE /api/filters/{id}", s.requireAuth(filtered, s.handleDeleteFilter))
	// Notifications belong to the user; a project-restricted token sees and
	// marks only those of its projects.
	s.mux.HandleFunc("GET /api/notifications", s.requireAuth(filtered, s.handleListNotifications))
	s.mux.HandleFunc("POST /api/notifications/read", s.requireAuth(filtered, s.handleReadNotifications))
	s.mux.HandleFunc("GET /api/tokens", s.requireAuth(sessionOnly, s.handleListTokens))
	s.mux.HandleFunc("POST /api/tokens", s.requireAuth(sessionOnly, s.handleCreateToken))
	s.mux.HandleFunc("DELETE /api/tokens/{id}", s.requireAuth(sessionOnly, s.handleDeleteToken))
	s.mux.HandleFunc("GET /api/invites", s.requireAdmin(s.handleListInvites))
	s.mux.HandleFunc("POST /api/invites", s.requireAdmin(s.handleCreateInvite))
	s.mux.HandleFunc("DELETE /api/invites/{id}", s.requireAdmin(s.handleDeleteInvite))

	// Outgoing webhooks (#8): admins only, like users and invites.
	s.mux.HandleFunc("GET /api/webhooks", s.requireAdmin(s.handleListWebhooks))
	s.mux.HandleFunc("POST /api/webhooks", s.requireAdmin(s.handleCreateWebhook))
	s.mux.HandleFunc("GET /api/webhooks/{id}", s.requireAdmin(s.handleGetWebhook))
	s.mux.HandleFunc("PATCH /api/webhooks/{id}", s.requireAdmin(s.handleUpdateWebhook))
	s.mux.HandleFunc("DELETE /api/webhooks/{id}", s.requireAdmin(s.handleDeleteWebhook))
	s.mux.HandleFunc("POST /api/webhooks/{id}/test", s.requireAdmin(s.handleTestWebhook))

	// Projects, States, Labels, Cycles & Export/Import
	s.mux.HandleFunc("GET /api/projects", s.requireAuth(filtered, s.handleListProjects))
	s.mux.HandleFunc("POST /api/projects", s.requireAuth(allProjects, s.handleCreateProject))
	s.mux.HandleFunc("GET /api/projects/{ref}", s.requireAuth(s.inProject("project"), s.handleGetProject))
	s.mux.HandleFunc("PATCH /api/projects/{ref}", s.requireAuth(s.inProject("project"), s.handleUpdateProject))
	s.mux.HandleFunc("DELETE /api/projects/{ref}", s.requireAdmin(s.handleDeleteProject))
	s.mux.HandleFunc("GET /api/projects/{ref}/states", s.requireAuth(s.inProject("project"), s.handleListStates))
	s.mux.HandleFunc("POST /api/projects/{ref}/states", s.requireAuth(s.inProject("project"), s.handleCreateState))
	s.mux.HandleFunc("PATCH /api/states/{id}", s.requireAuth(s.inProject("state"), s.handleUpdateState))
	s.mux.HandleFunc("GET /api/projects/{ref}/labels", s.requireAuth(s.inProject("project"), s.handleListLabels))
	s.mux.HandleFunc("POST /api/projects/{ref}/labels", s.requireAuth(s.inProject("project"), s.handleCreateLabel))
	s.mux.HandleFunc("DELETE /api/labels/{id}", s.requireAuth(s.inProject("label"), s.handleDeleteLabel))
	s.mux.HandleFunc("GET /api/projects/{ref}/cycles", s.requireAuth(s.inProject("project"), s.handleListCycles))
	s.mux.HandleFunc("POST /api/projects/{ref}/cycles", s.requireAuth(s.inProject("project"), s.handleCreateCycle))
	s.mux.HandleFunc("PATCH /api/cycles/{id}", s.requireAuth(s.inProject("cycle"), s.handleUpdateCycle))
	s.mux.HandleFunc("DELETE /api/cycles/{id}", s.requireAuth(s.inProject("cycle"), s.handleDeleteCycle))
	s.mux.HandleFunc("GET /api/projects/{ref}/export", s.requireAuth(s.inProject("project"), s.handleExportProject))
	s.mux.HandleFunc("POST /api/projects/import", s.requireAuth(allProjects, s.handleImportProject))
	s.mux.HandleFunc("POST /api/projects/{ref}/import", s.requireAuth(s.inProject("project"), s.handleImportIssues))

	// Issues, Search, Comments, Activities & Attachments
	s.mux.HandleFunc("GET /api/search", s.requireAuth(filtered, s.handleSearch))
	s.mux.HandleFunc("GET /api/issues", s.requireAuth(filtered, s.handleListIssues))
	s.mux.HandleFunc("GET /api/issues/next", s.requireAuth(filtered, s.handleNextIssue))
	s.mux.HandleFunc("POST /api/issues/{ref}/claim", s.requireAuth(s.inProject("issue"), s.handleClaimIssue))
	s.mux.HandleFunc("POST /api/issues/{ref}/checklist", s.requireAuth(s.inProject("issue"), s.handleCheckItem))
	s.mux.HandleFunc("POST /api/issues", s.requireAuth(filtered, s.handleCreateIssue))
	s.mux.HandleFunc("GET /api/issues/{ref}", s.requireAuth(s.inProject("issue"), s.handleGetIssue))
	s.mux.HandleFunc("PATCH /api/issues/{ref}", s.requireAuth(s.inProject("issue"), s.handleUpdateIssue))
	s.mux.HandleFunc("DELETE /api/issues/{ref}", s.requireAuth(s.inProject("issue"), s.handleDeleteIssue))
	s.mux.HandleFunc("GET /api/issues/{ref}/comments", s.requireAuth(s.inProject("issue"), s.handleListComments))
	s.mux.HandleFunc("POST /api/issues/{ref}/comments", s.requireAuth(s.inProject("issue"), s.handleAddComment))
	s.mux.HandleFunc("PUT /api/issues/{ref}/watch", s.requireAuth(s.inProject("issue"), s.handleWatchIssue))
	s.mux.HandleFunc("DELETE /api/issues/{ref}/watch", s.requireAuth(s.inProject("issue"), s.handleUnwatchIssue))
	s.mux.HandleFunc("GET /api/issues/{ref}/activities", s.requireAuth(s.inProject("issue"), s.handleListActivities))
	s.mux.HandleFunc("POST /api/issues/{ref}/links", s.requireAuth(s.inProject("issue"), s.handleLinkIssues))
	s.mux.HandleFunc("DELETE /api/issues/{ref}/links/{target}", s.requireAuth(s.inProject("issue"), s.handleUnlinkIssues))
	s.mux.HandleFunc("PATCH /api/comments/{id}", s.requireAuth(s.inProject("comment"), s.handleUpdateComment))
	s.mux.HandleFunc("DELETE /api/comments/{id}", s.requireAuth(s.inProject("comment"), s.handleDeleteComment))
	s.mux.HandleFunc("POST /api/attachments", s.requireAuth(filtered, s.handleUploadAttachment))
	s.mux.HandleFunc("GET /api/attachments/{id}/{filename}", s.requireAuth(s.inProject("attachment"), s.handleServeAttachment))

	// Catch-all: 404 JSON for unknown /api/*, SPA static files otherwise
	s.mux.HandleFunc("/", s.handleSPA)
}

func (s *Server) handleSPA(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "api endpoint not found"})
		return
	}
	if s.staticFS == nil {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("Velo API Server"))
		return
	}

	cleanPath := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if cleanPath == "" {
		cleanPath = "index.html"
	}
	if f, err := s.staticFS.Open(cleanPath); err == nil {
		_ = f.Close()
		http.FileServer(http.FS(s.staticFS)).ServeHTTP(w, r)
		return
	}
	// SPA client-side router fallback
	indexBytes, err := fs.ReadFile(s.staticFS, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(indexBytes)
}
