package db

import "time"

type User struct {
	ID           string     `json:"id"`
	Email        string     `json:"email"`
	Name         string     `json:"name"`
	Role         string     `json:"role"` // "admin" | "member"
	PasswordHash string     `json:"-"`
	DisabledAt   *time.Time `json:"disabled_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
}

type APIToken struct {
	ID          string     `json:"id"`
	UserID      string     `json:"user_id"`
	Name        string     `json:"name"`
	TokenPrefix string     `json:"token_prefix"`
	Access      string     `json:"access"`       // "read" or "write"
	ProjectIDs  []string   `json:"project_ids"`  // empty: every project
	ProjectKeys []string   `json:"project_keys"` // for display; "(deleted)" for removed projects
	CreatedAt   time.Time  `json:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at,omitempty"`
}

// AllowsProject reports whether the token may touch the project.
func (t *APIToken) AllowsProject(projectID string) bool {
	if len(t.ProjectIDs) == 0 {
		return true
	}
	for _, id := range t.ProjectIDs {
		if id == projectID {
			return true
		}
	}
	return false
}

// Restricted reports whether the token is limited to some projects.
func (t *APIToken) Restricted() bool { return len(t.ProjectIDs) > 0 }

// TokenScope limits what an API token can do. The zero value is full access.
type TokenScope struct {
	Access   string   `json:"access"`   // "read" or "write" (default)
	Projects []string `json:"projects"` // project keys or IDs; empty means all
}

type Invite struct {
	ID        string    `json:"id"`
	Code      string    `json:"code"`
	Role      string    `json:"role"`
	CreatedBy string    `json:"created_by"`
	UsedBy    *string   `json:"used_by,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

type Project struct {
	ID             string    `json:"id"`
	Key            string    `json:"key"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	IssueSeq       int       `json:"issue_seq"`
	IssueCount     int       `json:"issue_count"`
	OpenIssueCount int       `json:"open_issue_count"`
	CreatedAt      time.Time `json:"created_at"`
}

type WorkflowState struct {
	ID        string  `json:"id"`
	ProjectID string  `json:"project_id"`
	Name      string  `json:"name"`
	Category  string  `json:"category"` // backlog | unstarted | started | completed | canceled
	Color     string  `json:"color"`
	Position  float64 `json:"position"`
}

type Cycle struct {
	ID             string    `json:"id"`
	ProjectID      string    `json:"project_id"`
	Name           string    `json:"name"`
	Description    string    `json:"description"`
	StartDate      string    `json:"start_date"`
	EndDate        string    `json:"end_date"`
	Status         string    `json:"status"` // upcoming | active | completed
	IssueCount     int       `json:"issue_count"`
	CompletedCount int       `json:"completed_count"`
	CreatedAt      time.Time `json:"created_at"`
}

type Label struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
	Color     string `json:"color"`
}

type IssueSummary struct {
	ID            string `json:"id"`
	Identifier    string `json:"identifier"`
	Title         string `json:"title"`
	StateID       string `json:"state_id"`
	StateName     string `json:"state_name"`
	StateCategory string `json:"state_category"`
	StateColor    string `json:"state_color"`
	Priority      int    `json:"priority"`
	AssigneeID    string `json:"assignee_id,omitempty"`
	AssigneeName  string `json:"assignee_name,omitempty"`
}

type Issue struct {
	ID                string         `json:"id"`
	ProjectID         string         `json:"project_id"`
	ProjectKey        string         `json:"project_key"`
	Number            int            `json:"number"`
	Identifier        string         `json:"identifier"`
	ParentID          string         `json:"parent_id,omitempty"`
	ParentIdentifier  string         `json:"parent_identifier,omitempty"`
	Title             string         `json:"title"`
	Description       string         `json:"description"`
	StateID           string         `json:"state_id"`
	StateName         string         `json:"state_name"`
	StateCategory     string         `json:"state_category"`
	StateColor        string         `json:"state_color"`
	Priority          int            `json:"priority"` // 0=none, 1=low, 2=medium, 3=high, 4=urgent
	AssigneeID        string         `json:"assignee_id,omitempty"`
	AssigneeName      string         `json:"assignee_name,omitempty"`
	CreatorID         string         `json:"creator_id"`
	CreatorName       string         `json:"creator_name"`
	CycleID           string         `json:"cycle_id,omitempty"`
	CycleName         string         `json:"cycle_name,omitempty"`
	StartDate         string         `json:"start_date,omitempty"` // YYYY-MM-DD, "" for none
	DueDate           string         `json:"due_date,omitempty"`   // YYYY-MM-DD, "" for none
	Position          float64        `json:"position"`
	Labels            []Label        `json:"labels"`
	SubIssueCount     int            `json:"sub_issue_count"`
	SubIssueDoneCount int            `json:"sub_issue_done_count"`
	SubIssues         []IssueSummary `json:"sub_issues,omitempty"`
	CommentCount      int            `json:"comment_count"`
	BlockedByCount    int            `json:"blocked_by_count"` // unfinished issues blocking this one
	Links             []IssueLink    `json:"links,omitempty"`  // only on single-issue reads
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
}

