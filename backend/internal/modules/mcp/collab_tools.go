package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/issue"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/jackc/pgx/v5"
)

const maxIntakeLabelIDs = 50

var (
	validIntakeStatuses = map[string]bool{
		"pending":   true,
		"accepted":  true,
		"declined":  true,
		"duplicate": true,
		"snoozed":   true,
	}
	validIntakeSources = map[string]bool{
		"manual":       true,
		"form":         true,
		"webhook":      true,
		"node_alert":   true,
		"printer_fail": true,
		"compute_fail": true,
	}
	validMyIssueScopes = map[string]bool{
		"assigned":   true,
		"created":    true,
		"subscribed": true,
		"all":        true,
	}
	validStateGroups = map[string]bool{
		"backlog":   true,
		"unstarted": true,
		"started":   true,
		"completed": true,
		"cancelled": true,
	}
	validIssuePriorities = map[string]bool{
		"urgent": true,
		"high":   true,
		"medium": true,
		"low":    true,
		"none":   true,
	}
)

const (
	inboxItemsSQL = `
		SELECT id, project_id, kind, entity_type, entity_id, title, body, url, is_read, created_at
		FROM notifications
		WHERE user_id = $1 AND workspace_id = $2
		  AND is_archived = FALSE
		  AND (snoozed_until IS NULL OR snoozed_until <= NOW())
		  AND ($3::boolean = FALSE OR is_read = FALSE)
		  AND (
			$4::boolean = TRUE
			OR (project_id IS NULL AND $5 <> 'guest')
			OR project_id = ANY($6::uuid[])
		  )
		ORDER BY created_at DESC
		LIMIT $7 OFFSET $8
	`
	inboxUnreadCountSQL = `
		SELECT COUNT(*)::bigint
		FROM notifications
		WHERE user_id = $1 AND workspace_id = $2
		  AND is_archived = FALSE AND is_read = FALSE
		  AND (snoozed_until IS NULL OR snoozed_until <= NOW())
		  AND (
			$3::boolean = TRUE
			OR (project_id IS NULL AND $4 <> 'guest')
			OR project_id = ANY($5::uuid[])
		  )
	`
	activeWorkspaceMemberSQL = `
		SELECT EXISTS(
			SELECT 1
			FROM workspace_members wm
			JOIN users u ON u.id = wm.user_id
			WHERE wm.workspace_id = $1 AND wm.user_id = $2 AND u.is_active = TRUE
		)
	`
	maxIssuePositionSQL = `
		SELECT COALESCE(MAX(position COLLATE "C"), '')
		FROM issues
		WHERE project_id = $1 AND state_id = $2
	`
)

func dedupeUUIDs(in []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]struct{}, len(in))
	out := make([]uuid.UUID, 0, len(in))
	for _, u := range in {
		if u == uuid.Nil {
			continue
		}
		if _, ok := seen[u]; ok {
			continue
		}
		seen[u] = struct{}{}
		out = append(out, u)
	}
	return out
}

func validateIntakeFilters(status, source string) (string, string, error) {
	status = strings.TrimSpace(status)
	source = strings.TrimSpace(source)
	if status != "" && !validIntakeStatuses[status] {
		return "", "", newInvalidParams("invalid status: " + status)
	}
	if source != "" && !validIntakeSources[source] {
		return "", "", newInvalidParams("invalid source: " + source)
	}
	return status, source, nil
}

func validateMyIssuesFilters(scope, stateGroup, priority string) (string, string, string, error) {
	scope = strings.TrimSpace(scope)
	if scope == "" {
		scope = "assigned"
	}
	if !validMyIssueScopes[scope] {
		return "", "", "", newInvalidParams("invalid scope: " + scope)
	}
	stateGroup = strings.TrimSpace(stateGroup)
	if stateGroup != "" && !validStateGroups[stateGroup] {
		return "", "", "", newInvalidParams("invalid state_group: " + stateGroup)
	}
	priority = strings.TrimSpace(priority)
	if priority != "" && !validIssuePriorities[priority] {
		return "", "", "", newInvalidParams("invalid priority: " + priority)
	}
	return scope, stateGroup, priority, nil
}

