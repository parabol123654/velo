package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Notification tells a user that someone else commented on, changed the
// state of, or changed the assignee of an issue they watch or are assigned
// to (#7). Kind is "comment", "state" or "assigned".
type Notification struct {
	ID         string     `json:"id"`
	UserID     string     `json:"user_id"`
	IssueID    string     `json:"issue_id"`
	Identifier string     `json:"identifier"`
	Title      string     `json:"title"`
	ProjectID  string     `json:"project_id"`
	ProjectKey string     `json:"project_key"`
	ActorID    string     `json:"actor_id"`
	ActorName  string     `json:"actor_name"`
	Kind       string     `json:"kind"`
	CreatedAt  time.Time  `json:"created_at"`
	ReadAt     *time.Time `json:"read_at,omitempty"`
}

// NotificationList is a page of a user's inbox and their unread count.
type NotificationList struct {
	Notifications []Notification `json:"notifications"`
	UnreadCount   int            `json:"unread_count"`
}

// notificationRetention is how long a read notification is kept.
const notificationRetention = 90 * 24 * time.Hour

const notificationSelect = `
	SELECT n.id, n.user_id, n.issue_id, i.identifier, i.title, i.project_id, p.key,
	       n.actor_id, u.name, n.kind, n.created_at, n.read_at
	FROM notifications n
	JOIN issues i ON i.id = n.issue_id
	JOIN projects p ON p.id = i.project_id
	JOIN users u ON u.id = n.actor_id`

// watchTx makes userID watch the issue; watching twice is fine.
func watchTx(tx querier, issueID, userID string, now time.Time) error {
	if userID == "" {
		return nil
	}
	_, err := tx.Exec(`INSERT OR IGNORE INTO issue_watchers (issue_id, user_id, created_at) VALUES (?, ?, ?)`, issueID, userID, now)
	return err
}

