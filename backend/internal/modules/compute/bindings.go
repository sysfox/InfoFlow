package compute

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/jackc/pgx/v5"
)

const (
	minMaxConcurrency = 1
	maxMaxConcurrency = 64
	minStorageQuotaGB = 1
	maxStorageQuotaGB = 102400
	maxDisplayNameLen = 120
)

type upsertNodeBindingRequest struct {
	WorkspaceID         *uuid.UUID `json:"workspace_id"`
	DisplayName         *string    `json:"display_name"`
	Enabled             *bool      `json:"enabled"`
	AllowMCP            *bool      `json:"allow_mcp"`
	AllowMCPSubmit      *bool      `json:"allow_mcp_submit"`
	AllowSlicer         *bool      `json:"allow_slicer"`
	AllowTaskCondaEnv   *bool      `json:"allow_task_conda_env"`
	AllowSharedCondaEnv *bool      `json:"allow_shared_conda_env"`
	MaxConcurrency      *int       `json:"max_concurrency"`
	StorageQuotaGB      *int       `json:"storage_quota_gb"`
	IsolateStorage      *bool      `json:"isolate_storage"`
	IsolatePython       *bool      `json:"isolate_python"`
}

type updateWorkspaceBindingRequest struct {
	DisplayName         *string `json:"display_name"`
	Enabled             *bool   `json:"enabled"`
	AllowMCP            *bool   `json:"allow_mcp"`
	AllowMCPSubmit      *bool   `json:"allow_mcp_submit"`
	AllowSlicer         *bool   `json:"allow_slicer"`
	AllowTaskCondaEnv   *bool   `json:"allow_task_conda_env"`
	AllowSharedCondaEnv *bool   `json:"allow_shared_conda_env"`
	MaxConcurrency      *int    `json:"max_concurrency"`
	StorageQuotaGB      *int    `json:"storage_quota_gb"`
	IsolateStorage      *bool   `json:"isolate_storage"`
	IsolatePython       *bool   `json:"isolate_python"`
}

func decodeBindingRequest(r *http.Request, dst any) error {
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, (2<<20)+1))
	if err != nil {
		return httpx.BadRequest("INVALID_JSON", "failed to read request body")
	}
	if len(body) > 2<<20 {
		return httpx.BadRequest("INVALID_JSON", "request body too large")
	}

	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(body, &rawMap); err != nil {
		return httpx.BadRequest("INVALID_JSON", "invalid request body: "+err.Error())
	}
	if rawMap == nil {
		return httpx.BadRequest("INVALID_JSON", "request body must be a JSON object")
	}
	for k := range rawMap {
		if strings.EqualFold(k, "shared_data_dirs") {
			return httpx.BadRequest("SHARED_DATA_DIRS_READONLY", "shared_data_dirs can only be configured in the node local GUI")
		}
	}

	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return httpx.BadRequest("INVALID_JSON", "invalid request body: "+err.Error())
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return httpx.BadRequest("INVALID_JSON", "request body must contain a single JSON object")
	}
	return nil
}

func validateBindingFields(displayName *string, maxConcurrency, storageQuotaGB *int) (*string, error) {
	var trimmedName *string
	if displayName != nil {
		v := strings.TrimSpace(*displayName)
		if utf8.RuneCountInString(v) > maxDisplayNameLen {
			return nil, httpx.BadRequest("INVALID_DISPLAY_NAME", "display_name must be at most 120 characters")
		}
		trimmedName = &v
	}
	if maxConcurrency != nil {
		if *maxConcurrency < minMaxConcurrency || *maxConcurrency > maxMaxConcurrency {
			return nil, httpx.BadRequest("INVALID_MAX_CONCURRENCY", "max_concurrency must be between 1 and 64")
		}
	}
	if storageQuotaGB != nil {
		if *storageQuotaGB < minStorageQuotaGB || *storageQuotaGB > maxStorageQuotaGB {
			return nil, httpx.BadRequest("INVALID_STORAGE_QUOTA", "storage_quota_gb must be between 1 and 102400")
		}
	}
	return trimmedName, nil
}