func collabToolDefinitions() []toolDefinition {
	return []toolDefinition{
		{
			Name:        "list_inbox",
			Description: "List inbox notifications owned by the authenticated caller in a workspace.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"unread_only":  map[string]any{"type": "boolean"},
					"limit":        map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
					"offset":       map[string]any{"type": "integer", "minimum": 0},
				},
				"required":             []string{"workspace_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "mark_inbox_read",
			Description: "Mark one notification or all notifications in a workspace as read for the authenticated caller.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id":    map[string]any{"type": "string", "format": "uuid"},
					"notification_id": map[string]any{"type": "string", "format": "uuid"},
					"mark_all":        map[string]any{"type": "boolean"},
				},
				"required":             []string{"workspace_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "list_intake",
			Description: "List triage intake items for a project accessible to the caller.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"project_id":   map[string]any{"type": "string", "format": "uuid"},
					"status":       map[string]any{"type": "string", "enum": []string{"pending", "accepted", "declined", "duplicate", "snoozed"}},
					"source":       map[string]any{"type": "string", "enum": []string{"manual", "form", "webhook", "node_alert", "printer_fail", "compute_fail"}},
					"limit":        map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
					"offset":       map[string]any{"type": "integer", "minimum": 0},
				},
				"required":             []string{"workspace_id", "project_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "accept_intake",
			Description: "Accept a pending or snoozed intake item and atomically create a project issue.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"project_id":   map[string]any{"type": "string", "format": "uuid"},
					"intake_id":    map[string]any{"type": "string", "format": "uuid"},
					"state_id":     map[string]any{"type": "string", "format": "uuid"},
					"assignee_id":  map[string]any{"type": "string", "format": "uuid"},
				},
				"required":             []string{"workspace_id", "project_id", "intake_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "list_my_issues",
			Description: "List issues assigned to, created by, or watched by the caller across accessible projects in a workspace.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"scope":        map[string]any{"type": "string", "enum": []string{"assigned", "created", "subscribed", "all"}},
					"state_group":  map[string]any{"type": "string", "enum": []string{"backlog", "unstarted", "started", "completed", "cancelled"}},
					"priority":     map[string]any{"type": "string", "enum": []string{"urgent", "high", "medium", "low", "none"}},
					"project_id":   map[string]any{"type": "string", "format": "uuid"},
					"limit":        map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
					"offset":       map[string]any{"type": "integer", "minimum": 0},
				},
				"required":             []string{"workspace_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "get_project_insights",
			Description: "Get summary issue insights (open/completed/overdue/blocked counts, state/priority distributions, avg lead time) for a project.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"project_id":   map[string]any{"type": "string", "format": "uuid"},
				},
				"required":             []string{"workspace_id", "project_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "list_page_backlinks",
			Description: "List accessible pages that link to a specified page in a workspace.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"page_id":      map[string]any{"type": "string", "format": "uuid"},
				},
				"required":             []string{"workspace_id", "page_id"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "list_entity_links",
			Description: "List InfoFlow native entity links (nodes, printers, compute jobs, pages, alerts) attached to an issue.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace_id": map[string]any{"type": "string", "format": "uuid"},
					"project_id":   map[string]any{"type": "string", "format": "uuid"},
					"issue_id":     map[string]any{"type": "string", "format": "uuid"},
				},
				"required":             []string{"workspace_id", "project_id", "issue_id"},
				"additionalProperties": false,
			},
		},
	}
}

func (h *Handler) dispatchCollabTool(ctx context.Context, p auth.Principal, toolName string, rawArgs json.RawMessage) (any, bool, error) {
	switch toolName {
	case "list_inbox":
		res, err := h.toolListInbox(ctx, p, rawArgs)
		return res, true, err
	case "mark_inbox_read":
		res, err := h.toolMarkInboxRead(ctx, p, rawArgs)
		return res, true, err
	case "list_intake":
		res, err := h.toolListIntake(ctx, p, rawArgs)
		return res, true, err
	case "accept_intake":
		res, err := h.toolAcceptIntake(ctx, p, rawArgs)
		return res, true, err
	case "list_my_issues":
		res, err := h.toolListMyIssues(ctx, p, rawArgs)
		return res, true, err
	case "get_project_insights":
		res, err := h.toolGetProjectInsights(ctx, p, rawArgs)
		return res, true, err
	case "list_page_backlinks":
		res, err := h.toolListPageBacklinks(ctx, p, rawArgs)
		return res, true, err
	case "list_entity_links":
		res, err := h.toolListEntityLinks(ctx, p, rawArgs)
		return res, true, err
	default:
		return nil, false, nil
	}
}

