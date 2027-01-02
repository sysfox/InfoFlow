package node

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/jackc/pgx/v5"
)

type createAuthCodeRequest struct {
	Label      string `json:"label"`
	NodeGroup  string `json:"node_group"`
	NodeKind   string `json:"node_kind"`
	MaxUses    int    `json:"max_uses"`
	ExpiresInH int    `json:"expires_in_hours"`
}

func normalizeNodeKind(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case NodeKindCompute:
		return NodeKindCompute
	case "", NodeKindGateway:
		return NodeKindGateway
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

// CreateAuthCode issues a new authorization code required to enroll Linux sub-nodes.
// Plaintext code is returned exactly once; only its SHA-256 hash is persisted.
func (h *Handler) CreateAuthCode(w http.ResponseWriter, r *http.Request) {
	httpx.SetNoStore(w)
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req createAuthCodeRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	req.Label = strings.TrimSpace(req.Label)
	if req.Label == "" || len(req.Label) > 120 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_LABEL", "label must be between 1 and 120 characters"))
		return
	}
	req.NodeGroup = strings.TrimSpace(req.NodeGroup)
	if req.NodeGroup == "" {
		req.NodeGroup = "default"
	}
	if len(req.NodeGroup) > 64 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_GROUP", "node_group must be at most 64 characters"))
		return
	}
	req.NodeKind = normalizeNodeKind(req.NodeKind)
	if req.NodeKind != NodeKindGateway && req.NodeKind != NodeKindCompute {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NODE_KIND", "node_kind must be 'gateway' or 'compute'"))
		return
	}
	if req.MaxUses <= 0 {
		req.MaxUses = 1
	}
	if req.MaxUses > 10000 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_MAX_USES", "max_uses must be between 1 and 10000"))
		return
	}
	if req.ExpiresInH <= 0 {
		req.ExpiresInH = 24
	}
	if req.ExpiresInH > 24*365 {
		httpx.WriteError(w, httpx.BadRequest("INVALID_EXPIRY", "expires_in_hours must be at most 8760 (1 year)"))
		return
	}

	rawCode, codeHash, err := auth.GenerateOpaqueToken(AuthCodePrefix)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	prefix := rawCode
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}

	codeID := id.New()
	expiresAt := time.Now().UTC().Add(time.Duration(req.ExpiresInH) * time.Hour)

	var dto NodeAuthCodeDTO
	err = h.db.QueryRow(r.Context(), `
		INSERT INTO node_auth_codes (id, workspace_id, label, code_prefix, code_hash, node_group, node_kind, max_uses, expires_at, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id, workspace_id, label, code_prefix, node_group, node_kind, max_uses, used_count, expires_at, revoked_at, created_by, created_at
	`, codeID, wsID, req.Label, prefix, codeHash, req.NodeGroup, req.NodeKind, req.MaxUses, expiresAt, p.UserID).Scan(
		&dto.ID, &dto.WorkspaceID, &dto.Label, &dto.CodePrefix, &dto.NodeGroup, &dto.NodeKind,
		&dto.MaxUses, &dto.UsedCount, &dto.ExpiresAt, &dto.RevokedAt, &dto.CreatedBy, &dto.CreatedAt,
	)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "auth_code.create", req.Label, map[string]any{
		"code_id":     dto.ID.String(),
		"code_prefix": dto.CodePrefix,
		"max_uses":    dto.MaxUses,
		"node_group":  dto.NodeGroup,
		"node_kind":   dto.NodeKind,
		"expires_at":  dto.ExpiresAt,
	}, httpx.ClientIP(r))

	masterURL := h.resolvePublicURL(r)
	resp := map[string]any{
		"auth_code": dto,
		"code":      rawCode,
	}
	if dto.NodeKind == NodeKindCompute {
		linuxGuided := "curl -fsSL " + masterURL + "/api/v1/agent/install-compute.sh | bash"
		linuxHeadless := "curl -fsSL " + masterURL + "/api/v1/agent/install-compute.sh | INFOFLOW_AUTH_CODE='" + rawCode + "' bash -s -- --master " + masterURL + " --yes"
		winCmd := "$env:INFOFLOW_AUTH_CODE='" + rawCode + "'; $env:INFOFLOW_MASTER='" + masterURL + "'; irm " + masterURL + "/api/v1/agent/install-compute.ps1 | iex"
		resp["install_cmd_guided"] = linuxGuided
		resp["install_cmd_headless"] = linuxHeadless
		resp["install_cmd_linux"] = linuxHeadless
		resp["install_cmd_windows"] = winCmd
	} else {
		resp["install_cmd_guided"] = "curl -fsSL " + masterURL + "/api/v1/agent/install.sh | sudo bash"
		resp["install_cmd_headless"] = "curl -fsSL " + masterURL + "/api/v1/agent/install.sh | sudo INFOFLOW_AUTH_CODE='" + rawCode + "' bash -s -- --master " + masterURL + " --yes"
	}
	httpx.WriteJSON(w, http.StatusCreated, resp)
}

