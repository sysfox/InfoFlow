package inbox

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	KindMention       = "mention"
	KindAssigned      = "assigned"
	KindComment       = "comment"
	KindReply         = "reply"
	KindStateChanged  = "state_changed"
	KindIntakeNew     = "intake_new"
	KindIntakeUpdated = "intake_updated"
	KindWatcher       = "watcher"
	KindSystem        = "system"

	EntityIssue   = "issue"
	EntityPage    = "page"
	EntityCycle   = "cycle"
	EntityModule  = "module"
	EntityIntake  = "intake"
	EntityChannel = "channel"
	EntityCheckin = "checkin"

	maxPayloadBytes   = 16 << 10 // 16 KiB
	maxMentionTokens  = 25
	maxTitleRunes     = 200
	maxBodyBytes      = 8 << 10
	maxURLBytes       = 1024
)

var validKinds = map[string]bool{
	KindMention:       true,
	KindAssigned:      true,
	KindComment:       true,
	KindReply:         true,
	KindStateChanged:  true,
	KindIntakeNew:     true,
	KindIntakeUpdated: true,
	KindWatcher:       true,
	KindSystem:        true,
}

var validEntityTypes = map[string]bool{
	EntityIssue:   true,
	EntityPage:    true,
	EntityCycle:   true,
	EntityModule:  true,
	EntityIntake:  true,
	EntityChannel: true,
	EntityCheckin: true,
}

// ActorSummary provides minimal actor display metadata on a notification.
type ActorSummary struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	AvatarColor string    `json:"avatar_color"`
}

// Notification represents a row in the notifications table.
type Notification struct {
	ID           uuid.UUID       `json:"id"`
	WorkspaceID  uuid.UUID       `json:"workspace_id"`
	ProjectID    *uuid.UUID      `json:"project_id"`
	UserID       uuid.UUID       `json:"user_id"`
	ActorID      *uuid.UUID      `json:"actor_id"`
	Actor        *ActorSummary   `json:"actor,omitempty"`
	Kind         string          `json:"kind"`
	EntityType   string          `json:"entity_type"`
	EntityID     *uuid.UUID      `json:"entity_id"`
	Title        string          `json:"title"`
	Body         string          `json:"body"`
	URL          string          `json:"url"`
	Payload      json.RawMessage `json:"payload"`
	IsRead       bool            `json:"is_read"`
	ReadAt       *time.Time      `json:"read_at"`
	IsArchived   bool            `json:"is_archived"`
	SnoozedUntil *time.Time      `json:"snoozed_until"`
	CreatedAt    time.Time       `json:"created_at"`
}

// NotifyInput specifies parameters for creating a notification via Notify.
type NotifyInput struct {
	WorkspaceID uuid.UUID
	ProjectID   *uuid.UUID
	UserID      uuid.UUID
	ActorID     *uuid.UUID
	Kind        string
	EntityType  string
	EntityID    *uuid.UUID
	Title       string
	Body        string
	URL         string
	Payload     json.RawMessage
	AllowSelf   bool
}

// MentionInput specifies parameters for ResolveAndNotifyMentions.
type MentionInput struct {
	WorkspaceID uuid.UUID
	ProjectID   *uuid.UUID
	ActorID     *uuid.UUID
	Text        string
	EntityType  string
	EntityID    *uuid.UUID
	Title       string
	Body        string
	URL         string
	Payload     json.RawMessage
}

// WatcherUser represents a user watching an issue.
type WatcherUser struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	AvatarColor string    `json:"avatar_color"`
	CreatedAt   time.Time `json:"created_at"`
}

// WatchStatus describes the caller's watch state and watcher list for an issue.
type WatchStatus struct {
	IssueID      uuid.UUID     `json:"issue_id"`
	IsWatching   bool          `json:"is_watching"`
	WatcherCount int64         `json:"watcher_count"`
	Watchers     []WatcherUser `json:"watchers"`
}

type optionalTime struct {
	set   bool
	value *time.Time
}

func (o *optionalTime) UnmarshalJSON(data []byte) error {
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
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		t, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return err
		}
	}
	utc := t.UTC()
	o.value = &utc
	return nil
}

type updateNotificationRequest struct {
	IsRead       *bool        `json:"is_read"`
	IsArchived   *bool        `json:"is_archived"`
	SnoozedUntil optionalTime `json:"snoozed_until"`
}

type readAllRequest struct {
	ProjectID *uuid.UUID `json:"project_id"`
}
