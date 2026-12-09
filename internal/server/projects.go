package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/parabol123654/velo/internal/db"
)

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.store.ListProjects()
	if err != nil {
		writeErr(w, err)
		return
	}
	if t := currentToken(r); t != nil && t.Restricted() {
		visible := projects[:0]
		for _, p := range projects {
			if t.AllowsProject(p.ID) {
				visible = append(visible, p)
			}
		}
		projects = visible
	}
	writeJSON(w, http.StatusOK, projects)
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key         string `json:"key"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	p, err := s.store.CreateProject(body.Key, body.Name, body.Description)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("project.created", p.ID, p)
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetProject(r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	states, err := s.store.ListWorkflowStates(p.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	labels, err := s.store.ListLabels(p.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	cycles, err := s.store.ListCycles(p.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project": p,
		"states":  states,
		"labels":  labels,
		"cycles":  cycles,
	})
}

func (s *Server) handleListStates(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.ResolveProject(r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	states, err := s.store.ListWorkflowStates(p.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, states)
}

func (s *Server) handleCreateState(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.GetProject(r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		Name     string  `json:"name"`
		Category string  `json:"category"`
		Color    string  `json:"color"`
		Position float64 `json:"position"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	st, err := s.store.CreateWorkflowState(p.ID, body.Name, body.Category, body.Color, body.Position)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("project.updated", p.ID, p)
	writeJSON(w, http.StatusCreated, st)
}

func (s *Server) handleUpdateState(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name     string   `json:"name"`
		Category string   `json:"category"`
		Color    string   `json:"color"`
		Position *float64 `json:"position"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	st, err := s.store.UpdateWorkflowState(r.PathValue("id"), body.Name, body.Category, body.Color, body.Position)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("state.updated", st.ProjectID, st)
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleListLabels(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.ResolveProject(r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	labels, err := s.store.ListLabels(p.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, labels)
}

func (s *Server) handleCreateLabel(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.ResolveProject(r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		Name  string `json:"name"`
		Color string `json:"color"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	l, err := s.store.CreateLabel(p.ID, body.Name, body.Color)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("label.created", p.ID, l)
	writeJSON(w, http.StatusCreated, l)
}

func (s *Server) handleDeleteLabel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	projectID, err := s.store.ProjectIDOf("label", id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := s.store.DeleteLabel(id); err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("label.deleted", projectID, map[string]string{"id": id})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListCycles(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.ResolveProject(r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	cycles, err := s.store.ListCycles(p.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cycles)
}

func (s *Server) handleCreateCycle(w http.ResponseWriter, r *http.Request) {
	p, err := s.store.ResolveProject(r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		StartDate   string `json:"start_date"`
		EndDate     string `json:"end_date"`
		Status      string `json:"status"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	c, err := s.store.CreateCycle(p.ID, body.Name, body.Description, body.StartDate, body.EndDate, body.Status)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("cycle.created", c.ProjectID, c)
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleUpdateCycle(w http.ResponseWriter, r *http.Request) {
	var in db.UpdateCycleInput // only the fields in the body change
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	c, err := s.store.UpdateCycle(r.PathValue("id"), in)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("cycle.updated", c.ProjectID, c)
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) handleExportProject(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	format := strings.ToLower(r.URL.Query().Get("format"))
	if format == "md" || format == "markdown" {
		md, err := s.store.ExportProjectMarkdown(ref)
		if err != nil {
			writeErr(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(md))
		return
	}
	bundle, err := s.store.ExportProjectJSON(ref)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, bundle)
}

func (s *Server) handleImportProject(w http.ResponseWriter, r *http.Request) {
	var bundle db.ExportBundle
	if err := decodeImport(w, r, &bundle, fmt.Sprintf("the project file is larger than %d MB", maxImportBody>>20)); err != nil {
		writeErr(w, err)
		return
	}
	res, err := s.storeFor(r).ImportProjectBundle(currentUser(r).ID, &bundle)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("project.created", res.ID, &res.Project)
	writeJSON(w, http.StatusCreated, res)
}

// maxImportBody caps one import batch (#16) or project file; velo import
// splits bigger batches.
const maxImportBody = 32 << 20

// decodeImport reads an import body of up to maxImportBody, which ordinary
// requests (decodeJSON, 4 MB) would cut short; tooBig says what to do instead.
func decodeImport(w http.ResponseWriter, r *http.Request, dst any, tooBig string) error {
	body := http.MaxBytesReader(w, r.Body, maxImportBody)
	err := decodeOne(json.NewDecoder(body), body, dst)
	var maxErr *http.MaxBytesError
	switch {
	case errors.As(err, &maxErr):
		return fmt.Errorf("%w: %s", db.ErrValidation, tooBig)
	case err != nil:
		return fmt.Errorf("%w: invalid JSON body", db.ErrValidation)
	}
	return nil
}

// handleImportIssues imports a batch of issues from another tracker into the
// project (db.ImportIssues). With ?dry_run=1 it reports and writes nothing.
// A real import sends one project.updated, so open boards reload once.
func (s *Server) handleImportIssues(w http.ResponseWriter, r *http.Request) {
	var batch db.ImportBatch
	if err := decodeImport(w, r, &batch, fmt.Sprintf("the import batch is larger than %d MB; send fewer issues at a time", maxImportBody>>20)); err != nil {
		writeErr(w, err)
		return
	}
	// An unrecognized value must not turn a dry run into a real import.
	dryRun := false
	switch v := strings.ToLower(r.URL.Query().Get("dry_run")); v {
	case "1", "true":
		dryRun = true
	case "", "0", "false":
	default:
		writeErr(w, fmt.Errorf("%w: dry_run must be 1, true, 0 or false, got %q", db.ErrValidation, v))
		return
	}
	res, err := s.storeFor(r).ImportIssues(currentUser(r).ID, r.PathValue("ref"), &batch, dryRun)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !dryRun && res.Created+res.Comments+res.Links > 0 {
		if p, err := s.store.GetProject(r.PathValue("ref")); err == nil {
			s.hub.Broadcast("project.updated", p.ID, p)
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	p, err := s.store.UpdateProject(r.PathValue("ref"), body.Name, body.Description)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("project.updated", p.ID, p)
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	p, gone, err := s.store.DeleteProject(r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	s.removeUploads(gone)
	s.webhooks.reload() // its webhooks went with it
	s.hub.Broadcast("project.deleted", p.ID, map[string]string{"id": p.ID, "key": p.Key})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteCycle(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	projectID, _ := s.store.ProjectIDOf("cycle", id)
	if err := s.store.DeleteCycle(id); err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("cycle.deleted", projectID, map[string]string{"id": id})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
