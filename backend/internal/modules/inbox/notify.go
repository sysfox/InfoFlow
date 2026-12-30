package inbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/realtime"
)

func normalizePayload(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{}`), nil
	}
	if len(trimmed) > maxPayloadBytes {
		return nil, fmt.Errorf("payload exceeds %d bytes", maxPayloadBytes)
	}
	if !json.Valid(trimmed) || trimmed[0] != '{' {
		return nil, errors.New("payload must be a valid JSON object")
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

func truncateBytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// Notify creates a notification row for input.UserID and emits a targeted SSE invalidation event.
// Returns (nil, nil) when skipped as a self-notification (ActorID == UserID and !AllowSelf).
func Notify(ctx context.Context, mgr *db.Manager, broker *realtime.Broker, input NotifyInput) (*Notification, error) {
	if mgr == nil {
		return nil, errors.New("database manager is required")
	}
	if input.WorkspaceID == uuid.Nil || input.UserID == uuid.Nil {
		return nil, errors.New("workspace_id and user_id are required")
	}
	if !validKinds[input.Kind] {
		return nil, fmt.Errorf("invalid notification kind: %q", input.Kind)
	}
	if !validEntityTypes[input.EntityType] {
		return nil, fmt.Errorf("invalid notification entity_type: %q", input.EntityType)
	}
	if !input.AllowSelf && input.ActorID != nil && *input.ActorID == input.UserID {
		return nil, nil
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		return nil, errors.New("notification title is required")
	}
	title = truncateRunes(title, maxTitleRunes)
	body := truncateBytes(input.Body, maxBodyBytes)
	urlStr := truncateBytes(strings.TrimSpace(input.URL), maxURLBytes)

	payload, err := normalizePayload(input.Payload)
	if err != nil {
		return nil, err
	}

	notifID := id.New()
	n := &Notification{
		ID:          notifID,
		WorkspaceID: input.WorkspaceID,
		ProjectID:   input.ProjectID,
		UserID:      input.UserID,
		ActorID:     input.ActorID,
		Kind:        input.Kind,
		EntityType:  input.EntityType,
		EntityID:    input.EntityID,
		Title:       title,
		Body:        body,
		URL:         urlStr,
		Payload:     payload,
	}

	err = mgr.QueryRow(ctx, `
		INSERT INTO notifications (
			id, workspace_id, project_id, user_id, actor_id,
			kind, entity_type, entity_id, title, body, url, payload
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9, $10, $11, $12::jsonb
		)
		RETURNING is_read, read_at, is_archived, snoozed_until, created_at
	`,
		n.ID, n.WorkspaceID, n.ProjectID, n.UserID, n.ActorID,
		n.Kind, n.EntityType, n.EntityID, n.Title, n.Body, n.URL, []byte(n.Payload),
	).Scan(&n.IsRead, &n.ReadAt, &n.IsArchived, &n.SnoozedUntil, &n.CreatedAt)
	if err != nil {
		return nil, err
	}

	targetID := n.UserID
	broker.Publish(ctx, realtime.Event{
		Type:         "inbox.created",
		WorkspaceID:  n.WorkspaceID,
		ProjectID:    n.ProjectID,
		EntityID:     &notifID,
		TargetUserID: &targetID,
	})
	return n, nil
}

func isMentionBoundaryChar(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9') ||
		b == '.' || b == '_' || b == '-'
}

func isMentionStartChar(b byte) bool {
	return (b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9')
}

// ExtractMentionTokens parses unique lowercased @mention tokens from free text while
// ignoring email addresses (e.g. "alice@example.com"). Capped at 25 tokens.
func ExtractMentionTokens(text string) []string {
	if text == "" {
		return nil
	}
	seen := make(map[string]struct{})
	var tokens []string
	n := len(text)
	for i := 0; i < n; i++ {
		if text[i] != '@' {
			continue
		}
		if i > 0 && isMentionBoundaryChar(text[i-1]) {
			continue
		}
		start := i + 1
		if start >= n || !isMentionStartChar(text[start]) {
			continue
		}
		end := start
		for end < n && end-start < 64 && isMentionBoundaryChar(text[end]) {
			end++
		}
		// Trim trailing punctuation like period/hyphen at end of sentence.
		for end > start && (text[end-1] == '.' || text[end-1] == '-' || text[end-1] == '_') {
			end--
		}
		if end == start {
			continue
		}
		tok := strings.ToLower(text[start:end])
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		tokens = append(tokens, tok)
		if len(tokens) >= maxMentionTokens {
			break
		}
		i = end - 1
	}
	return tokens
}

const mentionCandidatesSQL = `
	SELECT u.id, wm.role
	FROM workspace_members wm
	JOIN users u ON u.id = wm.user_id
	WHERE wm.workspace_id = $1
	  AND u.is_active = TRUE
	  AND ($3::boolean = FALSE OR wm.role <> 'guest')
	  AND (
		LOWER(u.email) = ANY($2)
		OR LOWER(SPLIT_PART(u.email, '@', 1)) = ANY($2)
		OR LOWER(u.name) = ANY($2)
		OR LOWER(REPLACE(u.name, ' ', '.')) = ANY($2)
		OR LOWER(REPLACE(u.name, ' ', '-')) = ANY($2)
		OR LOWER(REPLACE(u.name, ' ', '_')) = ANY($2)
	  )
`

func shouldSkipMentionForRole(projectID *uuid.UUID, wsRole string) bool {
	return projectID == nil && wsRole == auth.RoleGuest
}

// ResolveAndNotifyMentions extracts @mention tokens from input.Text, resolves matching
// active workspace members who have read access to input.ProjectID (when set) or are
// non-guest members for workspace-scoped pages, and sends each eligible recipient a
// mention notification (skipping input.ActorID).
func ResolveAndNotifyMentions(ctx context.Context, mgr *db.Manager, broker *realtime.Broker, input MentionInput) ([]uuid.UUID, error) {
	if mgr == nil {
		return nil, errors.New("database manager is required")
	}
	tokens := ExtractMentionTokens(input.Text)
	if len(tokens) == 0 {
		return nil, nil
	}

	entityType := input.EntityType
	if entityType == "" {
		entityType = EntityIssue
	}
	if !validEntityTypes[entityType] {
		return nil, fmt.Errorf("invalid entity_type: %q", entityType)
	}

	excludeGuests := input.ProjectID == nil
	rows, err := mgr.Query(ctx, mentionCandidatesSQL, input.WorkspaceID, tokens, excludeGuests)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var candidates []uuid.UUID
	for rows.Next() {
		var uid uuid.UUID
		var wsRole string
		if scanErr := rows.Scan(&uid, &wsRole); scanErr != nil {
			return nil, scanErr
		}
		if input.ActorID != nil && *input.ActorID == uid {
			continue
		}
		if shouldSkipMentionForRole(input.ProjectID, wsRole) {
			continue
		}
		candidates = append(candidates, uid)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	title := strings.TrimSpace(input.Title)
	if title == "" {
		title = "You were mentioned"
	}
	body := input.Body
	if body == "" {
		body = truncateBytes(input.Text, 500)
	}

	notified := make([]uuid.UUID, 0, len(candidates))
	for _, uid := range candidates {
		if input.ProjectID != nil {
			if _, accErr := auth.GetProjectAccess(ctx, mgr, input.WorkspaceID, *input.ProjectID, uid); accErr != nil {
				continue
			}
		}
		n, notifyErr := Notify(ctx, mgr, broker, NotifyInput{
			WorkspaceID: input.WorkspaceID,
			ProjectID:   input.ProjectID,
			UserID:      uid,
			ActorID:     input.ActorID,
			Kind:        KindMention,
			EntityType:  entityType,
			EntityID:    input.EntityID,
			Title:       title,
			Body:        body,
			URL:         input.URL,
			Payload:     input.Payload,
		})
		if notifyErr != nil {
			return notified, notifyErr
		}
		if n != nil {
			notified = append(notified, uid)
		}
	}
	return notified, nil
}
