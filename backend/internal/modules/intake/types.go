package intake

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	SourceManual      = "manual"
	SourceForm        = "form"
	SourceWebhook     = "webhook"
	SourceNodeAlert   = "node_alert"
	SourcePrinterFail = "printer_fail"
	SourceComputeFail = "compute_fail"

	StatusPending   = "pending"
	StatusAccepted  = "accepted"
	StatusDeclined  = "declined"
	StatusDuplicate = "duplicate"
	StatusSnoozed   = "snoozed"

	maxTitleLen       = 300
	maxDescBytes      = 64 << 10
	maxPublicDesc     = 32 << 10
	maxMetadataBytes  = 64 << 10
	maxReporterName   = 200
	maxReporterEmail  = 254
	maxFormNameLen    = 200
	maxFormDescLen    = 2000
	maxNoteLen        = 1000
	maxPublicBodySize = 64 << 10
	maxLabelIDs       = 50
)

var validSources = map[string]bool{
	SourceManual:      true,
	SourceForm:        true,
	SourceWebhook:     true,
	SourceNodeAlert:   true,
	SourcePrinterFail: true,
	SourceComputeFail: true,
}

var validStatuses = map[string]bool{
	StatusPending:   true,
	StatusAccepted:  true,
	StatusDeclined:  true,
	StatusDuplicate: true,
	StatusSnoozed:   true,
}

var validPriorities = map[string]bool{
	"urgent": true,
	"high":   true,
	"medium": true,
	"low":    true,
	"none":   true,
}

// UserSummary holds compact user metadata for reporter/reviewer fields.
type UserSummary struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	AvatarColor string    `json:"avatar_color"`
}

// IntakeItem represents a row in issue_intake.
type IntakeItem struct {
	ID                 uuid.UUID       `json:"id"`
	WorkspaceID        uuid.UUID       `json:"workspace_id"`
	ProjectID          uuid.UUID       `json:"project_id"`
	FormID             *uuid.UUID      `json:"form_id"`
	Source             string          `json:"source"`
	Status             string          `json:"status"`
	Title              string          `json:"title"`
	Description        string          `json:"description"`
	Priority           string          `json:"priority"`
	ReporterID         *uuid.UUID      `json:"reporter_id"`
	Reporter           *UserSummary    `json:"reporter,omitempty"`
	ReporterName       string          `json:"reporter_name"`
	ReporterEmail      string          `json:"reporter_email"`
	IssueID            *uuid.UUID      `json:"issue_id"`
	IssueIdentifier    *string         `json:"issue_identifier,omitempty"`
	DuplicateOfIssueID *uuid.UUID      `json:"duplicate_of_issue_id"`
	SnoozedUntil       *time.Time      `json:"snoozed_until"`
	ReviewedBy         *uuid.UUID      `json:"reviewed_by"`
	Reviewer           *UserSummary    `json:"reviewer,omitempty"`
	ReviewedAt         *time.Time      `json:"reviewed_at"`
	Metadata           json.RawMessage `json:"metadata"`
	CreatedAt          time.Time       `json:"created_at"`
	UpdatedAt          time.Time       `json:"updated_at"`
}

// StatusCounts summarizes intake item counts by status.
type StatusCounts struct {
	Pending   int64 `json:"pending"`
	Accepted  int64 `json:"accepted"`
	Declined  int64 `json:"declined"`
	Duplicate int64 `json:"duplicate"`
	Snoozed   int64 `json:"snoozed"`
}

// ProjectSummary provides per-project intake counts for workspace summary.
type ProjectSummary struct {
	ProjectID   uuid.UUID `json:"project_id"`
	ProjectName string    `json:"project_name"`
	Identifier  string    `json:"identifier"`
	Pending     int64     `json:"pending"`
	Accepted    int64     `json:"accepted"`
	Declined    int64     `json:"declined"`
	Duplicate   int64     `json:"duplicate"`
	Snoozed     int64     `json:"snoozed"`
}