func clampLimitOffset(limit, offset, defLimit, maxLimit int) (int, int) {
	if limit <= 0 {
		limit = defLimit
	}
	if limit > maxLimit {
		limit = maxLimit
	}
	if offset < 0 {
		offset = 0
	}
	return limit, offset
}

func (h *Handler) ensureCollabDB() error {
	if h.db == nil {
		return httpx.ServiceUnavailable("database is unavailable")
	}
	return nil
}

func (h *Handler) toolListInbox(ctx context.Context, p auth.Principal, rawArgs json.RawMessage) (any, error) {
	if err := h.ensureCollabDB(); err != nil {
		return nil, err
	}
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		UnreadOnly  bool   `json:"unread_only"`
		Limit       int    `json:"limit"`
		Offset      int    `json:"offset"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	accessible, allProjects, wsRole, err := auth.AccessibleProjectIDs(ctx, h.db, wsID, p.UserID)
	if err != nil {
		return nil, err
	}
	limit, offset := clampLimitOffset(args.Limit, args.Offset, 30, 100)
	allowedPIDs := make([]uuid.UUID, 0, len(accessible))
	for pid := range accessible {
		allowedPIDs = append(allowedPIDs, pid)
	}

	type item struct {
		ID         uuid.UUID  `json:"id"`
		ProjectID  *uuid.UUID `json:"project_id"`
		Kind       string     `json:"kind"`
		EntityType string     `json:"entity_type"`
		EntityID   *uuid.UUID `json:"entity_id"`
		Title      string     `json:"title"`
		Body       string     `json:"body"`
		URL        string     `json:"url"`
		IsRead     bool       `json:"is_read"`
		CreatedAt  time.Time  `json:"created_at"`
	}

	rows, err := h.db.Query(ctx, inboxItemsSQL, p.UserID, wsID, args.UnreadOnly, allProjects, wsRole, allowedPIDs, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]item, 0)
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.ProjectID, &it.Kind, &it.EntityType, &it.EntityID, &it.Title, &it.Body, &it.URL, &it.IsRead, &it.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var unreadCount int64
	if err := h.db.QueryRow(ctx, inboxUnreadCountSQL, p.UserID, wsID, allProjects, wsRole, allowedPIDs).Scan(&unreadCount); err != nil {
		return nil, err
	}

	return map[string]any{"items": items, "unread_count": unreadCount, "limit": limit, "offset": offset}, nil
}

func (h *Handler) toolMarkInboxRead(ctx context.Context, p auth.Principal, rawArgs json.RawMessage) (any, error) {
	if err := h.ensureCollabDB(); err != nil {
		return nil, err
	}
	var args struct {
		WorkspaceID    string `json:"workspace_id"`
		NotificationID string `json:"notification_id"`
		MarkAll        bool   `json:"mark_all"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if _, err := auth.GetWorkspaceRole(ctx, h.db, wsID, p.UserID); err != nil {
		return nil, err
	}

	if args.MarkAll {
		tag, err := h.db.Exec(ctx, `
			UPDATE notifications
			SET is_read = TRUE, read_at = COALESCE(read_at, NOW())
			WHERE user_id = $1 AND workspace_id = $2 AND is_read = FALSE
		`, p.UserID, wsID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"updated": tag.RowsAffected(), "mark_all": true}, nil
	}

	notifID, err := parseRequiredUUID("notification_id", args.NotificationID)
	if err != nil {
		return nil, err
	}
	tag, err := h.db.Exec(ctx, `
		UPDATE notifications
		SET is_read = TRUE, read_at = COALESCE(read_at, NOW())
		WHERE id = $1 AND user_id = $2 AND workspace_id = $3
	`, notifID, p.UserID, wsID)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 {
		return nil, httpx.NotFound("notification not found")
	}
	return map[string]any{"updated": 1, "notification_id": notifID}, nil
}