var listAuthCodesFn = (*Handler).queryAuthCodes

// ListAuthCodes returns all authorization codes in a workspace (without secrets).
// Restricted to workspace owner/admin roles.
func (h *Handler) ListAuthCodes(w http.ResponseWriter, r *http.Request) {
	httpx.SetNoStore(w)
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	list, err := listAuthCodesFn(h, r.Context(), wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, list, int64(len(list)), len(list), 0)
}

func (h *Handler) queryAuthCodes(ctx context.Context, wsID uuid.UUID) ([]NodeAuthCodeDTO, error) {
	rows, err := h.db.Query(ctx, `
		SELECT id, workspace_id, label, code_prefix, node_group, node_kind, max_uses, used_count, expires_at, revoked_at, created_by, created_at
		FROM node_auth_codes
		WHERE workspace_id = $1
		ORDER BY created_at DESC
	`, wsID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]NodeAuthCodeDTO, 0)
	for rows.Next() {
		var dto NodeAuthCodeDTO
		if scanErr := rows.Scan(
			&dto.ID, &dto.WorkspaceID, &dto.Label, &dto.CodePrefix, &dto.NodeGroup, &dto.NodeKind,
			&dto.MaxUses, &dto.UsedCount, &dto.ExpiresAt, &dto.RevokedAt, &dto.CreatedBy, &dto.CreatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		dto.NodeKind = normalizeNodeKind(dto.NodeKind)
		list = append(list, dto)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return list, nil
}

// DeleteAuthCode permanently deletes an authorization code record (active, expired,
// exhausted, or previously revoked) so it can no longer be used for future enrollments.
// Enrolled nodes are unaffected because nodes.auth_code_id uses ON DELETE SET NULL.
func (h *Handler) DeleteAuthCode(w http.ResponseWriter, r *http.Request) {
	httpx.SetNoStore(w)
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	codeID, err := httpx.ParseUUIDParam(r, "codeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var (
		label      string
		codePrefix string
		wasRevoked bool
	)
	err = h.db.QueryRow(r.Context(), `
		DELETE FROM node_auth_codes
		WHERE id = $1 AND workspace_id = $2
		RETURNING label, code_prefix, (revoked_at IS NOT NULL)
	`, codeID, wsID).Scan(&label, &codePrefix, &wasRevoked)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("auth code not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "auth_code.delete", label, map[string]any{
		"code_id":     codeID.String(),
		"code_prefix": codePrefix,
		"was_revoked": wasRevoked,
	}, httpx.ClientIP(r))

	w.WriteHeader(http.StatusNoContent)
}

type enrollRequest struct {
	AuthCode        string   `json:"auth_code"`
	Name            string   `json:"name"`
	NodeKind        string   `json:"node_kind,omitempty"` // Informational only; server always uses node_auth_codes.node_kind.
	MachineID       string   `json:"machine_id"`
	Hostname        string   `json:"hostname"`
	OSName          string   `json:"os_name"`
	OSVersion       string   `json:"os_version"`
	KernelVersion   string   `json:"kernel_version"`
	Arch            string   `json:"arch"`
	Platform        string   `json:"platform"`
	Virtualization  string   `json:"virtualization"`
	CPUModel        string   `json:"cpu_model"`
	CPUCores        int      `json:"cpu_cores"`
	MemTotalBytes   int64    `json:"mem_total_bytes"`
	SwapTotalBytes  int64    `json:"swap_total_bytes"`
	DiskTotalBytes  int64    `json:"disk_total_bytes"`
	IPAddresses     []string `json:"ip_addresses"`
	AgentVersion    string   `json:"agent_version"`
	AutoUpdate      *bool    `json:"auto_update"`
	AllowRemoteExec *bool    `json:"allow_remote_exec"`
	AllowTerminal   *bool    `json:"allow_terminal"`
	AllowFileManage *bool    `json:"allow_file_manage"`
}

