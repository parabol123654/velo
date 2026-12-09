package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/parabol123654/velo/internal/db"
)

// handleSearch runs q in the issue query syntax (db.ParseIssueQuery).
func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	res, err := s.store.SearchIssuesFor(r.URL.Query().Get("q"), limit, allowedProjects(r), currentUser(r).ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListIssues(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	var prio *int
	if len(qv["priority"]) > 1 {
		writeErr(w, fmt.Errorf("%w: give priority once", db.ErrValidation))
		return
	}
	if pStr := qv.Get("priority"); pStr != "" {
		p, err := strconv.Atoi(pStr)
		if err != nil || p < 0 || p > 4 {
			writeErr(w, fmt.Errorf("%w: priority must be 0 to 4, got %q", db.ErrValidation, pStr))
			return
		}
		prio = &p
	}
	noDesc := false
	switch v := strings.ToLower(qv.Get("summary")); v {
	case "1", "true":
		noDesc = true
	case "", "0", "false":
	default:
		writeErr(w, fmt.Errorf("%w: summary must be 1, true, 0 or false, got %q", db.ErrValidation, v))
		return
	}
	limit, _ := strconv.Atoi(qv.Get("limit"))
	f := db.IssueFilter{
		ProjectRef:    qv.Get("project"),
		StateID:       qv.Get("state"),
		StateCategory: qv.Get("category"),
		CycleID:       qv.Get("cycle"),
		AssigneeID:    qv.Get("assignee"),
		Priority:      prio,
		ParentID:      qv.Get("parent"),
		LabelID:       qv.Get("label"),
		Unblocked:     qv.Get("unblocked") == "true" || qv.Get("unblocked") == "1",
		NoDescription: noDesc,
		Limit:         limit,
		ProjectIDs:    allowedProjects(r),
	}
	// q is the issue query syntax; its filters add to the parameters above.
	q, err := db.ParseIssueQuery(qv.Get("q"))
	if err == nil {
		err = f.Merge(q)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	f.ResolveMe(currentUser(r).ID)
	issues, err := s.store.ListIssues(f)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, issues)
}

func (s *Server) handleCreateIssue(w http.ResponseWriter, r *http.Request) {
	var in db.CreateIssueInput
	if err := decodeJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if p, err := s.store.ResolveProject(in.ProjectRef); err == nil {
		if err := checkProject(r, p.ID); err != nil {
			writeErr(w, err)
			return
		}
	}
	iss, err := s.storeFor(r).CreateIssue(currentUser(r).ID, in)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("issue.created", iss.ProjectID, iss)
	writeJSON(w, http.StatusCreated, iss)
}

func (s *Server) handleGetIssue(w http.ResponseWriter, r *http.Request) {
	iss, err := s.store.GetIssue(r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if r.URL.Query().Get("detail") == "1" {
		comments, err := s.store.ListComments(iss.ID)
		if err != nil {
			writeErr(w, err)
			return
		}
		activities, err := s.store.ListActivities(iss.ID)
		if err != nil {
			writeErr(w, err)
			return
		}
		watching, err := s.store.IsWatching(currentUser(r).ID, iss.ID)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"issue":      iss,
			"comments":   comments,
			"activities": activities,
			"watching":   watching,
		})
		return
	}
	writeJSON(w, http.StatusOK, iss)
}

func (s *Server) handleUpdateIssue(w http.ResponseWriter, r *http.Request) {
	var patch db.UpdateIssueInput
	if err := decodeJSON(r, &patch); err != nil {
		writeErr(w, err)
		return
	}
	iss, err := s.storeFor(r).UpdateIssue(currentUser(r).ID, r.PathValue("ref"), patch)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("issue.updated", iss.ProjectID, iss)
	if patch.StateID != nil {
		s.publishBlocked(iss.ID) // finishing or reopening a blocker changes them
	}
	writeJSON(w, http.StatusOK, iss)
}

