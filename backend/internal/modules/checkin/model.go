package checkin

import (
	"time"

	"github.com/google/uuid"
)

type AuthorSummary struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	AvatarColor string    `json:"avatar_color"`
}

type Checkin struct {
	ID             uuid.UUID   `json:"id"`
	WorkspaceID    uuid.UUID   `json:"workspace_id"`
	ProjectID      *uuid.UUID  `json:"project_id"`
	Title          string      `json:"title"`
	Prompt         string      `json:"prompt"`
	ScheduleCron   string      `json:"schedule_cron"`
	ParticipantIDs []uuid.UUID `json:"participant_ids"`
	IsEnabled      bool        `json:"is_enabled"`
	CreatedBy      *uuid.UUID  `json:"created_by"`
	ResponseCount  int64       `json:"response_count"`
	CreatedAt      time.Time   `json:"created_at"`
	UpdatedAt      time.Time   `json:"updated_at"`
}

type Response struct {
	ID           uuid.UUID      `json:"id"`
	CheckinID    uuid.UUID      `json:"checkin_id"`
	UserID       uuid.UUID      `json:"user_id"`
	Author       *AuthorSummary `json:"author,omitempty"`
	ResponseDate string         `json:"response_date"`
	Body         string         `json:"body"`
	Mood         string         `json:"mood"`
	CreatedAt    time.Time      `json:"created_at"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

type DateGroup struct {
	ResponseDate string     `json:"response_date"`
	Responses    []Response `json:"responses"`
}
