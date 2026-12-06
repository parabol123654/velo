package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/parabol123654/velo/internal/db"
)

// handleListNotifications lists the user's inbox, newest first:
// ?unread=1 or true for unread only (0, false or none: all), ?limit=N
// (default 50, at most 200).
func (s *Server) handleListNotifications(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	limit := 0
	if v := qv.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			writeErr(w, fmt.Errorf("%w: limit must be a positive number, got %q", db.ErrValidation, v))
			return
		}
		limit = n
	}
	var unreadOnly bool
	switch v := strings.ToLower(qv.Get("unread")); v {
	case "1", "true":
		unreadOnly = true
	case "", "0", "false":
	default:
		writeErr(w, fmt.Errorf("%w: unread must be 1, true, 0 or false, got %q", db.ErrValidation, v))
		return
	}
	ns, unread, err := s.store.ListNotifications(currentUser(r).ID, unreadOnly, limit, allowedProjects(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, db.NotificationList{Notifications: ns, UnreadCount: unread})
}

// handleReadNotifications marks {"ids":[...]} or {"all":true} read.
func (s *Server) handleReadNotifications(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []string `json:"ids"`
		All bool     `json:"all"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	unread, err := s.store.MarkNotificationsRead(currentUser(r).ID, body.IDs, body.All, allowedProjects(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"unread_count": unread})
}

func (s *Server) handleWatchIssue(w http.ResponseWriter, r *http.Request) {
	if err := s.store.WatchIssue(currentUser(r).ID, r.PathValue("ref")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"watching": true})
}

func (s *Server) handleUnwatchIssue(w http.ResponseWriter, r *http.Request) {
	if err := s.store.UnwatchIssue(currentUser(r).ID, r.PathValue("ref")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"watching": false})
}
