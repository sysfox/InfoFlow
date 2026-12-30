package gitlink

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type Integration struct {
	ID                    uuid.UUID  `json:"id"`
	WorkspaceID           uuid.UUID  `json:"workspace_id"`
	ProjectID             uuid.UUID  `json:"project_id"`
	Provider              string     `json:"provider"`
	RepoFullName          string     `json:"repo_full_name"`
	HasWebhookSecret      bool       `json:"has_webhook_secret"`
	IsEnabled             bool       `json:"is_enabled"`
	AutoLinkIssues        bool       `json:"auto_link_issues"`
	AutoTransitionStateID *uuid.UUID `json:"auto_transition_state_id"`
	CreatedBy             *uuid.UUID `json:"created_by"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// CreatedIntegration is returned ONCE upon creation so callers can copy the webhook URL and secret.
type CreatedIntegration struct {
	Integration
	WebhookURL    string `json:"webhook_url"`
	WebhookSecret string `json:"webhook_secret"`
}

type IssueGitLink struct {
	ID            uuid.UUID       `json:"id"`
	WorkspaceID   uuid.UUID       `json:"workspace_id"`
	IssueID       uuid.UUID       `json:"issue_id"`
	IntegrationID *uuid.UUID      `json:"integration_id"`
	Kind          string          `json:"kind"`
	RefID         string          `json:"ref_id"`
	Title         string          `json:"title"`
	URL           string          `json:"url"`
	Status        string          `json:"status"`
	AuthorName    string          `json:"author_name"`
	Metadata      json.RawMessage `json:"metadata"`
	CreatedAt     time.Time       `json:"created_at"`
	UpdatedAt     time.Time       `json:"updated_at"`
}