func unmarshalSharedDataDirs(raw []byte) []SharedDataDirDTO {
	if len(raw) == 0 {
		return []SharedDataDirDTO{}
	}
	var dirs []SharedDataDirDTO
	if err := json.Unmarshal(raw, &dirs); err != nil || dirs == nil {
		return []SharedDataDirDTO{}
	}
	return dirs
}

const bindingSelectCols = `
	b.id, b.node_id, b.workspace_id, w.name, w.slug, n.name,
	b.display_name, b.enabled, b.allow_mcp, b.allow_mcp_submit, b.allow_slicer,
	b.allow_task_conda_env, b.allow_shared_conda_env,
	b.max_concurrency, b.storage_quota_gb, b.isolate_storage, b.isolate_python,
	b.shared_data_dirs, b.created_by, b.created_at, b.updated_at
`

func scanBindingDTO(row interface{ Scan(dest ...any) error }) (WorkspaceBindingDTO, error) {
	var dto WorkspaceBindingDTO
	var dirsRaw []byte
	err := row.Scan(
		&dto.ID, &dto.NodeID, &dto.WorkspaceID, &dto.WorkspaceName, &dto.WorkspaceSlug, &dto.NodeName,
		&dto.DisplayName, &dto.Enabled, &dto.AllowMCP, &dto.AllowMCPSubmit, &dto.AllowSlicer,
		&dto.AllowTaskCondaEnv, &dto.AllowSharedCondaEnv,
		&dto.MaxConcurrency, &dto.StorageQuotaGB, &dto.IsolateStorage, &dto.IsolatePython,
		&dirsRaw, &dto.CreatedBy, &dto.CreatedAt, &dto.UpdatedAt,
	)
	if err != nil {
		return dto, err
	}
	dto.SharedDataDirs = unmarshalSharedDataDirs(dirsRaw)
	return dto, nil
}

func queryBinding(ctx context.Context, dbMgr *db.Manager, wsID, nodeID uuid.UUID) (WorkspaceBindingDTO, error) {
	row := dbMgr.QueryRow(ctx, `
		SELECT `+bindingSelectCols+`
		FROM node_workspace_bindings b
		JOIN nodes n ON n.id = b.node_id
		JOIN workspaces w ON w.id = b.workspace_id
		WHERE b.workspace_id = $1 AND b.node_id = $2 AND n.node_kind = 'compute'
	`, wsID, nodeID)
	dto, err := scanBindingDTO(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return WorkspaceBindingDTO{}, httpx.NotFound("compute node not found")
		}
		return WorkspaceBindingDTO{}, err
	}
	return dto, nil
}

func (h *Handler) ensureComputeNodeExists(ctx context.Context, nodeID uuid.UUID) (string, error) {
	var name, kind string
	err := h.db.QueryRow(ctx, `SELECT name, node_kind FROM nodes WHERE id = $1`, nodeID).Scan(&name, &kind)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", httpx.NotFound("compute node not found")
		}
		return "", err
	}
	if kind != "compute" {
		return "", httpx.BadRequest("INVALID_NODE_KIND", "bindings are only supported for compute nodes")
	}
	return name, nil
}

func boolOrDefault(ptr *bool, def bool) bool {
	if ptr == nil {
		return def
	}
	return *ptr
}

func intOrDefault(ptr *int, def int) int {
	if ptr == nil {
		return def
	}
	return *ptr
}

func strOrDefault(ptr *string, def string) string {
	if ptr == nil {
		return def
	}
	return *ptr
}

