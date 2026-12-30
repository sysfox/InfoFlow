package compute

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const grantNodeMemberInsertSQL = `
	INSERT INTO compute_node_members (id, workspace_id, node_id, user_id, granted_by)
	VALUES ($1, $2, $3, $4, $5)
	ON CONFLICT (workspace_id, node_id, user_id) DO NOTHING
`

const grantNodeMemberSelectSQL = `
	SELECT m.id, m.workspace_id, m.node_id, m.user_id,
	       u.name, u.email, u.avatar_color,
	       u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
	       m.granted_by, m.created_at
	FROM compute_node_members m
	JOIN users u ON u.id = m.user_id
	WHERE m.workspace_id = $1 AND m.node_id = $2 AND m.user_id = $3
`

type txQuerier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func grantNodeMemberInTx(ctx context.Context, tx txQuerier, wsID, nodeID, userID, actorID uuid.UUID) (ComputeNodeMemberDTO, bool, error) {
	return grantNodeMemberInTxWithAvatar(ctx, tx, wsID, nodeID, userID, actorID, nil, "")
}

func grantNodeMemberInTxWithAvatar(ctx context.Context, tx txQuerier, wsID, nodeID, userID, actorID uuid.UUID, svc storage.Service, signingSecret string) (ComputeNodeMemberDTO, bool, error) {
	tag, err := tx.Exec(ctx, grantNodeMemberInsertSQL, id.New(), wsID, nodeID, userID, actorID)
	if err != nil {
		return ComputeNodeMemberDTO{}, false, err
	}
	created := tag.RowsAffected() > 0

	var dto ComputeNodeMemberDTO
	var avBackend, avBucket, avKey, avCT string
	err = tx.QueryRow(ctx, grantNodeMemberSelectSQL, wsID, nodeID, userID).Scan(
		&dto.ID, &dto.WorkspaceID, &dto.NodeID, &dto.UserID,
		&dto.UserName, &dto.UserEmail, &dto.AvatarColor,
		&avBackend, &avBucket, &avKey, &avCT,
		&dto.GrantedBy, &dto.CreatedAt,
	)
	if err != nil {
		return ComputeNodeMemberDTO{}, false, err
	}
	dto.AvatarURL = storage.ResolveAvatarURL(ctx, svc, signingSecret, dto.UserID, avBackend, avBucket, avKey, avCT)
	return dto, created, nil
}

type grantNodeMemberRequest struct {
	UserID uuid.UUID `json:"user_id"`
}

// ListNodeMembers returns workspace members explicitly authorized for a compute node (workspace owner/admin + SessionOnly).
func (h *Handler) ListNodeMembers(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := h.requireWorkspaceAdminSession(r.Context(), wsID, p); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := loadBindingFn(r.Context(), h.db, wsID, nodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT m.id, m.workspace_id, m.node_id, m.user_id,
		       u.name, u.email, u.avatar_color,
		       u.avatar_storage_backend, u.avatar_storage_bucket, u.avatar_storage_key, u.avatar_content_type,
		       m.granted_by, m.created_at
		FROM compute_node_members m
		JOIN users u ON u.id = m.user_id
		WHERE m.workspace_id = $1 AND m.node_id = $2
		ORDER BY m.created_at ASC
	`, wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]ComputeNodeMemberDTO, 0)
	for rows.Next() {
		var dto ComputeNodeMemberDTO
		var avBackend, avBucket, avKey, avCT string
		if scanErr := rows.Scan(
			&dto.ID, &dto.WorkspaceID, &dto.NodeID, &dto.UserID,
			&dto.UserName, &dto.UserEmail, &dto.AvatarColor,
			&avBackend, &avBucket, &avKey, &avCT,
			&dto.GrantedBy, &dto.CreatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		dto.AvatarURL = storage.ResolveAvatarURL(r.Context(), h.storage, h.signingSecret, dto.UserID, avBackend, avBucket, avKey, avCT)
		items = append(items, dto)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, items, int64(len(items)), len(items), 0)
}

// GrantNodeMember authorizes a non-guest workspace member to access a compute node (workspace owner/admin + SessionOnly).
func (h *Handler) GrantNodeMember(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := h.requireWorkspaceAdminSession(r.Context(), wsID, p); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req grantNodeMemberRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.UserID == uuid.Nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_USER_ID", "user_id is required"))
		return
	}

	binding, err := loadBindingFn(r.Context(), h.db, wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var memberRole string
	var isActive bool
	err = h.db.QueryRow(r.Context(), `
		SELECT wm.role, u.is_active
		FROM workspace_members wm
		JOIN users u ON u.id = wm.user_id
		WHERE wm.workspace_id = $1 AND wm.user_id = $2
	`, wsID, req.UserID).Scan(&memberRole, &isActive)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("user is not a member of this workspace"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if !isActive {
		httpx.WriteError(w, httpx.Forbidden("USER_DISABLED", "cannot grant compute access to a disabled user"))
		return
	}
	if memberRole == auth.RoleGuest {
		httpx.WriteError(w, httpx.Forbidden("GUEST_NOT_ALLOWED", "guests cannot be granted compute node access"))
		return
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	dto, created, err := grantNodeMemberInTxWithAvatar(ctx, tx, wsID, nodeID, req.UserID, p.UserID, h.storage, h.signingSecret)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if created {
		targetUID := req.UserID
		h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "compute.member.grant", binding.NodeName, map[string]any{
			"target_user_id": req.UserID.String(),
		}, httpx.ClientIP(r))
		h.publishEvent(r.Context(), wsID, "compute.member.updated", nodeID, &targetUID)
		httpx.WriteJSON(w, http.StatusCreated, dto)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto)
}

// RevokeNodeMember revokes a member's access grant for a compute node (workspace owner/admin + SessionOnly).
func (h *Handler) RevokeNodeMember(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	targetUserID, err := httpx.ParseUUIDParam(r, "userId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := h.requireWorkspaceAdminSession(r.Context(), wsID, p); err != nil {
		httpx.WriteError(w, err)
		return
	}
	binding, err := loadBindingFn(r.Context(), h.db, wsID, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM compute_node_members
		WHERE workspace_id = $1 AND node_id = $2 AND user_id = $3
	`, wsID, nodeID, targetUserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("compute node member grant not found"))
		return
	}

	h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "compute.member.revoke", binding.NodeName, map[string]any{
		"target_user_id": targetUserID.String(),
	}, httpx.ClientIP(r))
	h.publishEvent(r.Context(), wsID, "compute.member.updated", nodeID, &targetUserID)

	w.WriteHeader(http.StatusNoContent)
}
