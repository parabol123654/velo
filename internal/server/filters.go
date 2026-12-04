package server

import (
	"net/http"

	"github.com/parabol123654/velo/internal/db"
)

func (s *Server) handleListFilters(w http.ResponseWriter, r *http.Request) {
	out, err := s.store.ListSavedFilters(currentUser(r).ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateFilter(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name  string `json:"name"`
		Query string `json:"query"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	f, err := s.store.CreateSavedFilter(currentUser(r).ID, body.Name, body.Query)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, f)
}

func (s *Server) handleUpdateFilter(w http.ResponseWriter, r *http.Request) {
	var in db.SavedFilterInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	f, err := s.store.UpdateSavedFilter(currentUser(r).ID, r.PathValue("id"), in)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (s *Server) handleDeleteFilter(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteSavedFilter(currentUser(r).ID, r.PathValue("id")); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