// ListNodeBindings lists all workspace bindings attached to a compute node (system admin + SessionOnly).
func (h *Handler) ListNodeBindings(w http.ResponseWriter, r *http.Request) {
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if err := h.requireSystemAdminSession(r.Context(), p, "system admin privileges are required to list node bindings"); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := h.ensureComputeNodeExists(r.Context(), nodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT `+bindingSelectCols+`
		FROM node_workspace_bindings b
		JOIN nodes n ON n.id = b.node_id
		JOIN workspaces w ON w.id = b.workspace_id
		WHERE b.node_id = $1
		ORDER BY b.created_at ASC
	`, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]WorkspaceBindingDTO, 0)
	for rows.Next() {
		dto, scanErr := scanBindingDTO(rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, dto)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, items, int64(len(items)), len(items), 0)
}

const upsertNodeBindingSQL = `
	WITH upserted AS (
		INSERT INTO node_workspace_bindings (
			id, node_id, workspace_id, display_name, enabled,
			allow_mcp, allow_mcp_submit, allow_slicer, allow_task_conda_env, allow_shared_conda_env,
			max_concurrency, storage_quota_gb, isolate_storage, isolate_python, created_by
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9, $10,
			$11, $12, $13, $14, $15
		)
		ON CONFLICT (node_id, workspace_id) DO UPDATE SET
			display_name           = CASE WHEN $16::boolean THEN $4 ELSE node_workspace_bindings.display_name END,
			enabled                = COALESCE($17::boolean, node_workspace_bindings.enabled),
			allow_mcp              = COALESCE($18::boolean, node_workspace_bindings.allow_mcp),
			allow_mcp_submit       = COALESCE($19::boolean, node_workspace_bindings.allow_mcp_submit),
			allow_slicer           = COALESCE($20::boolean, node_workspace_bindings.allow_slicer),
			allow_task_conda_env   = COALESCE($21::boolean, node_workspace_bindings.allow_task_conda_env),
			allow_shared_conda_env = COALESCE($22::boolean, node_workspace_bindings.allow_shared_conda_env),
			max_concurrency        = COALESCE($23::int, node_workspace_bindings.max_concurrency),
			storage_quota_gb       = COALESCE($24::int, node_workspace_bindings.storage_quota_gb),
			isolate_storage        = COALESCE($25::boolean, node_workspace_bindings.isolate_storage),
			isolate_python         = COALESCE($26::boolean, node_workspace_bindings.isolate_python),
			updated_at             = NOW()
		RETURNING *
	)
	SELECT ` + bindingSelectCols + `
	FROM upserted b
	JOIN nodes n ON n.id = b.node_id
	JOIN workspaces w ON w.id = b.workspace_id
`

const updateWorkspaceBindingSQL = `
	WITH updated AS (
		UPDATE node_workspace_bindings b SET
			display_name           = CASE WHEN $3::boolean THEN $4 ELSE b.display_name END,
			enabled                = COALESCE($5::boolean, b.enabled),
			allow_mcp              = COALESCE($6::boolean, b.allow_mcp),
			allow_mcp_submit       = COALESCE($7::boolean, b.allow_mcp_submit),
			allow_slicer           = COALESCE($8::boolean, b.allow_slicer),
			allow_task_conda_env   = COALESCE($9::boolean, b.allow_task_conda_env),
			allow_shared_conda_env = COALESCE($10::boolean, b.allow_shared_conda_env),
			max_concurrency        = COALESCE($11::int, b.max_concurrency),
			storage_quota_gb       = COALESCE($12::int, b.storage_quota_gb),
			isolate_storage        = COALESCE($13::boolean, b.isolate_storage),
			isolate_python         = COALESCE($14::boolean, b.isolate_python),
			updated_at             = NOW()
		FROM nodes n
		WHERE b.workspace_id = $1
		  AND b.node_id = $2
		  AND n.id = b.node_id
		  AND n.node_kind = 'compute'
		RETURNING b.*
	)
	SELECT ` + bindingSelectCols + `
	FROM updated b
	JOIN nodes n ON n.id = b.node_id
	JOIN workspaces w ON w.id = b.workspace_id
`

// UpsertNodeBinding creates or updates a compute node binding for a target workspace (system admin + SessionOnly).
// Rejects any attempt to modify shared_data_dirs from the Web API.
func (h *Handler) UpsertNodeBinding(w http.ResponseWriter, r *http.Request) {
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if err := h.requireSystemAdminSession(r.Context(), p, "system admin privileges are required to manage node bindings"); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req upsertNodeBindingRequest
	if err := decodeBindingRequest(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	displayName, err := validateBindingFields(req.DisplayName, req.MaxConcurrency, req.StorageQuotaGB)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var targetWsID uuid.UUID
	if rawTarget := strings.TrimSpace(chi.URLParam(r, "targetWsId")); rawTarget != "" {
		parsed, pErr := id.Parse(rawTarget)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid targetWsId identifier"))
			return
		}
		targetWsID = parsed
		if req.WorkspaceID != nil && *req.WorkspaceID != uuid.Nil && *req.WorkspaceID != targetWsID {
			httpx.WriteError(w, httpx.BadRequest("WORKSPACE_MISMATCH", "workspace_id does not match URL parameter"))
			return
		}
	} else if req.WorkspaceID != nil && *req.WorkspaceID != uuid.Nil {
		targetWsID = *req.WorkspaceID
	} else {
		httpx.WriteError(w, httpx.BadRequest("INVALID_WORKSPACE_ID", "workspace_id is required"))
		return
	}

	nodeName, err := h.ensureComputeNodeExists(r.Context(), nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var wsExists bool
	if err := h.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM workspaces WHERE id = $1)`, targetWsID).Scan(&wsExists); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !wsExists {
		httpx.WriteError(w, httpx.NotFound("workspace not found"))
		return
	}

	dto, err := scanBindingDTO(h.db.QueryRow(r.Context(), upsertNodeBindingSQL,
		id.New(), nodeID, targetWsID,
		strOrDefault(displayName, ""),
		boolOrDefault(req.Enabled, true),
		boolOrDefault(req.AllowMCP, true),
		boolOrDefault(req.AllowMCPSubmit, true),
		boolOrDefault(req.AllowSlicer, false),
		boolOrDefault(req.AllowTaskCondaEnv, true),
		boolOrDefault(req.AllowSharedCondaEnv, true),
		intOrDefault(req.MaxConcurrency, 1),
		intOrDefault(req.StorageQuotaGB, 100),
		boolOrDefault(req.IsolateStorage, true),
		boolOrDefault(req.IsolatePython, true),
		p.UserID,
		displayName != nil,
		req.Enabled, req.AllowMCP, req.AllowMCPSubmit, req.AllowSlicer,
		req.AllowTaskCondaEnv, req.AllowSharedCondaEnv,
		req.MaxConcurrency, req.StorageQuotaGB,
		req.IsolateStorage, req.IsolatePython,
	))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.recordAudit(r.Context(), targetWsID, &nodeID, &p.UserID, "compute.binding.upsert", nodeName, map[string]any{
		"scope":                  "system",
		"workspace_id":           targetWsID.String(),
		"enabled":                dto.Enabled,
		"allow_mcp":              dto.AllowMCP,
		"allow_mcp_submit":       dto.AllowMCPSubmit,
		"allow_slicer":           dto.AllowSlicer,
		"allow_task_conda_env":   dto.AllowTaskCondaEnv,
		"allow_shared_conda_env": dto.AllowSharedCondaEnv,
		"max_concurrency":        dto.MaxConcurrency,
		"storage_quota_gb":       dto.StorageQuotaGB,
		"isolate_storage":        dto.IsolateStorage,
		"isolate_python":         dto.IsolatePython,
	}, httpx.ClientIP(r))
	h.publishEvent(r.Context(), targetWsID, "compute.binding.updated", nodeID, nil)

	httpx.WriteJSON(w, http.StatusOK, dto)
}