// WorkspaceSummary aggregates intake counts across accessible projects.
type WorkspaceSummary struct {
	Totals   StatusCounts     `json:"totals"`
	Projects []ProjectSummary `json:"projects"`
}

// IntakeForm represents a row in project_intake_forms (token_hash is never serialized).
type IntakeForm struct {
	ID              uuid.UUID   `json:"id"`
	WorkspaceID     uuid.UUID   `json:"workspace_id"`
	ProjectID       uuid.UUID   `json:"project_id"`
	Name            string      `json:"name"`
	Description     string      `json:"description"`
	IsEnabled       bool        `json:"is_enabled"`
	DefaultStateID  *uuid.UUID  `json:"default_state_id"`
	DefaultPriority string      `json:"default_priority"`
	DefaultLabelIDs []uuid.UUID `json:"default_label_ids"`
	CreatedBy       *uuid.UUID  `json:"created_by"`
	CreatedAt       time.Time   `json:"created_at"`
	UpdatedAt       time.Time   `json:"updated_at"`
}

// IntakeFormWithToken returns a newly created or rotated token ONCE alongside the form.
type IntakeFormWithToken struct {
	IntakeForm
	Token string `json:"token"`
}

// PublicFormView contains only safe public metadata for an intake form.
type PublicFormView struct {
	Name            string `json:"name"`
	Description     string `json:"description"`
	ProjectName     string `json:"project_name"`
	DefaultPriority string `json:"default_priority"`
}

// SubmitInput holds parameters for the exported Submit helper.
type SubmitInput struct {
	WorkspaceID   uuid.UUID
	ProjectID     uuid.UUID
	FormID        *uuid.UUID
	Source        string
	Title         string
	Description   string
	Priority      string
	ReporterID    *uuid.UUID
	ReporterName  string
	ReporterEmail string
	Metadata      json.RawMessage
}

type optionalUUID struct {
	set   bool
	value *uuid.UUID
}

func (o *optionalUUID) UnmarshalJSON(data []byte) error {
	o.set = true
	if string(data) == "null" {
		o.value = nil
		return nil
	}
	var raw string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw == "" {
		o.value = nil
		return nil
	}
	u, err := uuid.Parse(raw)
	if err != nil {
		return err
	}
	o.value = &u
	return nil
}

type createIntakeRequest struct {
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Priority    string          `json:"priority"`
	Source      string          `json:"source"`
	Metadata    json.RawMessage `json:"metadata"`
}

type acceptRequest struct {
	Title       *string     `json:"title"`
	Description *string     `json:"description"`
	Priority    *string     `json:"priority"`
	StateID     *uuid.UUID  `json:"state_id"`
	AssigneeID  *uuid.UUID  `json:"assignee_id"`
	LabelIDs    []uuid.UUID `json:"label_ids"`
}

type declineRequest struct {
	Reason string `json:"reason"`
}

type duplicateRequest struct {
	DuplicateOfIssueID uuid.UUID `json:"duplicate_of_issue_id"`
}

type snoozeRequest struct {
	SnoozedUntil string `json:"snoozed_until"`
}

type createFormRequest struct {
	Name            string      `json:"name"`
	Description     string      `json:"description"`
	IsEnabled       *bool       `json:"is_enabled"`
	DefaultStateID  *uuid.UUID  `json:"default_state_id"`
	DefaultPriority string      `json:"default_priority"`
	DefaultLabelIDs []uuid.UUID `json:"default_label_ids"`
}

type updateFormRequest struct {
	Name            *string      `json:"name"`
	Description     *string      `json:"description"`
	IsEnabled       *bool        `json:"is_enabled"`
	DefaultStateID  optionalUUID `json:"default_state_id"`
	DefaultPriority *string      `json:"default_priority"`
	DefaultLabelIDs *[]uuid.UUID `json:"default_label_ids"`
	RotateToken     bool         `json:"rotate_token"`
}

type publicSubmitRequest struct {
	Title         string `json:"title"`
	Description   string `json:"description"`
	Priority      string `json:"priority"`
	ReporterName  string `json:"reporter_name"`
	ReporterEmail string `json:"reporter_email"`
}
