package channel

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type UserSummary struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	AvatarColor string    `json:"avatar_color"`
}

type Channel struct {
	ID           uuid.UUID  `json:"id"`
	WorkspaceID  uuid.UUID  `json:"workspace_id"`
	ProjectID    *uuid.UUID `json:"project_id"`
	Name         string     `json:"name"`
	Slug         string     `json:"slug"`
	Description  string     `json:"description"`
	IsPrivate    bool       `json:"is_private"`
	IsArchived   bool       `json:"is_archived"`
	CreatedBy    *uuid.UUID `json:"created_by"`
	MessageCount int64      `json:"message_count"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

type ReactionSummary struct {
	Emoji       string      `json:"emoji"`
	Count       int         `json:"count"`
	UserIDs     []uuid.UUID `json:"user_ids"`
	ReactedByMe bool        `json:"reacted_by_me"`
}

type Message struct {
	ID          uuid.UUID         `json:"id"`
	ChannelID   uuid.UUID         `json:"channel_id"`
	ParentID    *uuid.UUID        `json:"parent_id"`
	AuthorID    *uuid.UUID        `json:"author_id"`
	Author      *UserSummary      `json:"author,omitempty"`
	Body        string            `json:"body"`
	Attachments json.RawMessage   `json:"attachments"`
	IsPinned    bool              `json:"is_pinned"`
	EditedAt    *time.Time        `json:"edited_at"`
	ReplyCount  int64             `json:"reply_count"`
	Reactions   []ReactionSummary `json:"reactions"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
}
