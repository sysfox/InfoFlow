package workspace

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/realtime"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
	"github.com/jackc/pgx/v5"
)

const maxHandoffPreviewIssues = 20

// HandoffIssueItem describes an open issue assigned to a member pending removal.
type HandoffIssueItem struct {
	ID          uuid.UUID `json:"id"`
	Identifier  string    `json:"identifier"`
	Title       string    `json:"title"`
	ProjectID   uuid.UUID `json:"project_id"`
	ProjectName string    `json:"project_name"`
	StateName   string    `json:"state_name"`
	Priority    string    `json:"priority"`
}

// HandoffPreviewResponse is returned by GET /workspaces/{wsId}/members/{userId}/handoff-preview.
type HandoffPreviewResponse struct {
	OpenIssueCount int                `json:"open_issue_count"`
	Issues         []HandoffIssueItem `json:"issues"`
}

// HandoffRequest is the JSON body for POST /workspaces/{wsId}/members/{userId}/handoff.
type HandoffRequest struct {
	TargetUserID *uuid.UUID `json:"target_user_id"`
}

// HandoffResponse is returned by POST /workspaces/{wsId}/members/{userId}/handoff.
type HandoffResponse struct {
	FromUserID      uuid.UUID  `json:"from_user_id"`
	TargetUserID    *uuid.UUID `json:"target_user_id"`
	ReassignedCount int64      `json:"reassigned_count"`
}

func validateHandoffTarget(fromUserID uuid.UUID, targetUserID *uuid.UUID) error {
	if targetUserID == nil || *targetUserID == uuid.Nil {
		return httpx.BadRequest("INVALID_TARGET", "target_user_id is required")
	}
	if *targetUserID == fromUserID {
		return httpx.BadRequest("INVALID_TARGET", "target_user_id must be different from the member being removed")
	}
	return nil
}

// HandoffPreview handles GET /api/v1/workspaces/{wsId}/members/{userId}/handoff-preview.
// It returns the count and a bounded sample of open assigned issues across the workspace.
func (h *Handler) HandoffPreview(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetUserID, err := httpx.ParseUUIDParam(r, "userId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	principal := auth.MustPrincipal(r.Context())
	callerRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !auth.IsWorkspaceManager(callerRole) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient workspace permissions"))
		return
	}

	var exists bool
	if err := h.db.QueryRow(r.Context(), `
		SELECT EXISTS(
			SELECT 1 FROM workspace_members WHERE workspace_id = $1 AND user_id = $2
		)
	`, wsID, targetUserID).Scan(&exists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !exists {
		httpx.WriteError(w, httpx.NotFound("member not found"))
		return
	}

	var openCount int
	if err := h.db.QueryRow(r.Context(), `
		SELECT COUNT(*)
		FROM issues i
		JOIN projects p ON p.id = i.project_id
		JOIN states s ON s.id = i.state_id
		WHERE p.workspace_id = $1
		  AND p.is_archived = FALSE
		  AND i.assignee_id = $2
		  AND s.state_group NOT IN ('completed', 'cancelled')
	`, wsID, targetUserID).Scan(&openCount); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT i.id, p.identifier, i.sequence_id, i.title, p.id, p.name, s.name, i.priority
		FROM issues i
		JOIN projects p ON p.id = i.project_id
		JOIN states s ON s.id = i.state_id
		WHERE p.workspace_id = $1
		  AND p.is_archived = FALSE
		  AND i.assignee_id = $2
		  AND s.state_group NOT IN ('completed', 'cancelled')
		ORDER BY i.updated_at DESC
		LIMIT $3
	`, wsID, targetUserID, maxHandoffPreviewIssues)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	issues := []HandoffIssueItem{}
	for rows.Next() {
		var item HandoffIssueItem
		var projIdent string
		var seqID int64
		if err := rows.Scan(
			&item.ID, &projIdent, &seqID, &item.Title,
			&item.ProjectID, &item.ProjectName, &item.StateName, &item.Priority,
		); err != nil {
			httpx.WriteError(w, err)
			return
		}
		item.Identifier = fmt.Sprintf("%s-%d", strings.ToUpper(projIdent), seqID)
		issues = append(issues, item)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, HandoffPreviewResponse{
		OpenIssueCount: openCount,
		Issues:         issues,
	})
}

// HandoffMemberIssues handles POST /api/v1/workspaces/{wsId}/members/{userId}/handoff.
// Atomically reassigns open issues in the workspace from userId to target_user_id.
func (h *Handler) HandoffMemberIssues(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	fromUserID, err := httpx.ParseUUIDParam(r, "userId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req HandoffRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := validateHandoffTarget(fromUserID, req.TargetUserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetUserID := *req.TargetUserID

	principal := auth.MustPrincipal(r.Context())
	callerRole, err := auth.GetWorkspaceRole(r.Context(), h.db, wsID, principal.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !auth.IsWorkspaceManager(callerRole) {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "insufficient workspace permissions"))
		return
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var fromRole string
	if err := tx.QueryRow(r.Context(), `
		SELECT role FROM workspace_members
		WHERE workspace_id = $1 AND user_id = $2
		FOR UPDATE
	`, wsID, fromUserID).Scan(&fromRole); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("member not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if callerRole == auth.RoleAdmin && fromRole == auth.RoleOwner {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "admins cannot hand off workspace owner issues"))
		return
	}

	var targetActive bool
	if err := tx.QueryRow(r.Context(), `
		SELECT u.is_active
		FROM workspace_members wm
		JOIN users u ON u.id = wm.user_id
		WHERE wm.workspace_id = $1 AND wm.user_id = $2
		FOR SHARE
	`, wsID, targetUserID).Scan(&targetActive); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.BadRequest("INVALID_TARGET", "target user is not a member of this workspace"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !targetActive {
		httpx.WriteError(w, httpx.BadRequest("INVALID_TARGET", "target user is inactive"))
		return
	}

	tag, err := tx.Exec(r.Context(), `
		UPDATE issues i
		SET assignee_id = $3, updated_at = NOW()
		FROM projects p, states s
		WHERE i.project_id = p.id
		  AND i.state_id = s.id
		  AND p.workspace_id = $1
		  AND p.is_archived = FALSE
		  AND i.assignee_id = $2
		  AND s.state_group NOT IN ('completed', 'cancelled')
	`, wsID, fromUserID, targetUserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}

	reassigned := tag.RowsAffected()
	if reassigned > 0 && h.broker != nil {
		h.broker.Publish(r.Context(), realtime.Event{
			Type:         "issues.handoff",
			WorkspaceID:  wsID,
			EntityID:     &fromUserID,
			TargetUserID: &targetUserID,
		})
	}

	sysaudit.RecordFromRequest(r, sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryUser,
		Action:      "workspace.member.handoff",
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     fmt.Sprintf("reassigned %d open issues during member handoff", reassigned),
		ActorUserID: &principal.UserID,
		ActorEmail:  principal.Email,
		ActorName:   principal.Name,
		WorkspaceID: &wsID,
		TargetType:  "user",
		TargetID:    fromUserID.String(),
	})

	httpx.WriteJSON(w, http.StatusOK, HandoffResponse{
		FromUserID:      fromUserID,
		TargetUserID:    &targetUserID,
		ReassignedCount: reassigned,
	})
}
