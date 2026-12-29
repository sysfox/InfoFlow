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
)

func (h *Handler) recordAudit(ctx context.Context, wsID uuid.UUID, nodeID *uuid.UUID, actorUserID *uuid.UUID, action, target string, details map[string]any, sourceIP string) {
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

// ListAuditLogs returns paginated node audit events for a workspace.
func (h *Handler) ListAuditLogs(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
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

	var total int64
	if err := h.db.QueryRow(r.Context(), `
		SELECT COUNT(*)
		FROM node_audit_logs l
		WHERE l.workspace_id = $1
		  AND ($2::uuid IS NULL OR l.node_id = $2)
		  AND ($3 = '' OR l.action ILIKE '%' || $3 || '%' ESCAPE '\')
	`, wsID, nodeID, actionFilter).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT l.id, l.workspace_id, l.node_id, COALESCE(n.name, ''),
		       l.actor_user_id, COALESCE(u.name, ''), l.action, l.target,
		       l.details, l.source_ip, l.created_at
		FROM node_audit_logs l
		LEFT JOIN nodes n ON n.id = l.node_id
		LEFT JOIN users u ON u.id = l.actor_user_id
		WHERE l.workspace_id = $1
		  AND ($2::uuid IS NULL OR l.node_id = $2)
		  AND ($3 = '' OR l.action ILIKE '%' || $3 || '%' ESCAPE '\')
		ORDER BY l.created_at DESC
		LIMIT $4 OFFSET $5
	`, wsID, nodeID, actionFilter, limit, offset)
	if err != nil {
		httpx.WriteError(w, err)
		return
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
			httpx.WriteError(w, scanErr)
			return
		}
		if len(rawDetails) > 0 {
			_ = json.Unmarshal(rawDetails, &it.Details)
		}
		if it.Details == nil {
			it.Details = map[string]any{}
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteList(w, http.StatusOK, items, total, limit, offset)
}
