package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/parabol123654/velo/internal/db"
)

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	has, err := s.store.HasUsers()
	if err != nil {
		writeErr(w, err)
		return
	}
	u, _, _ := s.authenticateRequest(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"has_users": has,
		"user":      u,
	})
}

func (s *Server) handleAuthSetup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	var u *db.User
	ok, err := s.throttledByIP(w, r, db.ErrConflict, func() (err error) {
		u, err = s.store.CreateFirstAdmin(body.Email, body.Name, body.Password)
		return err
	})
	if !ok {
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	tok, exp, err := s.store.CreateSession(u.ID, sessionTTL)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.setSessionCookie(w, r, tok, exp)
	writeJSON(w, http.StatusCreated, map[string]any{"user": u, "session_token": tok})
}

// throttledByIP runs do holding a place in the client IP's counter, the one
// login uses, so a refused setup or an unknown invite code counts like a
// wrong password: it is a failure when do's error is failure. When the IP is
// locked out it answers 429 itself and returns false.
func (s *Server) throttledByIP(w http.ResponseWriter, r *http.Request, failure error, do func() error) (ok bool, err error) {
	res, wait := s.logins.reserve(s.loginKey(r))
	if wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed attempts; try again later"})
		return false, nil
	}
	defer func() { s.logins.settle(res, errors.Is(err, failure)) }() // even on a panic
	return true, do()
}

// maxLoggedEmail is the longest email a failed login logs (RFC 5321's limit).
const maxLoggedEmail = 254

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	// Count the attempt before bcrypt, so requests sent at once cannot all
	// get past the limit; give it back unless the password was wrong.
	res, wait := s.logins.reserve(s.loginKey(r))
	if wait > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many failed logins; try again later"})
		return
	}
	var u *db.User
	var err error
	func() {
		defer func() { s.logins.settle(res, errors.Is(err, db.ErrUnauthorized)) }() // even on a panic
		u, err = s.store.AuthenticatePassword(body.Email, body.Password)
	}()
	if errors.Is(err, db.ErrUnauthorized) {
		// Never the password: the email and the client are enough to see an attack.
		// At most the longest valid address, so one request cannot write megabytes.
		email := body.Email
		if len(email) > maxLoggedEmail {
			email = email[:maxLoggedEmail] + "…"
		}
		log.Printf("login failed for %q from %s", email, s.client(r))
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	tok, exp, err := s.store.CreateSession(u.ID, sessionTTL)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.setSessionCookie(w, r, tok, exp)
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "session_token": tok})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookieName); err == nil {
		if err := s.store.DeleteSession(c.Value); db.IsBusy(err) {
			writeErr(w, err) // a large import runs: the session would live on
			return
		}
		s.hub.DisconnectSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAcceptInvite(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code     string `json:"code"`
		Email    string `json:"email"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	var u *db.User
	ok, err := s.throttledByIP(w, r, db.ErrNotFound, func() (err error) {
		u, err = s.store.AcceptInvite(body.Code, body.Email, body.Name, body.Password)
		return err
	})
	if !ok {
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	tok, exp, err := s.store.CreateSession(u.ID, sessionTTL)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("user.created", "", u)
	s.setSessionCookie(w, r, tok, exp)
	writeJSON(w, http.StatusCreated, map[string]any{"user": u, "session_token": tok})
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.ListUsers()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, users)
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email    string `json:"email"`
		Name     string `json:"name"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	if body.Role == "" {
		body.Role = "member"
	}
	u, err := s.store.CreateUserDirect(body.Email, body.Name, body.Password, body.Role)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("user.created", "", u)
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	var in db.UpdateUserInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	u, err := s.store.UpdateUser(currentUser(r).ID, r.PathValue("id"), in)
	if err != nil {
		writeErr(w, err)
		return
	}
	if u.DisabledAt != nil {
		s.hub.DisconnectUser(u.ID)
	}
	s.hub.Broadcast("user.updated", "", u)
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteUser(currentUser(r).ID, id); err != nil {
		writeErr(w, err)
		return
	}
	s.hub.DisconnectUser(id)
	s.hub.Broadcast("user.deleted", "", map[string]string{"id": id})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.store.ResetPassword(r.PathValue("id"), body.Password); err != nil {
		writeErr(w, err)
		return
	}
	s.hub.DisconnectUser(r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// requestSession is the session token the request was authenticated with,
// read as authenticateRequest reads it: a bearer header wins (a "vs_" token
// is a session, anything else an API token, so ""), else the cookie.
func requestSession(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		if tok := strings.TrimSpace(auth[7:]); strings.HasPrefix(tok, "vs_") {
			return tok
		}
		return ""
	}
	if c, err := r.Cookie(sessionCookieName); err == nil {
		return c.Value
	}
	return ""
}

// handleChangePassword changes the caller's own password and signs out their
// other sessions, keeping the one used for this request.
func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	keep := requestSession(r)
	if err := s.store.ChangePassword(currentUser(r).ID, body.CurrentPassword, body.NewPassword, keep); err != nil {
		writeErr(w, err)
		return
	}
	s.hub.DisconnectSessions(currentUser(r).ID, keep) // the sessions just signed out
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.store.ListAPITokens(currentUser(r).ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tokens)
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
		db.TokenScope
	}
	// Strict: a scope that does not parse, or a misspelled scope field,
	// must not leave a token for every project with write access.
	limited := io.LimitReader(r.Body, 4<<20)
	dec := json.NewDecoder(limited)
	dec.DisallowUnknownFields()
	if err := decodeOne(dec, limited, &body); err != nil {
		writeErr(w, fmt.Errorf("%w: invalid token request: %v", db.ErrValidation, err))
		return
	}
	raw, meta, err := s.store.CreateAPIToken(currentUser(r).ID, body.Name, body.TokenScope)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":      raw,
		"token_meta": meta,
	})
}

func (s *Server) handleDeleteToken(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteAPIToken(currentUser(r).ID, r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	s.hub.DisconnectToken(r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListInvites(w http.ResponseWriter, r *http.Request) {
	invites, err := s.store.ListInvites()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, invites)
}

func (s *Server) handleCreateInvite(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Role string `json:"role"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	inv, err := s.store.CreateInvite(currentUser(r).ID, body.Role, 7*24*time.Hour)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, inv)
}

func (s *Server) handleDeleteInvite(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteInvite(r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