func (h *Handler) toolListIntake(ctx context.Context, p auth.Principal, rawArgs json.RawMessage) (any, error) {
	if err := h.ensureCollabDB(); err != nil {
		return nil, err
	}
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		ProjectID   string `json:"project_id"`
		Status      string `json:"status"`
		Source      string `json:"source"`
		Limit       int    `json:"limit"`
		Offset      int    `json:"offset"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	projID, err := parseRequiredUUID("project_id", args.ProjectID)
	if err != nil {
		return nil, err
	}
	status, source, err := validateIntakeFilters(args.Status, args.Source)
	if err != nil {
		return nil, err
	}
	if _, err := auth.GetProjectAccess(ctx, h.db, wsID, projID, p.UserID); err != nil {
		return nil, err
	}
	limit, offset := clampLimitOffset(args.Limit, args.Offset, 30, 100)

	type item struct {
		ID           uuid.UUID  `json:"id"`
		Source       string     `json:"source"`
		Status       string     `json:"status"`
		Title        string     `json:"title"`
		Description  string     `json:"description"`
		Priority     string     `json:"priority"`
		ReporterName string     `json:"reporter_name"`
		IssueID      *uuid.UUID `json:"issue_id"`
		CreatedAt    time.Time  `json:"created_at"`
	}

	rows, err := h.db.Query(ctx, `
		SELECT id, source, status, title, description, priority, reporter_name, issue_id, created_at
		FROM issue_intake
		WHERE workspace_id = $1 AND project_id = $2
		  AND ($3 = '' OR status = $3)
		  AND ($4 = '' OR source = $4)
		ORDER BY created_at DESC
		LIMIT $5 OFFSET $6
	`, wsID, projID, status, source, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]item, 0)
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.Source, &it.Status, &it.Title, &it.Description, &it.Priority, &it.ReporterName, &it.IssueID, &it.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "limit": limit, "offset": offset}, nil
}

func (h *Handler) toolAcceptIntake(ctx context.Context, p auth.Principal, rawArgs json.RawMessage) (any, error) {
	if err := h.ensureCollabDB(); err != nil {
		return nil, err
	}
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		ProjectID   string `json:"project_id"`
		IntakeID    string `json:"intake_id"`
		StateID     string `json:"state_id"`
		AssigneeID  string `json:"assignee_id"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	projID, err := parseRequiredUUID("project_id", args.ProjectID)
	if err != nil {
		return nil, err
	}
	intakeID, err := parseRequiredUUID("intake_id", args.IntakeID)
	if err != nil {
		return nil, err
	}
	stateIDOverride, err := parseOptionalUUID("state_id", args.StateID)
	if err != nil {
		return nil, err
	}
	assigneeOverride, err := parseOptionalUUID("assignee_id", args.AssigneeID)
	if err != nil {
		return nil, err
	}

	access, err := auth.GetProjectAccess(ctx, h.db, wsID, projID, p.UserID)
	if err != nil {
		return nil, err
	}
	if !access.CanWrite {
		return nil, httpx.Forbidden("FORBIDDEN", "insufficient permissions to accept intake items")
	}

	if assigneeOverride != nil {
		var isActiveMember bool
		if err := h.db.QueryRow(ctx, activeWorkspaceMemberSQL, wsID, *assigneeOverride).Scan(&isActiveMember); err != nil {
			return nil, err
		}
		if !isActiveMember {
			return nil, newInvalidParams("assignee_id must be an active member of this workspace")
		}
		if _, err := auth.GetProjectAccess(ctx, h.db, wsID, projID, *assigneeOverride); err != nil {
			return nil, newInvalidParams("assignee_id must have access to this project")
		}
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		status, title, desc, priority string
		reporterID                    *uuid.UUID
		formID                        *uuid.UUID
	)
	err = tx.QueryRow(ctx, `
		SELECT status, title, description, priority, reporter_id, form_id
		FROM issue_intake
		WHERE id = $1 AND project_id = $2 AND workspace_id = $3
		FOR UPDATE
	`, intakeID, projID, wsID).Scan(&status, &title, &desc, &priority, &reporterID, &formID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.NotFound("intake item not found")
		}
		return nil, err
	}
	if status != "pending" && status != "snoozed" {
		return nil, httpx.Conflict("INVALID_TRANSITION", "only pending or snoozed intake items can be accepted")
	}

	var (
		formStateID       *uuid.UUID
		formDefaultLabels []uuid.UUID
	)
	if formID != nil {
		_ = tx.QueryRow(ctx, `
			SELECT default_state_id, default_label_ids
			FROM project_intake_forms
			WHERE id = $1 AND project_id = $2
		`, *formID, projID).Scan(&formStateID, &formDefaultLabels)
	}

	var stateID uuid.UUID
	if stateIDOverride != nil {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM states WHERE id = $1 AND project_id = $2)`, *stateIDOverride, projID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, newInvalidParams("state_id not found in project")
		}
		stateID = *stateIDOverride
	} else {
		if formStateID != nil {
			_ = tx.QueryRow(ctx, `SELECT id FROM states WHERE id = $1 AND project_id = $2`, *formStateID, projID).Scan(&stateID)
		}
		if stateID == uuid.Nil {
			err = tx.QueryRow(ctx, `
				SELECT id FROM states WHERE project_id = $1 ORDER BY is_default DESC, position COLLATE "C" ASC LIMIT 1
			`, projID).Scan(&stateID)
			if err != nil {
				return nil, fmt.Errorf("resolve default state: %w", err)
			}
		}
	}

	var maxPos string
	if err := tx.QueryRow(ctx, maxIssuePositionSQL, projID, stateID).Scan(&maxPos); err != nil {
		return nil, err
	}
	position := issue.PositionBetween(maxPos, "")

	var seqID int
	var projIdent string
	if err := tx.QueryRow(ctx, `
		UPDATE projects SET issue_counter = issue_counter + 1, updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
		RETURNING issue_counter, identifier
	`, projID, wsID).Scan(&seqID, &projIdent); err != nil {
		return nil, err
	}

	issueID := id.New()
	issueIdent := fmt.Sprintf("%s-%d", projIdent, seqID)
	effReporter := p.UserID
	if reporterID != nil {
		effReporter = *reporterID
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO issues (id, workspace_id, project_id, sequence_id, identifier, title, description, state_id, priority, assignee_id, reporter_id, position)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`, issueID, wsID, projID, seqID, issueIdent, title, desc, stateID, priority, assigneeOverride, effReporter, position); err != nil {
		return nil, err
	}

	labelsToAttach := dedupeUUIDs(formDefaultLabels)
	if len(labelsToAttach) > maxIntakeLabelIDs {
		labelsToAttach = labelsToAttach[:maxIntakeLabelIDs]
	}
	if len(labelsToAttach) > 0 {
		if _, err := tx.Exec(ctx, `
			INSERT INTO issue_labels (issue_id, label_id)
			SELECT $1, l.id FROM labels l
			WHERE l.project_id = $2 AND l.id = ANY($3)
			ON CONFLICT DO NOTHING
		`, issueID, projID, labelsToAttach); err != nil {
			return nil, err
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE issue_intake
		SET status = 'accepted', issue_id = $1, reviewed_by = $2, reviewed_at = NOW(), snoozed_until = NULL, updated_at = NOW()
		WHERE id = $3 AND project_id = $4 AND workspace_id = $5
	`, issueID, p.UserID, intakeID, projID, wsID); err != nil {
		return nil, err
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO issue_activities (id, issue_id, actor_id, action, field, new_value)
		VALUES ($1, $2, $3, 'created', 'intake', to_jsonb($4::text))
	`, id.New(), issueID, p.UserID, intakeID.String()); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	if h.broker != nil {
		h.broker.Publish(ctx, realtime.Event{
			Type:        "issue.created",
			WorkspaceID: wsID,
			ProjectID:   &projID,
			EntityID:    &issueID,
		})
		h.broker.Publish(ctx, realtime.Event{
			Type:        "intake.updated",
			WorkspaceID: wsID,
			ProjectID:   &projID,
			EntityID:    &intakeID,
		})
	}
	return map[string]any{"intake_id": intakeID, "issue_id": issueID, "identifier": issueIdent, "status": "accepted"}, nil
}

