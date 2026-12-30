package intake

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/realtime"
)

func normalizeMetadata(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{}`), nil
	}
	if len(trimmed) > maxMetadataBytes {
		return nil, httpx.BadRequest("INVALID_METADATA", fmt.Sprintf("metadata exceeds %d bytes", maxMetadataBytes))
	}
	if !json.Valid(trimmed) || trimmed[0] != '{' {
		return nil, httpx.BadRequest("INVALID_METADATA", "metadata must be a valid JSON object")
	}
	return json.RawMessage(trimmed), nil
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max])
}

// Submit enqueues a new pending intake item for a project and emits an intake.created SSE event.
// Designed for both HTTP handlers and internal callers (e.g. node_alert, printer_fail, compute_fail).
func Submit(ctx context.Context, mgr *db.Manager, broker *realtime.Broker, input SubmitInput) (*IntakeItem, error) {
	if mgr == nil {
		return nil, errors.New("database manager is required")
	}
	if input.WorkspaceID == uuid.Nil || input.ProjectID == uuid.Nil {
		return nil, httpx.BadRequest("VALIDATION_ERROR", "workspace_id and project_id are required")
	}

	title := strings.TrimSpace(input.Title)
	if title == "" {
		return nil, httpx.BadRequest("VALIDATION_ERROR", "title is required")
	}
	title = truncateRunes(title, maxTitleLen)

	if len(input.Description) > maxDescBytes {
		return nil, httpx.BadRequest("VALIDATION_ERROR", "description is too large")
	}
	description := input.Description

	source := strings.TrimSpace(input.Source)
	if source == "" {
		source = SourceManual
	}
	if !validSources[source] {
		return nil, httpx.BadRequest("INVALID_SOURCE", "invalid intake source")
	}

	priority := strings.TrimSpace(input.Priority)
	if priority == "" {
		priority = "none"
	}
	if !validPriorities[priority] {
		return nil, httpx.BadRequest("INVALID_PRIORITY", "invalid priority value")
	}

	reporterName := truncateRunes(strings.TrimSpace(input.ReporterName), maxReporterName)
	reporterEmail := truncateRunes(strings.TrimSpace(input.ReporterEmail), maxReporterEmail)

	meta, err := normalizeMetadata(input.Metadata)
	if err != nil {
		return nil, err
	}

	itemID := id.New()
	item := &IntakeItem{
		ID:            itemID,
		WorkspaceID:   input.WorkspaceID,
		ProjectID:     input.ProjectID,
		FormID:        input.FormID,
		Source:        source,
		Status:        StatusPending,
		Title:         title,
		Description:   description,
		Priority:      priority,
		ReporterID:    input.ReporterID,
		ReporterName:  reporterName,
		ReporterEmail: reporterEmail,
		Metadata:      meta,
	}

	err = mgr.QueryRow(ctx, `
		INSERT INTO issue_intake (
			id, workspace_id, project_id, form_id, source, status,
			title, description, priority, reporter_id, reporter_name, reporter_email,
			metadata
		) VALUES (
			$1, $2, $3, $4, $5, $6,
			$7, $8, $9, $10, $11, $12,
			$13::jsonb
		)
		RETURNING created_at, updated_at
	`,
		item.ID, item.WorkspaceID, item.ProjectID, item.FormID, item.Source, item.Status,
		item.Title, item.Description, item.Priority, item.ReporterID, item.ReporterName, item.ReporterEmail,
		[]byte(item.Metadata),
	).Scan(&item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		return nil, err
	}

	projID := item.ProjectID
	broker.Publish(ctx, realtime.Event{
		Type:        "intake.created",
		WorkspaceID: item.WorkspaceID,
		ProjectID:   &projID,
		EntityID:    &itemID,
	})
	return item, nil
}