type Comment struct {
	ID         string    `json:"id"`
	IssueID    string    `json:"issue_id"`
	AuthorID   string    `json:"author_id"`
	AuthorName string    `json:"author_name"`
	Body       string    `json:"body"`
	Via        string    `json:"via,omitempty"` // API token name when made through one
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type Activity struct {
	ID        string    `json:"id"`
	IssueID   string    `json:"issue_id"`
	ActorID   string    `json:"actor_id"`
	ActorName string    `json:"actor_name"`
	Action    string    `json:"action"`
	Field     string    `json:"field,omitempty"`
	OldValue  string    `json:"old_value,omitempty"`
	NewValue  string    `json:"new_value,omitempty"`
	Via       string    `json:"via,omitempty"` // API token name when made through one
	CreatedAt time.Time `json:"created_at"`
}

type Attachment struct {
	ID          string    `json:"id"`
	IssueID     string    `json:"issue_id,omitempty"`
	UploaderID  string    `json:"uploader_id"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	Size        int64     `json:"size"`
	StorageName string    `json:"-"`
	URL         string    `json:"url"`
	CreatedAt   time.Time `json:"created_at"`
}

type CreateIssueInput struct {
	ProjectRef  string   `json:"project_ref"`
	ParentRef   string   `json:"parent_ref,omitempty"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	StateID     string   `json:"state_id,omitempty"`
	Priority    int      `json:"priority"`
	AssigneeID  string   `json:"assignee_id,omitempty"`
	CycleID     string   `json:"cycle_id,omitempty"`
	StartDate   string   `json:"start_date,omitempty"` // YYYY-MM-DD, no later than DueDate
	DueDate     string   `json:"due_date,omitempty"`   // YYYY-MM-DD
	LabelIDs    []string `json:"label_ids,omitempty"`

	// number, when set, is the issue's number instead of the next one. Only
	// JSON import sets it (it is not decoded from requests), after raising
	// the project's counter past every number it will use.
	number int
}

// SavedFilter is a named issue query (ParseIssueQuery syntax) of one user.
type SavedFilter struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Query     string    `json:"query"`
	Position  float64   `json:"position"`
	CreatedAt time.Time `json:"created_at"`
}

// Webhook is an outgoing webhook (#8). Secret is only set by CreateWebhook.
type Webhook struct {
	ID             string     `json:"id"`
	URL            string     `json:"url"`
	ProjectID      string     `json:"project_id"`
	ProjectKey     string     `json:"project_key"`
	Enabled        bool       `json:"enabled"`
	LastStatus     int        `json:"last_status"`
	LastError      string     `json:"last_error"`
	LastDeliveryAt *time.Time `json:"last_delivery_at"`
	CreatedAt      time.Time  `json:"created_at"`
	Secret         string     `json:"secret,omitempty"`
}

// WebhookInput changes only the fields that are set. Project is a project
// key or ID; "" means every project.
type WebhookInput struct {
	URL     *string `json:"url,omitempty"`
	Project *string `json:"project,omitempty"`
	Enabled *bool   `json:"enabled,omitempty"`
}

// WebhookTarget is what a delivery needs.
type WebhookTarget struct {
	ID        string
	URL       string
	Secret    string
	ProjectID string
}

// SavedFilterInput changes only the fields that are set.
type SavedFilterInput struct {
	Name     *string  `json:"name,omitempty"`
	Query    *string  `json:"query,omitempty"`
	Position *float64 `json:"position,omitempty"`
}

