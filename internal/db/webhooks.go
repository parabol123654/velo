package db

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const maxWebhookURL = 2000

// checkWebhookURL trims raw and accepts an http or https URL with a host.
func checkWebhookURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || len(raw) > maxWebhookURL || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", fmt.Errorf("%w: the webhook URL must be an http or https URL with a host", ErrValidation)
	}
	return raw, nil
}

// webhookProject resolves a project key or ID; "" is every project (NULL).
func (s *Store) webhookProject(ref string) (any, error) {
	if strings.TrimSpace(ref) == "" {
		return nil, nil
	}
	p, err := s.ResolveProject(ref)
	if errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("%w: no project %q", ErrValidation, strings.TrimSpace(ref))
	}
	if err != nil {
		return nil, err
	}
	return p.ID, nil
}

const webhookSelect = `SELECT w.id, w.url, COALESCE(w.project_id, ''), COALESCE(p.key, ''), w.enabled,
	w.last_status, w.last_error, w.last_delivery_at, w.created_at
	FROM webhooks w LEFT JOIN projects p ON p.id = w.project_id`

func scanWebhook(row interface{ Scan(...any) error }) (*Webhook, error) {
	var w Webhook
	var last sql.NullTime
	if err := row.Scan(&w.ID, &w.URL, &w.ProjectID, &w.ProjectKey, &w.Enabled, &w.LastStatus, &w.LastError, &last, &w.CreatedAt); err != nil {
		return nil, err
	}
	if last.Valid {
		t := last.Time
		w.LastDeliveryAt = &t
	}
	return &w, nil
}

// ListWebhooks returns every webhook, oldest first, without secrets.
func (s *Store) ListWebhooks() ([]Webhook, error) {
	rows, err := s.db.Query(webhookSelect + ` ORDER BY w.created_at, w.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Webhook{}
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *w)
	}
	return out, rows.Err()
}

// GetWebhook returns one webhook without its secret.
func (s *Store) GetWebhook(id string) (*Webhook, error) {
	w, err := scanWebhook(s.db.QueryRow(webhookSelect+` WHERE w.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return w, err
}

// CreateWebhook adds an enabled webhook with a new secret, which the result
// carries; nothing else ever returns it to a client.
func (s *Store) CreateWebhook(in WebhookInput) (*Webhook, error) {
	if in.URL == nil {
		return nil, fmt.Errorf("%w: a webhook needs a URL", ErrValidation)
	}
	u, err := checkWebhookURL(*in.URL)
	if err != nil {
		return nil, err
	}
	var project any
	if in.Project != nil {
		if project, err = s.webhookProject(*in.Project); err != nil {
			return nil, err
		}
	}
	enabled := in.Enabled == nil || *in.Enabled
	id, secret := newID(), randomHex(32)
	if _, err := s.db.Exec(`INSERT INTO webhooks (id, url, secret, project_id, enabled, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, u, secret, project, enabled, nowUTC()); err != nil {
		return nil, err
	}
	w, err := s.GetWebhook(id)
	if err != nil {
		return nil, err
	}
	w.Secret = secret
	return w, nil
}

// UpdateWebhook changes the fields that are set; the secret stays.
func (s *Store) UpdateWebhook(id string, in WebhookInput) (*Webhook, error) {
	if _, err := s.GetWebhook(id); err != nil {
		return nil, err
	}
	var sets []string
	var args []any
	if in.URL != nil {
		u, err := checkWebhookURL(*in.URL)
		if err != nil {
			return nil, err
		}
		sets, args = append(sets, "url = ?"), append(args, u)
	}
	if in.Project != nil {
		project, err := s.webhookProject(*in.Project)
		if err != nil {
			return nil, err
		}
		sets, args = append(sets, "project_id = ?"), append(args, project)
	}
	if in.Enabled != nil {
		sets, args = append(sets, "enabled = ?"), append(args, *in.Enabled)
	}
	if len(sets) > 0 {
		if _, err := s.db.Exec(`UPDATE webhooks SET `+strings.Join(sets, ", ")+` WHERE id = ?`, append(args, id)...); err != nil {
			return nil, err
		}
	}
	return s.GetWebhook(id)
}

// DeleteWebhook removes a webhook.
func (s *Store) DeleteWebhook(id string) error {
	res, err := s.db.Exec(`DELETE FROM webhooks WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// WebhookTargets returns the enabled webhooks with their secrets.
func (s *Store) WebhookTargets() ([]WebhookTarget, error) {
	rows, err := s.db.Query(`SELECT id, url, secret, COALESCE(project_id, '') FROM webhooks WHERE enabled = 1 ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WebhookTarget
	for rows.Next() {
		var t WebhookTarget
		if err := rows.Scan(&t.ID, &t.URL, &t.Secret, &t.ProjectID); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// WebhookTarget returns one webhook with its secret, enabled or not (for a
// test delivery).
func (s *Store) WebhookTarget(id string) (*WebhookTarget, error) {
	var t WebhookTarget
	err := s.db.QueryRow(`SELECT id, url, secret, COALESCE(project_id, '') FROM webhooks WHERE id = ?`, id).
		Scan(&t.ID, &t.URL, &t.Secret, &t.ProjectID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &t, err
}

// RecordWebhookDelivery stores the outcome of the latest attempt. A webhook
// deleted meanwhile is ignored.
func (s *Store) RecordWebhookDelivery(id string, status int, errText string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE webhooks SET last_status = ?, last_error = ?, last_delivery_at = ? WHERE id = ?`,
		status, errText, at.UTC(), id)
	return err
}