func (s *Server) handleDeleteIssue(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	iss, err := s.store.GetIssue(ref)
	if err != nil {
		writeErr(w, err)
		return
	}
	blocked, _ := s.store.BlockedIssueIDs(iss.ID)
	gone, err := s.store.DeleteIssue(iss.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.removeUploads(gone)
	defer s.publishIssues(blocked...)
	s.hub.Broadcast("issue.deleted", iss.ProjectID, map[string]string{"id": iss.ID, "identifier": iss.Identifier})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListComments(w http.ResponseWriter, r *http.Request) {
	iss, err := s.store.GetIssue(r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	comments, err := s.store.ListComments(iss.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, comments)
}

func (s *Server) handleAddComment(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Body string `json:"body"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	cm, err := s.storeFor(r).AddComment(currentUser(r).ID, r.PathValue("ref"), body.Body)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("comment.created", s.issueProject(cm.IssueID), cm)
	writeJSON(w, http.StatusCreated, cm)
}

func (s *Server) handleUpdateComment(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Body string `json:"body"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	cm, err := s.store.UpdateComment(currentUser(r), r.PathValue("id"), body.Body)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("comment.updated", s.issueProject(cm.IssueID), cm)
	writeJSON(w, http.StatusOK, cm)
}

func (s *Server) handleDeleteComment(w http.ResponseWriter, r *http.Request) {
	cm, err := s.store.DeleteComment(currentUser(r), r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("comment.deleted", s.issueProject(cm.IssueID), map[string]string{"id": cm.ID, "issue_id": cm.IssueID})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListActivities(w http.ResponseWriter, r *http.Request) {
	iss, err := s.store.GetIssue(r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	acts, err := s.store.ListActivities(iss.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, acts)
}

// issueProject returns the project of an issue for scoping SSE events.
func (s *Server) issueProject(issueID string) string {
	iss, err := s.store.GetIssue(issueID)
	if err != nil {
		return hiddenProject
	}
	return iss.ProjectID
}

func (s *Server) handleLinkIssues(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Kind   string `json:"kind"`
		Target string `json:"target"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	a, b, err := s.storeFor(r).LinkIssues(currentUser(r).ID, r.PathValue("ref"), body.Kind, body.Target)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.publishIssues(a, b)
	iss, err := s.store.GetIssue(a)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, iss)
}

func (s *Server) handleUnlinkIssues(w http.ResponseWriter, r *http.Request) {
	a, b, err := s.storeFor(r).UnlinkIssues(currentUser(r).ID, r.PathValue("ref"), r.PathValue("target"))
	if err != nil {
		writeErr(w, err)
		return
	}
	s.publishIssues(a, b)
	iss, err := s.store.GetIssue(a)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, iss)
}

// publishIssues broadcasts the current state of each issue as issue.updated.
func (s *Server) publishIssues(ids ...string) {
	for _, id := range ids {
		if iss, err := s.store.GetIssue(id); err == nil {
			s.hub.Broadcast("issue.updated", iss.ProjectID, iss)
		}
	}
}

// publishBlocked refreshes the issues that issueID blocks.
func (s *Server) publishBlocked(issueID string) {
	ids, _ := s.store.BlockedIssueIDs(issueID)
	s.publishIssues(ids...)
}

// handleNextIssue answers with the next issue to start, or null.
func (s *Server) handleNextIssue(w http.ResponseWriter, r *http.Request) {
	iss, err := s.store.NextIssue(db.IssueFilter{
		ProjectRef: r.URL.Query().Get("project"),
		LabelID:    r.URL.Query().Get("label"),
		ProjectIDs: allowedProjects(r),
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, iss)
}

func (s *Server) handleClaimIssue(w http.ResponseWriter, r *http.Request) {
	iss, err := s.storeFor(r).ClaimIssue(currentUser(r).ID, r.PathValue("ref"))
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("issue.updated", iss.ProjectID, iss)
	writeJSON(w, http.StatusOK, iss)
}

// handleCheckItem checks (default) or unchecks one "- [ ]" item in the description.
func (s *Server) handleCheckItem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Item    string `json:"item"`
		Index   int    `json:"index"`
		Expect  string `json:"expect"` // with index: the text that item must have
		Checked *bool  `json:"checked"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	checked := body.Checked == nil || *body.Checked
	iss, err := s.storeFor(r).CheckItem(currentUser(r).ID, r.PathValue("ref"), body.Item, body.Index, body.Expect, checked)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.hub.Broadcast("issue.updated", iss.ProjectID, iss)
	writeJSON(w, http.StatusOK, iss)
}