// UpdateCycleInput changes only the fields that are set.
type UpdateCycleInput struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	StartDate   *string `json:"start_date,omitempty"`
	EndDate     *string `json:"end_date,omitempty"`
	Status      *string `json:"status,omitempty"`
}

type UpdateIssueInput struct {
	Title       *string   `json:"title,omitempty"`
	Description *string   `json:"description,omitempty"`
	StateID     *string   `json:"state_id,omitempty"`
	Priority    *int      `json:"priority,omitempty"`
	AssigneeID  *string   `json:"assignee_id,omitempty"`
	CycleID     *string   `json:"cycle_id,omitempty"`
	StartDate   *string   `json:"start_date,omitempty"` // YYYY-MM-DD, "" clears it
	DueDate     *string   `json:"due_date,omitempty"`   // YYYY-MM-DD, "" clears it
	ParentID    *string   `json:"parent_id,omitempty"`
	Position    *float64  `json:"position,omitempty"`
	LabelIDs    *[]string `json:"label_ids,omitempty"`
}

type IssueFilter struct {
	ProjectRef    string
	ProjectIDs    []string // if set, only these projects (API token restriction)
	StateID       string
	StateCategory string
	CycleID       string // ID or name, or "none" for issues without a cycle
	AssigneeID    string // ID or email, or "none"; the HTTP layer maps "me" to the caller
	Priority      *int
	PriorityOp    string // how Priority compares: "=" (also ""), ">", ">=", "<", "<="
	ParentID      string // "root" for top-level only, "any" for sub-issues only, ID or identifier, or "" for all
	Status        string // "open" (not completed or canceled), "closed", or "" for all
	Unblocked     bool   // only issues with no unfinished blockers
	Overdue       bool   // only issues due before today that are not completed or canceled
	Due           string // "any" for issues with a due date, "none" for those without, "" for all
	Blocked       bool   // only issues with an unfinished blocker
	LabelID       string
	Labels        []string // issues must have every one of these (ID or name)
	Query         string   // free text for FTS
	Limit         int
	NoDescription bool // leave descriptions out (empty), for lists that do not show them
}

type ExportIssue struct {
	Identifier  string          `json:"identifier"`
	Number      int             `json:"number"`
	ParentIdent string          `json:"parent_identifier,omitempty"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	StateName   string          `json:"state_name"`
	StateCat    string          `json:"state_category"`
	Priority    int             `json:"priority"`
	CycleName   string          `json:"cycle_name,omitempty"`
	StartDate   string          `json:"start_date,omitempty"`
	DueDate     string          `json:"due_date,omitempty"`
	Assignee    string          `json:"assignee,omitempty"` // email of the assignee
	Labels      []string        `json:"labels,omitempty"`
	Comments    []ExportComment `json:"comments,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

// ExportComment is a comment in a JSON bundle. UpdatedAt is later than
// CreatedAt when the comment was edited; bundles from before it was
// exported leave it zero.
type ExportComment struct {
	Author    string    `json:"author"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ImportedProject is the project a JSON import created, with the issues it
// left unassigned because no enabled user has the bundle's email for them
// ("NEW-2: bob@example.com").
type ImportedProject struct {
	Project
	Unassigned []string `json:"unassigned,omitempty"`
}

type ExportBundle struct {
	Version    int             `json:"version"`
	ExportedAt time.Time       `json:"exported_at"`
	Project    Project         `json:"project"`
	States     []WorkflowState `json:"states"`
	Labels     []Label         `json:"labels"`
	Cycles     []Cycle         `json:"cycles"`
	Issues     []ExportIssue   `json:"issues"`
	Links      []ExportLink    `json:"links,omitempty"`
}

// ExportLink is an issue link in its stored form: Source blocks, relates to or
// duplicates Target, both by identifier.
type ExportLink struct {
	Source string `json:"source"`
	Kind   string `json:"kind"`
	Target string `json:"target"`
}

// IssueLink is a relation seen from one issue. Kind is blocks, blocked_by,
// relates, duplicates or duplicated_by.
type IssueLink struct {
	Kind  string       `json:"kind"`
	Issue IssueSummary `json:"issue"`
}
