package issue

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Optional distinguishes an omitted JSON field from an explicit null or value.
type Optional[T any] struct {
	Set   bool
	Value *T
}

func (o *Optional[T]) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		o.Value = nil
		return nil
	}
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

type LabelSummary struct {
	ID    uuid.UUID `json:"id"`
	Name  string    `json:"name"`
	Color string    `json:"color"`
}

type StateSummary struct {
	ID         uuid.UUID `json:"id"`
	Name       string    `json:"name"`
	Color      string    `json:"color"`
	StateGroup string    `json:"state_group"`
}

type UserSummary struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	AvatarColor string    `json:"avatar_color"`
	AvatarURL   string    `json:"avatar_url"`
}

type SubIssueSummary struct {
	ID         uuid.UUID    `json:"id"`
	SequenceID int          `json:"sequence_id"`
	Identifier string       `json:"identifier"`
	Title      string       `json:"title"`
	Priority   string       `json:"priority"`
	StateID    uuid.UUID    `json:"state_id"`
	State      StateSummary `json:"state"`
	Assignee   *UserSummary `json:"assignee"`
	Position   string       `json:"position"`
}

type AttachmentSummary struct {
	ID          uuid.UUID `json:"id"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	UploadedBy  uuid.UUID `json:"uploaded_by"`
	CreatedAt   time.Time `json:"created_at"`
}

type Issue struct {
	ID            uuid.UUID      `json:"id"`
	WorkspaceID   uuid.UUID      `json:"workspace_id"`
	ProjectID     uuid.UUID      `json:"project_id"`
	SequenceID    int            `json:"sequence_id"`
	Identifier    string         `json:"identifier"`
	Title         string         `json:"title"`
	Description   string         `json:"description"`
	StateID       uuid.UUID      `json:"state_id"`
	State         StateSummary   `json:"state"`
	Priority      string         `json:"priority"`
	AssigneeID    *uuid.UUID     `json:"assignee_id"`
	Assignee      *UserSummary   `json:"assignee"`
	ReporterID    uuid.UUID      `json:"reporter_id"`
	ParentID      *uuid.UUID     `json:"parent_id"`
	Position      string         `json:"position"`
	StartDate     *string        `json:"start_date"`
	DueDate       *string        `json:"due_date"`
	Estimate      *int16         `json:"estimate"`
	Labels        []LabelSummary `json:"labels"`
	CommentCount  int            `json:"comment_count"`
	SubIssueCount int            `json:"sub_issue_count"`
	CycleIDs      []uuid.UUID    `json:"cycle_ids"`
	ModuleIDs     []uuid.UUID    `json:"module_ids"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

type IssueDetail struct {
	Issue
	SubIssues   []SubIssueSummary   `json:"sub_issues"`
	Attachments []AttachmentSummary `json:"attachments"`
}

type CreateIssueRequest struct {
	Title       string      `json:"title"`
	Description string      `json:"description"`
	StateID     *uuid.UUID  `json:"state_id"`
	Priority    string      `json:"priority"`
	AssigneeID  *uuid.UUID  `json:"assignee_id"`
	ParentID    *uuid.UUID  `json:"parent_id"`
	StartDate   *string     `json:"start_date"`
	DueDate     *string     `json:"due_date"`
	Estimate    *int16      `json:"estimate"`
	LabelIDs    []uuid.UUID `json:"label_ids"`
	CycleID     *uuid.UUID  `json:"cycle_id"`
	ModuleID    *uuid.UUID  `json:"module_id"`
}

type UpdateIssueRequest struct {
	Title       *string             `json:"title"`
	Description *string             `json:"description"`
	StateID     *uuid.UUID          `json:"state_id"`
	Priority    *string             `json:"priority"`
	AssigneeID  Optional[uuid.UUID] `json:"assignee_id"`
	ParentID    Optional[uuid.UUID] `json:"parent_id"`
	StartDate   Optional[string]    `json:"start_date"`
	DueDate     Optional[string]    `json:"due_date"`
	Estimate    Optional[int16]     `json:"estimate"`
	LabelIDs    *[]uuid.UUID        `json:"label_ids"`
}

// MoveIssueRequest specifies the destination state column and optional neighbor
// issue IDs for Kanban drag-and-drop ordering.
//
//   - AfterIssueID is the issue immediately ABOVE (preceding in sort order:
//     after.position < moved.position).
//   - BeforeIssueID is the issue immediately BELOW (following in sort order:
//     moved.position < before.position).
type MoveIssueRequest struct {
	StateID       uuid.UUID  `json:"state_id"`
	AfterIssueID  *uuid.UUID `json:"after_issue_id"`
	BeforeIssueID *uuid.UUID `json:"before_issue_id"`
}

type MoveIssueResponse struct {
	ID       uuid.UUID `json:"id"`
	StateID  uuid.UUID `json:"state_id"`
	Position string    `json:"position"`
}

type Comment struct {
	ID        uuid.UUID   `json:"id"`
	IssueID   uuid.UUID   `json:"issue_id"`
	AuthorID  uuid.UUID   `json:"author_id"`
	Author    UserSummary `json:"author"`
	Body      string      `json:"body"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
}

type CreateCommentRequest struct {
	Body string `json:"body"`
}

type UpdateCommentRequest struct {
	Body string `json:"body"`
}

type Activity struct {
	ID        uuid.UUID       `json:"id"`
	IssueID   uuid.UUID       `json:"issue_id"`
	ActorID   *uuid.UUID      `json:"actor_id"`
	Actor     *UserSummary    `json:"actor"`
	Action    string          `json:"action"`
	Field     string          `json:"field"`
	OldValue  json.RawMessage `json:"old_value"`
	NewValue  json.RawMessage `json:"new_value"`
	CreatedAt time.Time       `json:"created_at"`
}