func (h *Handler) toolListMyIssues(ctx context.Context, p auth.Principal, rawArgs json.RawMessage) (any, error) {
	if err := h.ensureCollabDB(); err != nil {
		return nil, err
	}
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		Scope       string `json:"scope"`
		StateGroup  string `json:"state_group"`
		Priority    string `json:"priority"`
		ProjectID   string `json:"project_id"`
		Limit       int    `json:"limit"`
		Offset      int    `json:"offset"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	projFilter, err := parseOptionalUUID("project_id", args.ProjectID)
	if err != nil {
		return nil, err
	}
	scope, stateGroup, priority, err := validateMyIssuesFilters(args.Scope, args.StateGroup, args.Priority)
	if err != nil {
		return nil, err
	}
	accessible, allProjects, _, err := auth.AccessibleProjectIDs(ctx, h.db, wsID, p.UserID)
	if err != nil {
		return nil, err
	}
	if projFilter != nil {
		if _, err := auth.GetProjectAccess(ctx, h.db, wsID, *projFilter, p.UserID); err != nil {
			return nil, err
		}
	}
	limit, offset := clampLimitOffset(args.Limit, args.Offset, 30, 100)
	allowedPIDs := make([]uuid.UUID, 0, len(accessible))
	for pid := range accessible {
		allowedPIDs = append(allowedPIDs, pid)
	}
	if !allProjects && len(allowedPIDs) == 0 {
		return map[string]any{"items": []any{}, "limit": limit, "offset": offset}, nil
	}

	type issueRow struct {
		ID         uuid.UUID `json:"id"`
		ProjectID  uuid.UUID `json:"project_id"`
		Identifier string    `json:"identifier"`
		Title      string    `json:"title"`
		Priority   string    `json:"priority"`
		StateName  string    `json:"state_name"`
		StateGroup string    `json:"state_group"`
		DueDate    *string   `json:"due_date"`
		UpdatedAt  time.Time `json:"updated_at"`
	}

	rows, err := h.db.Query(ctx, `
		SELECT i.id, i.project_id, i.identifier, i.title, i.priority,
		       s.name, s.state_group, TO_CHAR(i.due_date, 'YYYY-MM-DD'), i.updated_at
		FROM issues i
		JOIN states s ON s.id = i.state_id
		WHERE i.workspace_id = $1
		  AND ($2::boolean = TRUE OR i.project_id = ANY($3::uuid[]))
		  AND ($4::uuid IS NULL OR i.project_id = $4::uuid)
		  AND ($5 = '' OR s.state_group = $5)
		  AND ($6 = '' OR i.priority = $6)
		  AND (
			($7 = 'assigned' AND i.assignee_id = $8)
			OR ($7 = 'created' AND i.reporter_id = $8)
			OR ($7 = 'subscribed' AND EXISTS(SELECT 1 FROM issue_watchers w WHERE w.issue_id = i.id AND w.user_id = $8))
			OR ($7 = 'all' AND (i.assignee_id = $8 OR i.reporter_id = $8 OR EXISTS(SELECT 1 FROM issue_watchers w WHERE w.issue_id = i.id AND w.user_id = $8)))
		  )
		ORDER BY i.updated_at DESC
		LIMIT $9 OFFSET $10
	`, wsID, allProjects, allowedPIDs, projFilter, stateGroup, priority, scope, p.UserID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]issueRow, 0)
	for rows.Next() {
		var r issueRow
		if err := rows.Scan(&r.ID, &r.ProjectID, &r.Identifier, &r.Title, &r.Priority, &r.StateName, &r.StateGroup, &r.DueDate, &r.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "scope": scope, "limit": limit, "offset": offset}, nil
}

func (h *Handler) toolGetProjectInsights(ctx context.Context, p auth.Principal, rawArgs json.RawMessage) (any, error) {
	if err := h.ensureCollabDB(); err != nil {
		return nil, err
	}
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		ProjectID   string `json:"project_id"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	projID, err := parseRequiredUUID("project_id", args.ProjectID)
	if err != nil {
		return nil, err
	}
	if _, err := auth.GetProjectAccess(ctx, h.db, wsID, projID, p.UserID); err != nil {
		return nil, err
	}

	var total, open, completed, overdue, blocked int64
	var avgLead float64
	if err := h.db.QueryRow(ctx, `
		SELECT COUNT(*)::bigint,
		       COUNT(*) FILTER (WHERE s.state_group NOT IN ('completed', 'cancelled'))::bigint,
		       COUNT(*) FILTER (WHERE s.state_group = 'completed')::bigint,
		       COUNT(*) FILTER (WHERE s.state_group NOT IN ('completed', 'cancelled') AND i.due_date IS NOT NULL AND i.due_date < CURRENT_DATE)::bigint,
		       COALESCE(AVG(EXTRACT(EPOCH FROM (i.updated_at - i.created_at)) / 3600.0) FILTER (WHERE s.state_group = 'completed'), 0)::float8
		FROM issues i
		JOIN states s ON s.id = i.state_id
		WHERE i.workspace_id = $1 AND i.project_id = $2
	`, wsID, projID).Scan(&total, &open, &completed, &overdue, &avgLead); err != nil {
		return nil, err
	}

	if err := h.db.QueryRow(ctx, `
		SELECT COUNT(DISTINCT i.id)::bigint
		FROM issues i
		JOIN states s ON s.id = i.state_id
		WHERE i.workspace_id = $1 AND i.project_id = $2
		  AND s.state_group NOT IN ('completed', 'cancelled')
		  AND (
			EXISTS (SELECT 1 FROM issue_relations r WHERE r.source_issue_id = i.id AND r.relation_type = 'blocked_by')
			OR EXISTS (SELECT 1 FROM issue_relations r WHERE r.target_issue_id = i.id AND r.relation_type = 'blocks')
		  )
	`, wsID, projID).Scan(&blocked); err != nil {
		return nil, err
	}

	stateDist := make(map[string]int64)
	sRows, err := h.db.Query(ctx, `
		SELECT s.state_group, COUNT(i.id)::bigint
		FROM states s
		LEFT JOIN issues i ON i.state_id = s.id AND i.project_id = $1
		WHERE s.project_id = $1
		GROUP BY s.state_group
	`, projID)
	if err != nil {
		return nil, err
	}
	defer sRows.Close()
	for sRows.Next() {
		var k string
		var c int64
		if err := sRows.Scan(&k, &c); err != nil {
			return nil, err
		}
		stateDist[k] = c
	}
	if err := sRows.Err(); err != nil {
		return nil, err
	}

	priorityDist := make(map[string]int64)
	pRows, err := h.db.Query(ctx, `
		SELECT priority, COUNT(*)::bigint
		FROM issues
		WHERE workspace_id = $1 AND project_id = $2
		GROUP BY priority
	`, wsID, projID)
	if err != nil {
		return nil, err
	}
	defer pRows.Close()
	for pRows.Next() {
		var k string
		var c int64
		if err := pRows.Scan(&k, &c); err != nil {
			return nil, err
		}
		priorityDist[k] = c
	}
	if err := pRows.Err(); err != nil {
		return nil, err
	}

	return map[string]any{
		"project_id":            projID,
		"total_issues":          total,
		"open_issues":           open,
		"completed_issues":      completed,
		"overdue_count":         overdue,
		"blocked_count":         blocked,
		"avg_lead_time_hours":   math.Round(avgLead*100) / 100,
		"state_distribution":    stateDist,
		"priority_distribution": priorityDist,
	}, nil
}

