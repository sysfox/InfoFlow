package node

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/sysaudit"
)

func (h *Handler) recordAudit(ctx context.Context, wsID uuid.UUID, nodeID *uuid.UUID, actorUserID *uuid.UUID, action, target string, details map[string]any, sourceIP string) {
	// Mirror node/printer/compute/release audit events into instance-wide system_logs (secret-redacted).
	var wsPtr *uuid.UUID
	if wsID != uuid.Nil {
		wsCopy := wsID
		wsPtr = &wsCopy
	}
	targetType := "node"
	if nodeID != nil {
		targetType = sysaudit.CategoryFromNodeAction(action)
	}
	targetID := ""
	if nodeID != nil {
		targetID = nodeID.String()
	}
	sysaudit.Record(sysaudit.Event{
		Level:       sysaudit.LevelInfo,
		Category:    sysaudit.CategoryFromNodeAction(action),
		Action:      action,
		Outcome:     sysaudit.OutcomeSuccess,
		Message:     action,
		ActorUserID: actorUserID,
		WorkspaceID: wsPtr,
		TargetType:  targetType,
		TargetID:    targetID,
		TargetLabel: target,
		IPAddress:   sourceIP,
		Details:     details,
	})
	if h.db == nil || h.db.ActivePool() == nil {
		return
	}
	if details == nil {
		details = map[string]any{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		raw = []byte("{}")
	}
	_, err = h.db.Exec(ctx, `
		INSERT INTO node_audit_logs (id, workspace_id, node_id, actor_user_id, action, target, details, source_ip)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, id.New(), wsID, nodeID, actorUserID, action, target, raw, sourceIP)
	if err != nil {
		slog.Warn("failed to record node audit log", "action", action, "ws_id", wsID, "err", err)
	}
}

const auditLogsPrivacyPredicate = `($4::boolean OR (LOWER(l.action) NOT LIKE 'compute.%' AND LOWER(l.action) NOT LIKE 'mcp.%') OR l.actor_user_id = $5)`

var listAuditLogsFn = func(h *Handler, ctx context.Context, wsID uuid.UUID, nodeID *uuid.UUID, actionFilter string, includeAllCompute bool, viewerID uuid.UUID, limit, offset int) ([]NodeAuditLogDTO, int64, error) {
	return h.queryAuditLogs(ctx, wsID, nodeID, actionFilter, includeAllCompute, viewerID, limit, offset)
}

func isComputeOrMCPAuditAction(action string) bool {
	lower := strings.ToLower(strings.TrimSpace(action))
	return strings.HasPrefix(lower, "compute.") || strings.HasPrefix(lower, "mcp.")
}

func isAuditLogVisibleTo(item NodeAuditLogDTO, includeAllCompute bool, viewerID uuid.UUID) bool {
	if includeAllCompute || !isComputeOrMCPAuditAction(item.Action) {
		return true
	}
	return item.ActorUserID != nil && *item.ActorUserID == viewerID
}

// ListAuditLogs returns paginated node audit events for a workspace.
// Compute and MCP audit records are restricted to workspace owner/admin or the acting user.
func (h *Handler) ListAuditLogs(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	role, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	limit, offset := httpx.ParsePagination(r, 50, 200)
	nodeFilter := r.URL.Query().Get("node_id")
	actionFilter := escapeILIKE(strings.TrimSpace(r.URL.Query().Get("action")))

	var nodeID *uuid.UUID
	if nodeFilter != "" {
		parsed, pErr := id.Parse(nodeFilter)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid node_id filter"))
			return
		}
		nodeID = &parsed
	}

	includeAllCompute := role == auth.RoleOwner || role == auth.RoleAdmin
	items, total, err := listAuditLogsFn(h, r.Context(), wsID, nodeID, actionFilter, includeAllCompute, p.UserID, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteList(w, http.StatusOK, items, total, limit, offset)
}

func (h *Handler) queryAuditLogs(ctx context.Context, wsID uuid.UUID, nodeID *uuid.UUID, actionFilter string, includeAllCompute bool, viewerID uuid.UUID, limit, offset int) ([]NodeAuditLogDTO, int64, error) {
	var total int64
	if err := h.db.QueryRow(ctx, `
		SELECT COUNT(*)
		FROM node_audit_logs l
		WHERE l.workspace_id = $1
		  AND ($2::uuid IS NULL OR l.node_id = $2)
		  AND ($3 = '' OR l.action ILIKE '%' || $3 || '%' ESCAPE '\')
		  AND `+auditLogsPrivacyPredicate+`
	`, wsID, nodeID, actionFilter, includeAllCompute, viewerID).Scan(&total); err != nil {
		return nil, 0, err
	}

	rows, err := h.db.Query(ctx, `
		SELECT l.id, l.workspace_id, l.node_id, COALESCE(n.name, ''),
		       l.actor_user_id, COALESCE(u.name, ''), l.action, l.target,
		       l.details, l.source_ip, l.created_at
		FROM node_audit_logs l
		LEFT JOIN nodes n ON n.id = l.node_id
		LEFT JOIN users u ON u.id = l.actor_user_id
		WHERE l.workspace_id = $1
		  AND ($2::uuid IS NULL OR l.node_id = $2)
		  AND ($3 = '' OR l.action ILIKE '%' || $3 || '%' ESCAPE '\')
		  AND `+auditLogsPrivacyPredicate+`
		ORDER BY l.created_at DESC
		LIMIT $6 OFFSET $7
	`, wsID, nodeID, actionFilter, includeAllCompute, viewerID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	items := make([]NodeAuditLogDTO, 0)
	for rows.Next() {
		var it NodeAuditLogDTO
		var rawDetails []byte
		if scanErr := rows.Scan(
			&it.ID, &it.WorkspaceID, &it.NodeID, &it.NodeName,
			&it.ActorUserID, &it.ActorName, &it.Action, &it.Target,
			&rawDetails, &it.SourceIP, &it.CreatedAt,
		); scanErr != nil {
			return nil, 0, scanErr
		}
		if len(rawDetails) > 0 {
			_ = json.Unmarshal(rawDetails, &it.Details)
		}
		if it.Details == nil {
			it.Details = map[string]any{}
		}
		if isAuditLogVisibleTo(it, includeAllCompute, viewerID) {
			items = append(items, it)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}
