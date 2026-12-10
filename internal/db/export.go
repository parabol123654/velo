package db

import (
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (s *Store) ExportProjectJSON(projectRef string) (*ExportBundle, error) {
	proj, err := s.GetProject(projectRef)
	if err != nil {
		return nil, err
	}
	states, err := s.ListWorkflowStates(proj.ID)
	if err != nil {
		return nil, err
	}
	labels, err := s.ListLabels(proj.ID)
	if err != nil {
		return nil, err
	}
	cycles, err := s.ListCycles(proj.ID)
	if err != nil {
		return nil, err
	}
	issues, err := s.ListIssues(IssueFilter{ProjectRef: proj.ID})
	if err != nil {
		return nil, err
	}

	links, err := s.projectLinks(proj.ID)
	if err != nil {
		return nil, err
	}

	emails := map[string]string{} // user ID -> email, for assignees
	rows, err := s.db.Query(`SELECT id, email FROM users`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, email string
		if err := rows.Scan(&id, &email); err != nil {
			rows.Close()
			return nil, err
		}
		emails[id] = email
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	expIssues := make([]ExportIssue, 0, len(issues))
	for _, it := range issues {
		lbNames := make([]string, 0, len(it.Labels))
		for _, l := range it.Labels {
			lbNames = append(lbNames, l.Name)
		}
		comments, err := s.ListComments(it.ID)
		if err != nil {
			return nil, err
		}
		ei := ExportIssue{
			Identifier:  it.Identifier,
			Number:      it.Number,
			ParentIdent: it.ParentIdentifier,
			Title:       it.Title,
			Description: it.Description,
			StateName:   it.StateName,
			StateCat:    it.StateCategory,
			Priority:    it.Priority,
			CycleName:   it.CycleName,
			StartDate:   it.StartDate,
			DueDate:     it.DueDate,
			Assignee:    emails[it.AssigneeID],
			Labels:      lbNames,
			CreatedAt:   it.CreatedAt,
		}
		for _, c := range comments {
			ei.Comments = append(ei.Comments, ExportComment{
				Author:    c.AuthorName,
				Body:      c.Body,
				CreatedAt: c.CreatedAt,
				UpdatedAt: c.UpdatedAt,
			})
		}
		expIssues = append(expIssues, ei)
	}

	return &ExportBundle{
		Version:    1,
		ExportedAt: nowUTC(),
		Project:    *proj,
		States:     states,
		Labels:     labels,
		Cycles:     cycles,
		Issues:     expIssues,
		Links:      links,
	}, nil
}

func (s *Store) ExportProjectMarkdown(projectRef string) (string, error) {
	b, err := s.ExportProjectJSON(projectRef)
	if err != nil {
		return "", err
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s (%s)\n\n", b.Project.Name, b.Project.Key)
	if b.Project.Description != "" {
		fmt.Fprintf(&sb, "%s\n\n", b.Project.Description)
	}
	for _, st := range b.States {
		fmt.Fprintf(&sb, "## %s\n\n", st.Name)
		count := 0
		for _, it := range b.Issues {
			if !strings.EqualFold(it.StateName, st.Name) {
				continue
			}
			count++
			box := "[ ]"
			if st.Category == "completed" {
				box = "[x]"
			}
			fmt.Fprintf(&sb, "- %s **%s**: %s *(Priority: %s)*\n", box, it.Identifier, it.Title, priorityLabel(it.Priority))
			if strings.TrimSpace(it.Description) != "" {
				for _, line := range strings.Split(strings.TrimSpace(it.Description), "\n") {
					fmt.Fprintf(&sb, "  > %s\n", line)
				}
			}
		}
		if count == 0 {
			sb.WriteString("_No issues_\n")
		}
		sb.WriteString("\n")
	}
	return sb.String(), nil
}

// maxIssueNumber bounds the issue numbers an import may bring, so the
// project's counter can never overflow and browsers read numbers exactly.
const maxIssueNumber = 1_000_000_000

func (s *Store) ImportProjectJSON(actorID string, b *ExportBundle) (*Project, error) {
	res, err := s.ImportProjectBundle(actorID, b)
	if err != nil {
		return nil, err
	}
	return &res.Project, nil
}

// testHookImportBundle, when set (by tests), runs part way through an import.
var testHookImportBundle func()

// ImportProjectBundle creates a project from a JSON bundle. An issue whose
// assignee email belongs to no enabled user is left unassigned and listed in
// the result.
func (s *Store) ImportProjectBundle(actorID string, b *ExportBundle) (*ImportedProject, error) {
	if b == nil || b.Project.Key == "" || b.Project.Name == "" {
		return nil, fmt.Errorf("%w: invalid export bundle", ErrValidation)
	}
	s = s.quietly() // copying history is not news
	// Comments by someone other than the importing user get a first line
	// naming their author; read the name before anything is created.
	var actorName string
	if err := s.db.QueryRow(`SELECT name FROM users WHERE id = ?`, actorID).Scan(&actorName); err != nil {
		return nil, err
	}
	if b.Project.IssueSeq > maxIssueNumber {
		return nil, fmt.Errorf("%w: the project's issue_seq %d is more than %d", ErrValidation, b.Project.IssueSeq, maxIssueNumber)
	}
	// Refuse what CreateIssue and AddComment would refuse, naming the issue.
	idents := map[string]bool{}
	for _, ei := range b.Issues {
		idents[ei.Identifier] = true
	}
	for _, ei := range b.Issues {
		if p := ei.ParentIdent; p != "" && (p == ei.Identifier || !idents[p]) {
			return nil, fmt.Errorf("%w: issue %s has parent %q, which is not another issue of the bundle", ErrValidation, ei.Identifier, p)
		}
		for i, cm := range ei.Comments {
			if strings.TrimSpace(cm.Body) == "" {
				return nil, fmt.Errorf("%w: a comment on %s has no text", ErrValidation, ei.Identifier)
			}
			for _, f := range []struct {
				name string
				at   time.Time
			}{{"created_at", cm.CreatedAt}, {"updated_at", cm.UpdatedAt}} {
				if !f.at.IsZero() && !storableTime(f.at) {
					return nil, fmt.Errorf("%w: comment %d on %s has %s outside the years 0 to 9999 in UTC", ErrValidation, i+1, ei.Identifier, f.name)
				}
			}
		}
		if !ei.CreatedAt.IsZero() && !storableTime(ei.CreatedAt) {
			return nil, fmt.Errorf("%w: issue %s has created_at outside the years 0 to 9999 in UTC", ErrValidation, ei.Identifier)
		}
		if strings.TrimSpace(ei.Title) == "" {
			return nil, fmt.Errorf("%w: issue %s has no title", ErrValidation, ei.Identifier)
		}
		if ei.Priority < 0 || ei.Priority > 4 {
			return nil, fmt.Errorf("%w: issue %s has priority %d; it must be between 0 and 4", ErrValidation, ei.Identifier, ei.Priority)
		}
		if ei.Number > maxIssueNumber {
			return nil, fmt.Errorf("%w: issue %s has number %d; it must be at most %d", ErrValidation, ei.Identifier, ei.Number, maxIssueNumber)
		}
		if err := checkDates(ei.StartDate, ei.DueDate); err != nil {
			return nil, fmt.Errorf("issue %s: %w", ei.Identifier, err)
		}
	}
	// Check labels and states before creating anything, with errors that
	// name the issue: CreateIssue refuses unknown ones. Names match with
	// foldKey, so "LỖI" finds "lỗi"; CreateIssue's state match is SQLite
	// NOCASE, which folds ASCII only, so issues get label and state IDs below.
	//
	// A bundle with a labels list (even an empty one, as export writes for a
	// project without labels) gives the project exactly those labels; of two
	// with the same name, the first counts. A bundle without one keeps the
	// default labels.
	var bundleLabels []Label
	known := map[string]bool{}
	for _, l := range b.Labels {
		if foldKey(l.Name) == "" {
			return nil, fmt.Errorf("%w: the bundle has a label with no name", ErrValidation)
		}
		if !known[foldKey(l.Name)] {
			known[foldKey(l.Name)] = true
			bundleLabels = append(bundleLabels, l)
		}
	}
	if b.Labels == nil {
		for _, l := range defaultLabels {
			known[foldKey(l.name)] = true
		}
	}
	var missing []string
	for _, ei := range b.Issues {
		for _, name := range ei.Labels {
			if !known[foldKey(name)] {
				missing = append(missing, ei.Identifier+": "+strconv.Quote(name))
			}
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: issues use labels the bundle does not define: %s", ErrValidation, strings.Join(missing, ", "))
	}
	// A bundle with states gives the project exactly those, in place of the
	// defaults; of two with the same name, the first counts. A bundle
	// without states (hand-written, or from before states were exported)
	// keeps the defaults.
	var bundleStates []WorkflowState
	stateKnown := map[string]bool{}
	for _, st := range b.States {
		name := strings.TrimSpace(st.Name)
		switch {
		case name == "":
			return nil, fmt.Errorf("%w: the bundle has a state with no name", ErrValidation)
		case !validStateCategories[st.Category]:
			return nil, fmt.Errorf("%w: state %q has an unknown category %q", ErrValidation, name, st.Category)
		case !stateKnown[foldKey(name)]:
			stateKnown[foldKey(name)] = true
			bundleStates = append(bundleStates, st)
		}
	}
	if len(bundleStates) == 0 {
		for _, st := range defaultStates {
			stateKnown[foldKey(st.name)] = true
		}
	}
	for _, ei := range b.Issues {
		if name := strings.TrimSpace(ei.StateName); name != "" && !stateKnown[foldKey(name)] {
			missing = append(missing, ei.Identifier+": "+strconv.Quote(ei.StateName))
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: issues use states the bundle does not define: %s", ErrValidation, strings.Join(missing, ", "))
	}
	// Cycles: refuse what CreateCycle would refuse, and issues naming a
	// cycle the bundle does not define.
	cycleKnown := map[string]bool{}
	for _, c := range b.Cycles {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			return nil, fmt.Errorf("%w: the bundle has a cycle with no name", ErrValidation)
		}
		if c.Status != "" && !validCycleStatuses[c.Status] {
			return nil, fmt.Errorf("%w: cycle %q has an unknown status %q", ErrValidation, name, c.Status)
		}
		cycleKnown[foldKey(name)] = true
	}
	for _, ei := range b.Issues {
		if name := strings.TrimSpace(ei.CycleName); name != "" && !cycleKnown[foldKey(name)] {
			missing = append(missing, ei.Identifier+": "+strconv.Quote(ei.CycleName))
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%w: issues use cycles the bundle does not define: %s", ErrValidation, strings.Join(missing, ", "))
	}
	inBundle := map[string]bool{}
	for _, ei := range b.Issues {
		inBundle[ei.Identifier] = true
	}
	// Refuse here what LinkIssues would refuse later, after the project exists.
	pairs := map[[3]string]bool{}   // "kind a b" with a < b: one link per kind and pair
	blocks := map[string][]string{} // source -> targets of blocks links
	for _, l := range b.Links {
		bad := func(why string) error {
			return fmt.Errorf("%w: link %s %s %s %s", ErrValidation, l.Source, l.Kind, l.Target, why)
		}
		k, ok := linkKinds[strings.ToLower(strings.TrimSpace(l.Kind))]
		switch {
		case !ok:
			return nil, bad("has an unknown kind")
		case !inBundle[l.Source] || !inBundle[l.Target]:
			return nil, bad("names an issue the bundle does not contain")
		case l.Source == l.Target:
			return nil, bad("links an issue to itself")
		}
		src, dst := l.Source, l.Target
		if k.swap {
			src, dst = dst, src
		}
		a, z := min(src, dst), max(src, dst)
		if pairs[[3]string{k.stored, a, z}] {
			return nil, bad("repeats another link")
		}
		pairs[[3]string{k.stored, a, z}] = true
		if k.stored == "blocks" {
			blocks[src] = append(blocks[src], dst)
		}
	}
	if loop := blocksLoop(blocks); loop != nil {
		return nil, fmt.Errorf("%w: links form a blocking loop: %s", ErrValidation, strings.Join(loop, " → "))
	}
	// Issues keep their numbers (KEY-N) when every issue has a distinct
	// positive one, as every export has, so "DEV-n" written in text still
	// points at the same issue; gaps from deleted issues stay gaps. They are
	// created in bundle (board) order, so the board keeps its order.
	keepNumbers, maxNumber := true, 0
	seen := map[int]bool{}
	for _, ei := range b.Issues {
		if ei.Number <= 0 || seen[ei.Number] {
			keepNumbers = false
			break
		}
		seen[ei.Number] = true
		maxNumber = max(maxNumber, ei.Number)
	}

	startSeq := 0
	if keepNumbers {
		startSeq = max(maxNumber, b.Project.IssueSeq)
	}
	// One transaction: nobody sees the project before it is complete, and a
	// failure or a crash leaves nothing, so the key stays free.
	var out *ImportedProject
	err := s.inTx(func(s *Store) error {
		proj, err := s.createProject(b.Project.Key, b.Project.Name, b.Project.Description, startSeq)
		if err != nil {
			return err
		}

		stateByName := map[string]string{} // foldKey(name) -> state ID
		if len(bundleStates) == 0 {
			states, err := s.ListWorkflowStates(proj.ID)
			if err != nil {
				return err
			}
			for _, st := range states {
				stateByName[foldKey(st.Name)] = st.ID
			}
		} else {
			// Swap the defaults for the bundle's states in one transaction, so
			// the project never has no states. Colors and positions default as
			// in CreateWorkflowState.
			tx, err := s.db.Begin()
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if _, err := tx.Exec(`DELETE FROM workflow_states WHERE project_id = ?`, proj.ID); err != nil {
				return err
			}
			last := 0.0
			for _, st := range bundleStates {
				color, pos := st.Color, st.Position
				if color == "" {
					color = "#64748b"
				}
				if pos <= 0 {
					pos = last + 1000
				}
				last = max(last, pos)
				id := newID()
				if _, err := tx.Exec(
					`INSERT INTO workflow_states (id, project_id, name, category, color, position) VALUES (?, ?, ?, ?, ?, ?)`,
					id, proj.ID, strings.TrimSpace(st.Name), st.Category, color, pos,
				); err != nil {
					return err
				}
				stateByName[foldKey(st.Name)] = id
			}
			if err := tx.Commit(); err != nil {
				return err
			}
		}
		labelByName := map[string]string{} // foldKey(name) -> label ID
		if b.Labels == nil {
			labels, err := s.ListLabels(proj.ID)
			if err != nil {
				return err
			}
			for _, l := range labels {
				labelByName[foldKey(l.Name)] = l.ID
			}
		} else {
			// Swap the default labels for the bundle's in one transaction, as
			// for states. Colors default as in CreateLabel.
			tx, err := s.db.Begin()
			if err != nil {
				return err
			}
			defer tx.Rollback()
			if _, err := tx.Exec(`DELETE FROM labels WHERE project_id = ?`, proj.ID); err != nil {
				return err
			}
			for _, l := range bundleLabels {
				color := l.Color
				if color == "" {
					color = defaultLabelColor
				}
				id := newID()
				if _, err := tx.Exec(`INSERT INTO labels (id, project_id, name, color) VALUES (?, ?, ?, ?)`,
					id, proj.ID, strings.TrimSpace(l.Name), color); err != nil {
					return err
				}
				labelByName[foldKey(l.Name)] = id
			}
			if err := tx.Commit(); err != nil {
				return err
			}
		}
		cycleByName := map[string]string{} // foldKey(name) -> cycle ID
		for _, c := range b.Cycles {
			if _, ok := cycleByName[foldKey(c.Name)]; ok {
				continue // an export from before names were unique: one cycle, as issues already treat them
			}
			created, err := s.CreateCycle(proj.ID, c.Name, c.Description, c.StartDate, c.EndDate, c.Status)
			if err != nil {
				return err
			}
			cycleByName[foldKey(created.Name)] = created.ID
		}

		identMap := map[string]string{} // old identifier -> new identifier
		var unassigned []string         // "NEW-2: email" of issues left unassigned
		for _, ei := range b.Issues {
			var labelIDs []string
			for _, name := range ei.Labels {
				if id := labelByName[foldKey(name)]; !slices.Contains(labelIDs, id) {
					labelIDs = append(labelIDs, id)
				}
			}
			var assigneeID string
			// Stored emails are lower-cased with strings.ToLower; COLLATE NOCASE
			// folds only ASCII, so lower-case here too.
			email := strings.TrimSpace(ei.Assignee)
			if email != "" {
				err := s.db.QueryRow(`SELECT id FROM users WHERE email = ? COLLATE NOCASE AND disabled_at IS NULL`, strings.ToLower(email)).Scan(&assigneeID)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
			}
			in := CreateIssueInput{
				ProjectRef:  proj.ID,
				Title:       ei.Title,
				Description: ei.Description,
				StateID:     stateByName[foldKey(ei.StateName)],
				Priority:    ei.Priority,
				AssigneeID:  assigneeID,
				CycleID:     cycleByName[foldKey(ei.CycleName)],
				StartDate:   ei.StartDate,
				DueDate:     ei.DueDate,
				LabelIDs:    labelIDs,
			}
			if keepNumbers {
				in.number = ei.Number
			}
			iss, err := s.CreateIssue(actorID, in)
			if err != nil {
				return err
			}
			if email != "" && assigneeID == "" {
				unassigned = append(unassigned, iss.Identifier+": "+email)
			}
			identMap[ei.Identifier] = iss.Identifier
			if !ei.CreatedAt.IsZero() {
				if _, err := s.db.Exec(`UPDATE issues SET created_at = ? WHERE id = ?`, ei.CreatedAt.UTC(), iss.ID); err != nil {
					return fmt.Errorf("issue %s: %w", ei.Identifier, err)
				}
			}
			for _, cm := range ei.Comments {
				body := cm.Body
				// A first line names the author, as the batch importer writes,
				// unless the importing user wrote it, so a round trip keeps the
				// text. A line already in the body is never trusted (anyone can
				// type one), so a copy imported again by someone else gets one
				// more line, naming who posted it there. Names are not unique, so
				// a namesake's comment gets no line.
				if a := strings.TrimSpace(cm.Author); a != actorName {
					if line := authorLine(a, cm.CreatedAt); line != "" {
						body = line + "\n\n" + strings.TrimSpace(body)
					}
				}
				c, err := s.AddComment(actorID, iss.ID, body)
				if err != nil {
					return fmt.Errorf("comment on %s: %w", ei.Identifier, err)
				}
				// Keep the exported dates; updated_at equals created_at unless
				// the comment was edited. A bundle without dates keeps the
				// import time.
				if !cm.CreatedAt.IsZero() {
					created := cm.CreatedAt.UTC()
					updated := created
					if !cm.UpdatedAt.IsZero() && cm.UpdatedAt.After(cm.CreatedAt) {
						updated = cm.UpdatedAt.UTC()
					}
					if _, err := s.db.Exec(`UPDATE comments SET created_at = ?, updated_at = ? WHERE id = ?`, created, updated, c.ID); err != nil {
						return fmt.Errorf("comment on %s: %w", ei.Identifier, err)
					}
				}
			}
		}

		if testHookImportBundle != nil {
			testHookImportBundle()
		}
		// Second pass to restore parent-child links regardless of ordering
		for _, ei := range b.Issues {
			if ei.ParentIdent != "" {
				newChild := identMap[ei.Identifier]
				newParent := identMap[ei.ParentIdent]
				if newChild != "" && newParent != "" {
					if _, err := s.UpdateIssue(actorID, newChild, UpdateIssueInput{ParentID: &newParent}); err != nil {
						return fmt.Errorf("parent of %s: %w", ei.Identifier, err)
					}
				}
			}
		}

		// Links last, once every issue exists.
		for _, l := range b.Links {
			if _, _, err := s.LinkIssues(actorID, identMap[l.Source], l.Kind, identMap[l.Target]); err != nil {
				return fmt.Errorf("link %s %s %s: %w", l.Source, l.Kind, l.Target, err)
			}
		}
		p, err := s.GetProject(proj.ID)
		if err != nil {
			return err
		}
		out = &ImportedProject{Project: *p, Unassigned: unassigned}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// foldKey is a name for comparing ignoring case, Unicode included: upper
// then lower case, so "ΤΈΛΟΣ" and "Τέλος" (final sigma) match, as do "LỖI"
// and "lỗi".
func foldKey(s string) string { return strings.ToLower(strings.ToUpper(strings.TrimSpace(s))) }

// projectLinks lists a project's links in stored form, by identifier.
func (s *Store) projectLinks(projectID string) ([]ExportLink, error) {
	rows, err := s.db.Query(`
		SELECT src.identifier, l.kind, dst.identifier
		FROM issue_links l
		JOIN issues src ON src.id = l.source_id
		JOIN issues dst ON dst.id = l.target_id
		WHERE src.project_id = ?
		ORDER BY src.number, dst.number, l.kind`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ExportLink
	for rows.Next() {
		var l ExportLink
		if err := rows.Scan(&l.Source, &l.Kind, &l.Target); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// blocksLoop returns one loop in a blocks graph, first issue repeated at the
// end, or nil when there is none.
func blocksLoop(edges map[string][]string) []string {
	const visiting, done = 1, 2
	state := map[string]int{}
	var path []string
	var walk func(n string) []string
	walk = func(n string) []string {
		state[n] = visiting
		path = append(path, n)
		for _, m := range edges[n] {
			if state[m] == visiting {
				i := slices.Index(path, m)
				return append(slices.Clone(path[i:]), m)
			}
			if state[m] == 0 {
				if loop := walk(m); loop != nil {
					return loop
				}
			}
		}
		path = path[:len(path)-1]
		state[n] = done
		return nil
	}
	starts := slices.Sorted(maps.Keys(edges))
	for _, n := range starts {
		if state[n] == 0 {
			if loop := walk(n); loop != nil {
				return loop
			}
		}
	}
	return nil
}
