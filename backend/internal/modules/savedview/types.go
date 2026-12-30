package savedview

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	maxNameLen       = 120
	maxDescLen       = 500
	maxViewJSONBytes = 32 << 10 // 32 KiB per JSON field (filters, sort, display)
)

var validViewTypes = map[string]bool{
	"board":    true,
	"list":     true,
	"table":    true,
	"timeline": true,
	"calendar": true,
	"gallery":  true,
}

// SavedView represents a row in saved_views.
type SavedView struct {
	ID          uuid.UUID       `json:"id"`
	WorkspaceID uuid.UUID       `json:"workspace_id"`
	ProjectID   *uuid.UUID      `json:"project_id"`
	OwnerID     uuid.UUID       `json:"owner_id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	ViewType    string          `json:"view_type"`
	Filters     json.RawMessage `json:"filters"`
	Sort        json.RawMessage `json:"sort"`
	Display     json.RawMessage `json:"display"`
	IsShared    bool            `json:"is_shared"`
	IsFavorite  bool            `json:"is_favorite"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

type optionalJSON struct {
	set   bool
	value json.RawMessage
}

func (o *optionalJSON) UnmarshalJSON(data []byte) error {
	o.set = true
	o.value = append(json.RawMessage(nil), data...)
	return nil
}

type createViewRequest struct {
	ProjectID   *uuid.UUID      `json:"project_id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	ViewType    string          `json:"view_type"`
	Filters     json.RawMessage `json:"filters"`
	Sort        json.RawMessage `json:"sort"`
	Display     json.RawMessage `json:"display"`
	IsShared    bool            `json:"is_shared"`
	IsFavorite  bool            `json:"is_favorite"`
}

type updateViewRequest struct {
	Name        *string      `json:"name"`
	Description *string      `json:"description"`
	ViewType    *string      `json:"view_type"`
	Filters     optionalJSON `json:"filters"`
	Sort        optionalJSON `json:"sort"`
	Display     optionalJSON `json:"display"`
	IsShared    *bool        `json:"is_shared"`
	IsFavorite  *bool        `json:"is_favorite"`
}

type favoriteRequest struct {
	IsFavorite *bool `json:"is_favorite"`
}