// Enroll binds a new Linux sub-node to a workspace using a valid master authorization code.
func (h *Handler) Enroll(w http.ResponseWriter, r *http.Request) {
	clientIP := httpx.ClientIP(r)
	if h.redis != nil {
		if allowed, _ := h.redis.AllowFixedWindow(r.Context(), "if:rl:enroll:"+clientIP, 10, 5*time.Minute); !allowed {
			w.Header().Set("Retry-After", "300")
			httpx.WriteError(w, httpx.TooManyRequests("too many enrollment attempts, please retry later"))
			return
		}
	}

	var req enrollRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	req.AuthCode = strings.TrimSpace(req.AuthCode)
	if req.AuthCode == "" || !strings.HasPrefix(req.AuthCode, AuthCodePrefix) {
		httpx.WriteError(w, httpx.Forbidden("INVALID_AUTH_CODE", "a valid master authorization code is required"))
		return
	}

	codeHash := auth.HashToken(req.AuthCode)
	nodeName := strings.TrimSpace(req.Name)
	if nodeName == "" {
		nodeName = strings.TrimSpace(req.Hostname)
	}
	if nodeName == "" {
		nodeName = "linux-node"
	}
	if len(nodeName) > 120 {
		nodeName = nodeName[:120]
	}

	autoUpdate := true
	if req.AutoUpdate != nil {
		autoUpdate = *req.AutoUpdate
	}
	allowExec := true
	if req.AllowRemoteExec != nil {
		allowExec = *req.AllowRemoteExec
	}
	allowTerm := true
	if req.AllowTerminal != nil {
		allowTerm = *req.AllowTerminal
	}
	allowFiles := true
	if req.AllowFileManage != nil {
		allowFiles = *req.AllowFileManage
	}

	rawNodeToken, tokenHash, err := auth.GenerateOpaqueToken(NodeTokenPrefix)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	ipsJSON, _ := json.Marshal(req.IPAddresses)
	if len(ipsJSON) == 0 || string(ipsJSON) == "null" {
		ipsJSON = []byte("[]")
	}

	ctx := r.Context()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		codeID    uuid.UUID
		wsID      uuid.UUID
		nodeGroup string
		nodeKind  string
		maxUses   int
		usedCount int
		expiresAt time.Time
		revokedAt *time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT id, workspace_id, node_group, node_kind, max_uses, used_count, expires_at, revoked_at
		FROM node_auth_codes
		WHERE code_hash = $1
		FOR UPDATE
	`, codeHash).Scan(&codeID, &wsID, &nodeGroup, &nodeKind, &maxUses, &usedCount, &expiresAt, &revokedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.Forbidden("INVALID_AUTH_CODE", "authorization code is invalid"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	nodeKind = normalizeNodeKind(nodeKind)
	if revokedAt != nil {
		httpx.WriteError(w, httpx.Forbidden("AUTH_CODE_REVOKED", "authorization code has been revoked"))
		return
	}
	if time.Now().UTC().After(expiresAt) {
		httpx.WriteError(w, httpx.Forbidden("AUTH_CODE_EXPIRED", "authorization code has expired"))
		return
	}
	if usedCount >= maxUses {
		httpx.WriteError(w, httpx.Forbidden("AUTH_CODE_EXHAUSTED", "authorization code has reached its maximum uses"))
		return
	}

	if nodeKind == NodeKindCompute {
		// Shared compute nodes always start with host exec, terminal, and file manage disabled.
		allowExec = false
		allowTerm = false
		allowFiles = false
		if strings.TrimSpace(req.Name) == "" && strings.TrimSpace(req.Hostname) == "" {
			nodeName = "compute-node"
		}
	}

	if _, err := tx.Exec(ctx, `UPDATE node_auth_codes SET used_count = used_count + 1 WHERE id = $1`, codeID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	nodeID := id.New()
	if _, err := tx.Exec(ctx, `
		INSERT INTO nodes (
			id, workspace_id, auth_code_id, name, node_group, node_kind, machine_id, token_hash, status,
			auto_update, allow_remote_exec, allow_terminal, allow_file_manage,
			hostname, os_name, os_version, kernel_version, arch, platform, virtualization,
			cpu_model, cpu_cores, mem_total_bytes, swap_total_bytes, disk_total_bytes,
			ip_addresses, public_ip, agent_version
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, 'offline',
			$9, $10, $11, $12,
			$13, $14, $15, $16, $17, $18, $19,
			$20, $21, $22, $23, $24,
			$25, $26, $27
		)
	`, nodeID, wsID, codeID, nodeName, nodeGroup, nodeKind, strings.TrimSpace(req.MachineID), tokenHash,
		autoUpdate, allowExec, allowTerm, allowFiles,
		strings.TrimSpace(req.Hostname), strings.TrimSpace(req.OSName), strings.TrimSpace(req.OSVersion),
		strings.TrimSpace(req.KernelVersion), strings.TrimSpace(req.Arch), strings.TrimSpace(req.Platform),
		strings.TrimSpace(req.Virtualization), strings.TrimSpace(req.CPUModel), req.CPUCores,
		req.MemTotalBytes, req.SwapTotalBytes, req.DiskTotalBytes,
		ipsJSON, clientIP, strings.TrimSpace(req.AgentVersion),
	); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if nodeKind == NodeKindCompute {
		if _, err := tx.Exec(ctx, `
			INSERT INTO node_workspace_bindings (id, node_id, workspace_id, enabled)
			VALUES ($1, $2, $3, TRUE)
			ON CONFLICT (node_id, workspace_id) DO NOTHING
		`, id.New(), nodeID, wsID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.recordAudit(ctx, wsID, &nodeID, nil, "node.enroll", nodeName, map[string]any{
		"auth_code_id":  codeID.String(),
		"node_kind":     nodeKind,
		"arch":          req.Arch,
		"os_name":       req.OSName,
		"agent_version": req.AgentVersion,
	}, clientIP)
	h.publishEvent(ctx, wsID, "node.enrolled", nodeID)

	httpx.WriteJSON(w, http.StatusCreated, map[string]any{
		"node_id":                nodeID,
		"node_token":             rawNodeToken,
		"workspace_id":           wsID,
		"node_kind":              nodeKind,
		"telemetry_interval_sec": DefaultTelemetryIntervalSec,
	})
}

func (h *Handler) authenticateAgent(ctx context.Context, r *http.Request) (nodeRowAuth, error) {
	authz := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(authz), "bearer ") {
		return nodeRowAuth{}, httpx.Unauthorized("missing node bearer token")
	}
	rawToken := strings.TrimSpace(authz[7:])
	if !strings.HasPrefix(rawToken, NodeTokenPrefix) {
		return nodeRowAuth{}, httpx.Unauthorized("invalid node token format")
	}

	rawNodeID := strings.TrimSpace(r.Header.Get("X-Node-ID"))
	tokenHash := auth.HashToken(rawToken)

	var a nodeRowAuth
	err := h.db.QueryRow(ctx, `
		SELECT id, workspace_id, name, node_kind, status, auto_update, allow_remote_exec, allow_terminal, allow_file_manage, os_name, platform, arch
		FROM nodes
		WHERE token_hash = $1
	`, tokenHash).Scan(&a.ID, &a.WorkspaceID, &a.Name, &a.NodeKind, &a.Status, &a.AutoUpdate, &a.AllowRemoteExec, &a.AllowTerminal, &a.AllowFileManage, &a.OSName, &a.Platform, &a.Arch)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nodeRowAuth{}, httpx.Unauthorized("invalid node token")
		}
		return nodeRowAuth{}, err
	}
	a.NodeKind = normalizeNodeKind(a.NodeKind)
	if a.Status == StatusRevoked {
		return nodeRowAuth{}, httpx.Forbidden("NODE_REVOKED", "node credentials have been revoked")
	}
	if rawNodeID != "" && rawNodeID != a.ID.String() {
		return nodeRowAuth{}, httpx.Unauthorized("node ID mismatch")
	}
	return a, nil
}

type nodeRowAuth struct {
	ID              uuid.UUID
	WorkspaceID     uuid.UUID
	Name            string
	NodeKind        string
	Status          string
	AutoUpdate      bool
	AllowRemoteExec bool
	AllowTerminal   bool
	AllowFileManage bool
	OSName          string
	Platform        string
	Arch            string
}