// notifyTx records a notification of kind for the issue's watchers and its
// assignee, except the actor, disabled users and the GitHub bot (nobody
// reads its inbox), and returns their IDs.
func (s *Store) notifyTx(tx querier, issueID, actorID, kind string, now time.Time) ([]string, error) {
	if s.quiet {
		return nil, nil
	}
	rows, err := tx.Query(`
		SELECT id FROM users WHERE disabled_at IS NULL AND id != ? AND email != ? AND id IN (
			SELECT user_id FROM issue_watchers WHERE issue_id = ?
			UNION SELECT assignee_id FROM issues WHERE id = ? AND assignee_id IS NOT NULL
		) ORDER BY id`, actorID, gitBotEmail, issueID, issueID)
	if err != nil {
		return nil, err
	}
	var users []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		users = append(users, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var ids []string
	for _, u := range users {
		id := newID()
		if _, err := tx.Exec(
			`INSERT INTO notifications (id, user_id, issue_id, actor_id, kind, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			id, u, issueID, actorID, kind, now,
		); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// announce passes committed notifications to the hook. Best effort: they
// are in the inbox whether or not the live event goes out.
func (s *Store) announce(ids []string) {
	if s.notify == nil || len(ids) == 0 {
		return
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	ns, err := s.queryNotifications(notificationSelect+` WHERE n.id IN (`+marks(len(ids))+`) ORDER BY n.rowid`, args...)
	if err == nil && len(ns) > 0 {
		s.notify(ns)
	}
}

func marks(n int) string {
	if n == 0 {
		return "NULL"
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// inProjects narrows a query on issues aliased i to projectIDs (nil: all).
func inProjects(projectIDs []string) (string, []any) {
	if projectIDs == nil {
		return "", nil
	}
	args := make([]any, len(projectIDs))
	for i, id := range projectIDs {
		args[i] = id
	}
	return ` AND i.project_id IN (` + marks(len(projectIDs)) + `)`, args
}

func (s *Store) queryNotifications(query string, args ...any) ([]Notification, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Notification{}
	for rows.Next() {
		var n Notification
		var read sql.NullTime
		if err := rows.Scan(&n.ID, &n.UserID, &n.IssueID, &n.Identifier, &n.Title, &n.ProjectID, &n.ProjectKey,
			&n.ActorID, &n.ActorName, &n.Kind, &n.CreatedAt, &read); err != nil {
			return nil, err
		}
		if read.Valid {
			n.ReadAt = &read.Time
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// ListNotifications returns a user's notifications, newest first, and how
// many are unread. limit defaults to 50 and is at most 200; projectIDs
// limits both to those projects (nil: all).
func (s *Store) ListNotifications(userID string, unreadOnly bool, limit int, projectIDs []string) ([]Notification, int, error) {
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	scope, args := inProjects(projectIDs)
	q := notificationSelect + ` WHERE n.user_id = ?` + scope
	if unreadOnly {
		q += ` AND n.read_at IS NULL`
	}
	q += ` ORDER BY n.created_at DESC, n.rowid DESC LIMIT ?`
	ns, err := s.queryNotifications(q, append(append([]any{userID}, args...), limit)...)
	if err != nil {
		return nil, 0, err
	}
	unread, err := s.unreadNotifications(userID, projectIDs)
	return ns, unread, err
}

func (s *Store) unreadNotifications(userID string, projectIDs []string) (int, error) {
	scope, args := inProjects(projectIDs)
	var n int
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM notifications n JOIN issues i ON i.id = n.issue_id
		WHERE n.user_id = ? AND n.read_at IS NULL`+scope, append([]any{userID}, args...)...).Scan(&n)
	return n, err
}

// MarkNotificationsRead marks the user's notifications with the given IDs,
// or all of them, read, within projectIDs (nil: all), and returns how many
// are still unread there. IDs of other users' notifications are ignored.
func (s *Store) MarkNotificationsRead(userID string, ids []string, all bool, projectIDs []string) (int, error) {
	if !all && len(ids) == 0 {
		return 0, fmt.Errorf("%w: give ids or all", ErrValidation)
	}
	if len(ids) > 1000 {
		return 0, fmt.Errorf("%w: at most 1000 ids at a time", ErrValidation)
	}
	scope, args := inProjects(projectIDs)
	q := `UPDATE notifications SET read_at = ? WHERE user_id = ? AND read_at IS NULL
		AND issue_id IN (SELECT i.id FROM issues i WHERE 1 = 1` + scope + `)`
	args = append([]any{nowUTC(), userID}, args...)
	if !all {
		q += ` AND id IN (` + marks(len(ids)) + `)`
		for _, id := range ids {
			args = append(args, id)
		}
	}
	if _, err := s.db.Exec(q, args...); err != nil {
		return 0, err
	}
	return s.unreadNotifications(userID, projectIDs)
}

// DeleteOldNotifications deletes read notifications older than 90 days.
func (s *Store) DeleteOldNotifications() (int64, error) {
	res, err := s.db.Exec(`DELETE FROM notifications WHERE read_at IS NOT NULL AND created_at < ?`,
		nowUTC().Add(-notificationRetention))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// WatchIssue makes the user watch the issue (an ID or identifier).
func (s *Store) WatchIssue(userID, ref string) error {
	iss, err := s.GetIssue(ref)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT OR IGNORE INTO issue_watchers (issue_id, user_id, created_at) VALUES (?, ?, ?)`, iss.ID, userID, nowUTC())
	if err != nil && strings.Contains(strings.ToUpper(err.Error()), "FOREIGN KEY") {
		return ErrNotFound // deleted meanwhile
	}
	return err
}

// UnwatchIssue stops the user watching the issue. Its assignee still hears
// of changes.
func (s *Store) UnwatchIssue(userID, ref string) error {
	iss, err := s.GetIssue(ref)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM issue_watchers WHERE issue_id = ? AND user_id = ?`, iss.ID, userID)
	return err
}

// IsWatching reports whether the user watches the issue (by ID).
func (s *Store) IsWatching(userID, issueID string) (bool, error) {
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM issue_watchers WHERE issue_id = ? AND user_id = ?`, issueID, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