func (h *Handler) toolListPageBacklinks(ctx context.Context, p auth.Principal, rawArgs json.RawMessage) (any, error) {
	if err := h.ensureCollabDB(); err != nil {
		return nil, err
	}
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		PageID      string `json:"page_id"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	pageID, err := parseRequiredUUID("page_id", args.PageID)
	if err != nil {
		return nil, err
	}
	accessible, allProjects, wsRole, err := auth.AccessibleProjectIDs(ctx, h.db, wsID, p.UserID)
	if err != nil {
		return nil, err
	}

	var targetProjID *uuid.UUID
	err = h.db.QueryRow(ctx, `
		SELECT project_id FROM pages WHERE id = $1 AND workspace_id = $2
	`, pageID, wsID).Scan(&targetProjID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.NotFound("page not found")
		}
		return nil, err
	}
	if targetProjID != nil {
		if _, err := auth.GetProjectAccess(ctx, h.db, wsID, *targetProjID, p.UserID); err != nil {
			return nil, err
		}
	} else if wsRole == auth.RoleGuest {
		return nil, httpx.NotFound("page not found")
	}

	allowedPIDs := make([]uuid.UUID, 0, len(accessible))
	for pid := range accessible {
		allowedPIDs = append(allowedPIDs, pid)
	}

	type backlink struct {
		PageID    uuid.UUID  `json:"page_id"`
		ProjectID *uuid.UUID `json:"project_id"`
		Title     string     `json:"title"`
		CreatedAt time.Time  `json:"created_at"`
	}

	rows, err := h.db.Query(ctx, `
		SELECT pg.id, pg.project_id, pg.title, pl.created_at
		FROM page_links pl
		JOIN pages pg ON pg.id = pl.source_page_id
		WHERE pl.workspace_id = $1 AND pl.target_type = 'page' AND pl.target_id = $2
		  AND (
			$3::boolean = TRUE
			OR (pg.project_id IS NULL AND $4 <> 'guest')
			OR pg.project_id = ANY($5::uuid[])
		  )
		ORDER BY pl.created_at DESC
	`, wsID, pageID, allProjects, wsRole, allowedPIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]backlink, 0)
	for rows.Next() {
		var b backlink
		if err := rows.Scan(&b.PageID, &b.ProjectID, &b.Title, &b.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"page_id": pageID, "backlinks": items}, nil
}

func (h *Handler) toolListEntityLinks(ctx context.Context, p auth.Principal, rawArgs json.RawMessage) (any, error) {
	if err := h.ensureCollabDB(); err != nil {
		return nil, err
	}
	var args struct {
		WorkspaceID string `json:"workspace_id"`
		ProjectID   string `json:"project_id"`
		IssueID     string `json:"issue_id"`
	}
	if err := decodeStrictJSON(rawArgs, &args); err != nil {
		return nil, newInvalidParams("invalid arguments: " + err.Error())
	}
	wsID, err := parseRequiredUUID("workspace_id", args.WorkspaceID)
	if err != nil {
		return nil, err
	}
	projID, err := parseRequiredUUID("project_id", args.ProjectID)
	if err != nil {
		return nil, err
	}
	issueID, err := parseRequiredUUID("issue_id", args.IssueID)
	if err != nil {
		return nil, err
	}
	access, err := auth.GetProjectAccess(ctx, h.db, wsID, projID, p.UserID)
	if err != nil {
		return nil, err
	}

	var exists bool
	if err := h.db.QueryRow(ctx, `
		SELECT EXISTS(SELECT 1 FROM issues WHERE id = $1 AND project_id = $2 AND workspace_id = $3)
	`, issueID, projID, wsID).Scan(&exists); err != nil {
		return nil, err
	}
	if !exists {
		return nil, httpx.NotFound("issue not found")
	}

	type linkItem = entityLinkItem

	rows, err := h.db.Query(ctx, `
		SELECT id, entity_type, entity_id, label, created_at
		FROM issue_entity_links
		WHERE workspace_id = $1 AND project_id = $2 AND issue_id = $3
		ORDER BY created_at DESC
	`, wsID, projID, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	accessible, allProjects, wsRole, err := auth.AccessibleProjectIDs(ctx, h.db, wsID, p.UserID)
	if err != nil {
		return nil, err
	}

	items := make([]linkItem, 0)
	for rows.Next() {
		var it linkItem
		if err := rows.Scan(&it.ID, &it.EntityType, &it.EntityID, &it.Label, &it.CreatedAt); err != nil {
			return nil, err
		}
		if access.WorkspaceRole == auth.RoleGuest && it.EntityType != "page" {
			continue
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	if !auth.IsWorkspaceManager(wsRole) && len(items) > 0 {
		allowed, err := h.allowedComputeLinkTargets(ctx, wsID, p.UserID, items)
		if err != nil {
			return nil, err
		}
		items = filterComputeLinks(items, allowed)
	}

	if !allProjects && len(items) > 0 {
		pageIDs := make([]uuid.UUID, 0)
		for _, it := range items {
			if it.EntityType == "page" {
				pageIDs = append(pageIDs, it.EntityID)
			}
		}
		if len(pageIDs) > 0 {
			allowedPages := make(map[uuid.UUID]struct{}, len(pageIDs))
			pRows, err := h.db.Query(ctx, `
				SELECT id, project_id FROM pages WHERE workspace_id = $1 AND id = ANY($2::uuid[])
			`, wsID, pageIDs)
			if err != nil {
				return nil, err
			}
			defer pRows.Close()
			for pRows.Next() {
				var pid uuid.UUID
				var proj *uuid.UUID
				if err := pRows.Scan(&pid, &proj); err != nil {
					return nil, err
				}
				if proj == nil {
					if wsRole != auth.RoleGuest {
						allowedPages[pid] = struct{}{}
					}
					continue
				}
				if _, ok := accessible[*proj]; ok {
					allowedPages[pid] = struct{}{}
				}
			}
			if err := pRows.Err(); err != nil {
				return nil, err
			}
			filtered := make([]linkItem, 0, len(items))
			for _, it := range items {
				if it.EntityType == "page" {
					if _, ok := allowedPages[it.EntityID]; !ok {
						continue
					}
				}
				filtered = append(filtered, it)
			}
			items = filtered
		}
	}
	return map[string]any{"issue_id": issueID, "links": items}, nil
}