// DeleteNodeBinding removes a workspace binding from a compute node and revokes that workspace's member grants (system admin + SessionOnly).
func (h *Handler) DeleteNodeBinding(w http.ResponseWriter, r *http.Request) {
	nodeID, err := httpx.ParseUUIDParam(r, "nodeId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if err := h.requireSystemAdminSession(r.Context(), p, "system admin privileges are required to delete node bindings"); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rawTargetWsID := strings.TrimSpace(chi.URLParam(r, "targetWsId"))
	rawBindingID := strings.TrimSpace(chi.URLParam(r, "bindingId"))
	if rawTargetWsID == "" && rawBindingID == "" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "targetWsId or bindingId is required"))
		return
	}

	ctx := r.Context()
	nodeName, err := h.ensureComputeNodeExists(ctx, nodeID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var deletedWsID uuid.UUID
	if rawTargetWsID != "" {
		targetWsID, pErr := id.Parse(rawTargetWsID)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid targetWsId identifier"))
			return
		}
		err = tx.QueryRow(ctx, `
			DELETE FROM node_workspace_bindings
			WHERE node_id = $1 AND workspace_id = $2
			RETURNING workspace_id
		`, nodeID, targetWsID).Scan(&deletedWsID)
	} else {
		bindingID, pErr := id.Parse(rawBindingID)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid bindingId identifier"))
			return
		}
		err = tx.QueryRow(ctx, `
			DELETE FROM node_workspace_bindings
			WHERE node_id = $1 AND id = $2
			RETURNING workspace_id
		`, nodeID, bindingID).Scan(&deletedWsID)
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("node workspace binding not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM compute_node_members
		WHERE workspace_id = $1 AND node_id = $2
	`, deletedWsID, nodeID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	if err := tx.Commit(ctx); err != nil {
		httpx.WriteError(w, err)
		return
	}

	h.recordAudit(ctx, deletedWsID, &nodeID, &p.UserID, "compute.binding.delete", nodeName, map[string]any{
		"workspace_id": deletedWsID.String(),
	}, httpx.ClientIP(r))
	h.publishEvent(ctx, deletedWsID, "compute.binding.deleted", nodeID, nil)

	w.WriteHeader(http.StatusNoContent)
}

// UpdateWorkspaceBinding updates workspace-scoped policies for a bound compute node (workspace owner/admin + SessionOnly).
// Rejects any attempt to modify shared_data_dirs from the Web API.
func (h *Handler) UpdateWorkspaceBinding(w http.ResponseWriter, r *http.Request) {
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

	var req updateWorkspaceBindingRequest
	if err := decodeBindingRequest(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	displayName, err := validateBindingFields(req.DisplayName, req.MaxConcurrency, req.StorageQuotaGB)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	dto, err := scanBindingDTO(h.db.QueryRow(r.Context(), updateWorkspaceBindingSQL,
		wsID, nodeID,
		displayName != nil, strOrDefault(displayName, ""),
		req.Enabled, req.AllowMCP, req.AllowMCPSubmit, req.AllowSlicer,
		req.AllowTaskCondaEnv, req.AllowSharedCondaEnv,
		req.MaxConcurrency, req.StorageQuotaGB,
		req.IsolateStorage, req.IsolatePython,
	))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("compute node not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "compute.binding.upsert", dto.NodeName, map[string]any{
		"scope":                  "workspace",
		"enabled":                dto.Enabled,
		"allow_mcp":              dto.AllowMCP,
		"allow_mcp_submit":       dto.AllowMCPSubmit,
		"allow_slicer":           dto.AllowSlicer,
		"allow_task_conda_env":   dto.AllowTaskCondaEnv,
		"allow_shared_conda_env": dto.AllowSharedCondaEnv,
		"max_concurrency":        dto.MaxConcurrency,
		"storage_quota_gb":       dto.StorageQuotaGB,
		"isolate_storage":        dto.IsolateStorage,
		"isolate_python":         dto.IsolatePython,
	}, httpx.ClientIP(r))
	h.publishEvent(r.Context(), wsID, "compute.binding.updated", nodeID, nil)

	if req.AllowSlicer != nil && *req.AllowSlicer && dto.Enabled && h.hub != nil && h.hub.IsOnline(nodeID) {
		go func(targetNodeID uuid.UUID) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			var slicerAvail bool
			var hostAllow bool
			if err := h.db.QueryRow(ctx, `
				SELECT COALESCE((compute_capabilities->'slicer'->>'available')::boolean, FALSE),
				       COALESCE((compute_config->>'allow_slicer')::boolean, TRUE)
				FROM nodes WHERE id = $1
			`, targetNodeID).Scan(&slicerAvail, &hostAllow); err != nil {
				return
			}
			if !slicerAvail && hostAllow {
				_, _ = h.hub.SendRequest(ctx, targetNodeID, "compute.slicer_install", map[string]any{"force": false}, 15*time.Second)
			}
		}(nodeID)
	}

	httpx.WriteJSON(w, http.StatusOK, dto)
}

const configUpdateRPCTimeout = 15 * time.Second

type updateNodeComputeConfigRequest struct {
	GlobalMaxConcurrency *int `json:"global_max_concurrency"`
}

// UpdateNodeComputeConfig remotely updates node-global compute settings (currently global_max_concurrency)
// via the compute.config_update WS RPC (system admin + SessionOnly).
func (h *Handler) UpdateNodeComputeConfig(w http.ResponseWriter, r *http.Request) {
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
	if err := h.requireSystemAdminSession(r.Context(), p, "system administrator access is required to update node compute config"); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var req updateNodeComputeConfigRequest
	if err := decodeBindingRequest(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.GlobalMaxConcurrency == nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_GLOBAL_MAX_CONCURRENCY", "global_max_concurrency is required"))
		return
	}
	conc := *req.GlobalMaxConcurrency
	if conc < minMaxConcurrency || conc > maxMaxConcurrency {
		httpx.WriteError(w, httpx.BadRequest("INVALID_GLOBAL_MAX_CONCURRENCY", "global_max_concurrency must be between 1 and 64"))
		return
	}

	resp, rpcErr := callNodeRPCFn(h, r.Context(), nodeID, "compute.config_update", map[string]any{
		"global_max_concurrency": conc,
	}, configUpdateRPCTimeout)
	if rpcErr != nil {
		if errors.Is(rpcErr, node.ErrNodeOffline) {
			httpx.WriteError(w, httpx.NewError(http.StatusServiceUnavailable, "NODE_OFFLINE", "compute node is offline"))
			return
		}
		if errors.Is(rpcErr, node.ErrRPCTimeout) {
			httpx.WriteError(w, httpx.NewError(http.StatusGatewayTimeout, "NODE_TIMEOUT", "timed out updating node compute config"))
			return
		}
		httpx.WriteError(w, rpcErr)
		return
	}
	if !resp.OK {
		httpx.WriteError(w, httpx.BadRequest("CONFIG_UPDATE_FAILED", resp.Error))
		return
	}

	var parsed struct {
		GlobalMaxConcurrency int `json:"global_max_concurrency"`
	}
	if err := json.Unmarshal(resp.Payload, &parsed); err != nil || parsed.GlobalMaxConcurrency < minMaxConcurrency || parsed.GlobalMaxConcurrency > maxMaxConcurrency {
		httpx.WriteError(w, httpx.NewError(http.StatusBadGateway, "INVALID_AGENT_RESPONSE", "invalid config_update response"))
		return
	}

	if h.db != nil && h.db.ActivePool() != nil {
		_, _ = h.db.Exec(r.Context(), `
			UPDATE nodes
			SET compute_config = jsonb_set(COALESCE(compute_config, '{}'::jsonb), '{global_max_concurrency}', to_jsonb($2::int), true),
			    updated_at = NOW()
			WHERE id = $1 AND node_kind = 'compute'
		`, nodeID, parsed.GlobalMaxConcurrency)
	}

	h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "compute.config.update", nodeID.String(), map[string]any{
		"global_max_concurrency": parsed.GlobalMaxConcurrency,
	}, httpx.ClientIP(r))
	h.publishEvent(r.Context(), wsID, "compute.node.updated", nodeID, nil)

	_ = h.TryDispatchNode(r.Context(), nodeID)

	httpx.WriteJSON(w, http.StatusOK, parsed)
}
