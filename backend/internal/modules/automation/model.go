package automation

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type Condition struct {
	Field string `json:"field"`
	Op    string `json:"op"` // eq | neq | in
	Value any    `json:"value"`
}

type Action struct {
	Type   string         `json:"type"` // assign | set_state | set_priority | add_label | notify | webhook
	Params map[string]any `json:"params,omitempty"`
}

type Rule struct {
	ID           uuid.UUID       `json:"id"`
	WorkspaceID  uuid.UUID       `json:"workspace_id"`
	ProjectID    *uuid.UUID      `json:"project_id"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	TriggerEvent string          `json:"trigger_event"`
	Conditions   json.RawMessage `json:"conditions"`
	Actions      json.RawMessage `json:"actions"`
	IsEnabled    bool            `json:"is_enabled"`
	RunCount     int64           `json:"run_count"`
	LastRunAt    *time.Time      `json:"last_run_at"`
	CreatedBy    *uuid.UUID      `json:"created_by"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

type ExecutionLog struct {
	ID           uuid.UUID  `json:"id"`
	RuleID       uuid.UUID  `json:"rule_id"`
	WorkspaceID  uuid.UUID  `json:"workspace_id"`
	IssueID      *uuid.UUID `json:"issue_id"`
	TriggerEvent string     `json:"trigger_event"`
	Status       string     `json:"status"`
	Summary      string     `json:"summary"`
	ErrorMessage string     `json:"error_message"`
	DurationMS   int        `json:"duration_ms"`
	ExecutedAt   time.Time  `json:"executed_at"`
}

// Event describes a domain event dispatched into the automation engine.
type Event struct {
	WorkspaceID uuid.UUID
	ProjectID   *uuid.UUID
	IssueID     *uuid.UUID
	ActorID     *uuid.UUID
	Trigger     string
	Data        map[string]any
}

type ConditionResult struct {
	Field    string `json:"field"`
	Op       string `json:"op"`
	Expected any    `json:"expected"`
	Actual   any    `json:"actual"`
	Matched  bool   `json:"matched"`
}

type TestResult struct {
	RuleID           uuid.UUID         `json:"rule_id"`
	Matched          bool              `json:"matched"`
	ConditionResults []ConditionResult `json:"condition_results"`
	PlannedActions   []Action          `json:"planned_actions"`
}
