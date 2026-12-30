package customfield

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type SelectOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Color string `json:"color,omitempty"`
}

type FieldDef struct {
	ID          uuid.UUID       `json:"id"`
	WorkspaceID uuid.UUID       `json:"workspace_id"`
	ProjectID   uuid.UUID       `json:"project_id"`
	Name        string          `json:"name"`
	FieldKey    string          `json:"field_key"`
	FieldType   string          `json:"field_type"`
	Options     json.RawMessage `json:"options"`
	IsRequired  bool            `json:"is_required"`
	Position    string          `json:"position"`
	CreatedBy   *uuid.UUID      `json:"created_by"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type IssueFieldValue struct {
	FieldID    uuid.UUID       `json:"field_id"`
	FieldKey   string          `json:"field_key"`
	Name       string          `json:"name"`
	FieldType  string          `json:"field_type"`
	Options    json.RawMessage `json:"options"`
	IsRequired bool            `json:"is_required"`
	Position   string          `json:"position"`
	Value      json.RawMessage `json:"value"`
	UpdatedBy  *uuid.UUID      `json:"updated_by"`
	UpdatedAt  *time.Time      `json:"updated_at"`
}
