package slicer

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

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/compute"
	"github.com/jackc/pgx/v5"
)

type Handler struct {
	db                *db.Manager
	signingSecret     string
	httpClientFactory func(timeout time.Duration) *http.Client
	computeHub        ComputeHub
	computeTransfers  *compute.TransferRegistry
}

// WithCompute wires the shared sub-node WebSocket hub and streaming transfer registry
// so enabled compute nodes can act as remote OrcaSlicer engines.
func (h *Handler) WithCompute(hub ComputeHub, transfers *compute.TransferRegistry) *Handler {
	h.computeHub = hub
	h.computeTransfers = transfers
	return h
}

func NewHandler(pool *db.Manager, signingSecret string) *Handler {
	return &Handler{
		db:                pool,
		signingSecret:     signingSecret,
		httpClientFactory: newSafeWorkerHTTPClient,
	}
}

func (h *Handler) requireReadAccess(r *http.Request) (uuid.UUID, auth.Principal, error) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		return uuid.Nil, auth.Principal{}, err
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		return uuid.Nil, auth.Principal{}, err
	}
	return wsID, p, nil
}

func (h *Handler) requireAdminAccess(r *http.Request) (uuid.UUID, auth.Principal, error) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		return uuid.Nil, auth.Principal{}, err
	}
	p := auth.MustPrincipal(r.Context())
	if _, err := auth.RequireWorkspaceRole(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin); err != nil {
		return uuid.Nil, auth.Principal{}, err
	}
	return wsID, p, nil
}

func normalizePresetKind(raw string) (string, error) {
	k := strings.ToLower(strings.TrimSpace(raw))
	switch k {
	case KindPrinter, KindFilament, KindProcess:
		return k, nil
	default:
		return "", httpx.BadRequest("INVALID_KIND", "kind must be printer, filament, or process")
	}
}

func normalizePresetBrand(raw string) string {
	b := strings.ToLower(strings.TrimSpace(raw))
	if len(b) > 40 {
		return b[:40]
	}
	return b
}

func validatePresetName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", httpx.BadRequest("INVALID_NAME", "name is required")
	}
	if utf8.RuneCountInString(name) > maxPresetNameLen {
		return "", httpx.BadRequest("INVALID_NAME", "name must be 120 characters or fewer")
	}
	return name, nil
}

func validatePresetSettings(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if len(trimmed) > maxPresetSettingsBytes {
		return nil, httpx.BadRequest("SETTINGS_TOO_LARGE", "settings JSON exceeds 256 KiB limit")
	}
	if !json.Valid(trimmed) {
		return nil, httpx.BadRequest("INVALID_SETTINGS", "settings must be valid JSON")
	}
	if trimmed[0] != '{' {
		return nil, httpx.BadRequest("INVALID_SETTINGS", "settings must be a JSON object")
	}
	return json.RawMessage(trimmed), nil
}

func normalizeWorkerMode(raw string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(raw))
	switch m {
	case WorkerModeRemoteProxy, WorkerModeBrowserDirect:
		return m, nil
	default:
		return "", httpx.BadRequest("INVALID_MODE", "mode must be remote_proxy or browser_direct")
	}
}

func validateWorkerName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", httpx.BadRequest("INVALID_NAME", "name is required")
	}
	if utf8.RuneCountInString(name) > maxWorkerNameLen {
		return "", httpx.BadRequest("INVALID_NAME", "name must be 120 characters or fewer")
	}
	return name, nil
}

const presetSelectCols = `
	id, workspace_id, kind, brand, name, base_id, settings, is_default, created_by, created_at, updated_at
`

func scanPreset(row interface{ Scan(dest ...any) error }) (PresetDTO, error) {
	var dto PresetDTO
	var settingsRaw []byte
	err := row.Scan(
		&dto.ID, &dto.WorkspaceID, &dto.Kind, &dto.Brand, &dto.Name,
		&dto.BaseID, &settingsRaw, &dto.IsDefault, &dto.CreatedBy, &dto.CreatedAt, &dto.UpdatedAt,
	)
	if err != nil {
		return dto, err
	}
	if len(settingsRaw) == 0 {
		dto.Settings = json.RawMessage(`{}`)
	} else {
		dto.Settings = json.RawMessage(settingsRaw)
	}
	return dto, nil
}

const workerSelectCols = `
	id, workspace_id, name, mode, endpoint_url, auth_token_enc, auth_token_hint,
	is_default, enabled, last_status, last_version, last_checked_at, created_by, created_at, updated_at
`

func scanWorker(row interface{ Scan(dest ...any) error }) (workerRecord, error) {
	var rec workerRecord
	err := row.Scan(
		&rec.dto.ID, &rec.dto.WorkspaceID, &rec.dto.Name, &rec.dto.Mode,
		&rec.dto.EndpointURL, &rec.authTokenEnc, &rec.dto.AuthTokenHint,
		&rec.dto.IsDefault, &rec.dto.Enabled, &rec.dto.LastStatus,
		&rec.dto.LastVersion, &rec.dto.LastCheckedAt, &rec.dto.CreatedBy,
		&rec.dto.CreatedAt, &rec.dto.UpdatedAt,
	)
	if err != nil {
		return rec, err
	}
	rec.dto.HasAuthToken = rec.authTokenEnc != ""
	return rec, nil
}

func (h *Handler) getWorkerRecord(ctx context.Context, wsID, workerID uuid.UUID) (workerRecord, error) {
	row := h.db.QueryRow(ctx, `
		SELECT `+workerSelectCols+`
		FROM slicer_workers
		WHERE id = $1 AND workspace_id = $2
	`, workerID, wsID)
	rec, err := scanWorker(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return workerRecord{}, httpx.NotFound("slicer worker not found")
		}
		return workerRecord{}, err
	}
	return rec, nil
}

// --- Presets ---

func (h *Handler) ListPresets(w http.ResponseWriter, r *http.Request) {
	wsID, _, err := h.requireReadAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	kind := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("kind")))
	if kind != "" {
		if _, err := normalizePresetKind(kind); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	brand := normalizePresetBrand(r.URL.Query().Get("brand"))

	rows, err := h.db.Query(r.Context(), `
		SELECT `+presetSelectCols+`
		FROM slicer_presets
		WHERE workspace_id = $1
		  AND ($2 = '' OR kind = $2)
		  AND ($3 = '' OR brand = $3)
		ORDER BY is_default DESC, created_at DESC
	`, wsID, kind, brand)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]PresetDTO, 0)
	for rows.Next() {
		item, err := scanPreset(rows)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) CreatePreset(w http.ResponseWriter, r *http.Request) {
	wsID, p, err := h.requireAdminAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var req CreatePresetRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	kind, err := normalizePresetKind(req.Kind)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	name, err := validatePresetName(req.Name)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	settings, err := validatePresetSettings(req.Settings)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	brand := normalizePresetBrand(req.Brand)
	baseID := strings.TrimSpace(req.BaseID)
	if len(baseID) > 120 {
		baseID = baseID[:120]
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	if req.IsDefault {
		if _, err := tx.Exec(r.Context(), `
			UPDATE slicer_presets SET is_default = FALSE, updated_at = NOW()
			WHERE workspace_id = $1 AND kind = $2 AND is_default = TRUE
		`, wsID, kind); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	presetID := id.New()
	dto, err := scanPreset(tx.QueryRow(r.Context(), `
		INSERT INTO slicer_presets (id, workspace_id, kind, brand, name, base_id, settings, is_default, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9)
		RETURNING `+presetSelectCols,
		presetID, wsID, kind, brand, name, baseID, []byte(settings), req.IsDefault, p.UserID,
	))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, dto)
}

func (h *Handler) UpdatePreset(w http.ResponseWriter, r *http.Request) {
	wsID, _, err := h.requireAdminAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	presetID, err := httpx.ParseUUIDParam(r, "presetId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var req UpdatePresetRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	existing, err := scanPreset(tx.QueryRow(r.Context(), `
		SELECT `+presetSelectCols+`
		FROM slicer_presets
		WHERE id = $1 AND workspace_id = $2
		FOR UPDATE
	`, presetID, wsID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("slicer preset not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	brand := existing.Brand
	if req.Brand != nil {
		brand = normalizePresetBrand(*req.Brand)
	}
	name := existing.Name
	if req.Name != nil {
		name, err = validatePresetName(*req.Name)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	baseID := existing.BaseID
	if req.BaseID != nil {
		baseID = strings.TrimSpace(*req.BaseID)
		if len(baseID) > 120 {
			baseID = baseID[:120]
		}
	}
	settings := existing.Settings
	if len(bytes.TrimSpace(req.Settings)) > 0 {
		settings, err = validatePresetSettings(req.Settings)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	isDefault := existing.IsDefault
	if req.IsDefault != nil {
		isDefault = *req.IsDefault
	}

	if isDefault && !existing.IsDefault {
		if _, err := tx.Exec(r.Context(), `
			UPDATE slicer_presets SET is_default = FALSE, updated_at = NOW()
			WHERE workspace_id = $1 AND kind = $2 AND is_default = TRUE AND id <> $3
		`, wsID, existing.Kind, presetID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	dto, err := scanPreset(tx.QueryRow(r.Context(), `
		UPDATE slicer_presets
		SET brand = $3, name = $4, base_id = $5, settings = $6::jsonb, is_default = $7, updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
		RETURNING `+presetSelectCols,
		presetID, wsID, brand, name, baseID, []byte(settings), isDefault,
	))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto)
}

func (h *Handler) DeletePreset(w http.ResponseWriter, r *http.Request) {
	wsID, _, err := h.requireAdminAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	presetID, err := httpx.ParseUUIDParam(r, "presetId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM slicer_presets WHERE id = $1 AND workspace_id = $2
	`, presetID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("slicer preset not found"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

// --- External OrcaSlicer Workers ---

func (h *Handler) ListWorkers(w http.ResponseWriter, r *http.Request) {
	wsID, _, err := h.requireReadAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rows, err := h.db.Query(r.Context(), `
		SELECT `+workerSelectCols+`
		FROM slicer_workers
		WHERE workspace_id = $1
		ORDER BY is_default DESC, created_at DESC
	`, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]WorkerDTO, 0)
	for rows.Next() {
		rec, err := scanWorker(rows)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
		items = append(items, rec.dto)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, items)
}

func (h *Handler) CreateWorker(w http.ResponseWriter, r *http.Request) {
	wsID, p, err := h.requireAdminAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var req CreateWorkerRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	name, err := validateWorkerName(req.Name)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	mode, err := normalizeWorkerMode(req.Mode)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	endpoint, err := validateWorkerEndpoint(mode, req.EndpointURL)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rawToken := strings.TrimSpace(req.AuthToken)
	tokenEnc, err := encryptWorkerToken(h.signingSecret, rawToken)
	if err != nil {
		httpx.WriteError(w, httpx.Internal("failed to encrypt worker token"))
		return
	}
	tokenHint := maskWorkerToken(rawToken)
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	if req.IsDefault {
		if _, err := tx.Exec(r.Context(), `
			UPDATE slicer_workers SET is_default = FALSE, updated_at = NOW()
			WHERE workspace_id = $1 AND is_default = TRUE
		`, wsID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	workerID := id.New()
	rec, err := scanWorker(tx.QueryRow(r.Context(), `
		INSERT INTO slicer_workers (
			id, workspace_id, name, mode, endpoint_url, auth_token_enc, auth_token_hint,
			is_default, enabled, created_by
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING `+workerSelectCols,
		workerID, wsID, name, mode, endpoint, tokenEnc, tokenHint, req.IsDefault, enabled, p.UserID,
	))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, rec.dto)
}

func (h *Handler) UpdateWorker(w http.ResponseWriter, r *http.Request) {
	wsID, _, err := h.requireAdminAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	workerID, err := httpx.ParseUUIDParam(r, "workerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var req UpdateWorkerRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	existing, err := scanWorker(tx.QueryRow(r.Context(), `
		SELECT `+workerSelectCols+`
		FROM slicer_workers
		WHERE id = $1 AND workspace_id = $2
		FOR UPDATE
	`, workerID, wsID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("slicer worker not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	name := existing.dto.Name
	if req.Name != nil {
		name, err = validateWorkerName(*req.Name)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	mode := existing.dto.Mode
	if req.Mode != nil {
		mode, err = normalizeWorkerMode(*req.Mode)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	endpoint := existing.dto.EndpointURL
	if req.EndpointURL != nil || mode != existing.dto.Mode {
		rawURL := endpoint
		if req.EndpointURL != nil {
			rawURL = *req.EndpointURL
		}
		endpoint, err = validateWorkerEndpoint(mode, rawURL)
		if err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	tokenEnc := existing.authTokenEnc
	tokenHint := existing.dto.AuthTokenHint
	if req.ClearAuthToken {
		tokenEnc = ""
		tokenHint = ""
	} else if req.AuthToken != nil && strings.TrimSpace(*req.AuthToken) != "" {
		rawToken := strings.TrimSpace(*req.AuthToken)
		tokenEnc, err = encryptWorkerToken(h.signingSecret, rawToken)
		if err != nil {
			httpx.WriteError(w, httpx.Internal("failed to encrypt worker token"))
			return
		}
		tokenHint = maskWorkerToken(rawToken)
	}

	isDefault := existing.dto.IsDefault
	if req.IsDefault != nil {
		isDefault = *req.IsDefault
	}
	enabled := existing.dto.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	if isDefault && !existing.dto.IsDefault {
		if _, err := tx.Exec(r.Context(), `
			UPDATE slicer_workers SET is_default = FALSE, updated_at = NOW()
			WHERE workspace_id = $1 AND is_default = TRUE AND id <> $2
		`, wsID, workerID); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	rec, err := scanWorker(tx.QueryRow(r.Context(), `
		UPDATE slicer_workers
		SET name = $3, mode = $4, endpoint_url = $5, auth_token_enc = $6, auth_token_hint = $7,
		    is_default = $8, enabled = $9, updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2
		RETURNING `+workerSelectCols,
		workerID, wsID, name, mode, endpoint, tokenEnc, tokenHint, isDefault, enabled,
	))
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rec.dto)
}

func (h *Handler) DeleteWorker(w http.ResponseWriter, r *http.Request) {
	wsID, _, err := h.requireAdminAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	workerID, err := httpx.ParseUUIDParam(r, "workerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	tag, err := h.db.Exec(r.Context(), `
		DELETE FROM slicer_workers WHERE id = $1 AND workspace_id = $2
	`, workerID, wsID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		httpx.WriteError(w, httpx.NotFound("slicer worker not found"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (h *Handler) CheckWorkerHealth(w http.ResponseWriter, r *http.Request) {
	wsID, _, err := h.requireReadAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	workerID, err := httpx.ParseUUIDParam(r, "workerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getWorkerRecord(r.Context(), wsID, workerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if !rec.dto.Enabled {
		httpx.WriteError(w, httpx.Conflict("WORKER_DISABLED", "slicer worker is disabled"))
		return
	}
	res, err := h.probeWorkerHealth(r.Context(), rec)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if h.db != nil {
		_, _ = h.db.Exec(r.Context(), `
			UPDATE slicer_workers
			SET last_status = $3, last_version = $4, last_checked_at = $5, updated_at = NOW()
			WHERE id = $1 AND workspace_id = $2
		`, workerID, wsID, res.Status, res.Version, res.CheckedAt)
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (h *Handler) probeWorkerHealth(ctx context.Context, rec workerRecord) (WorkerHealthResponse, error) {
	if rec.dto.Mode == WorkerModeBrowserDirect {
		return WorkerHealthResponse{}, httpx.BadRequest("BROWSER_DIRECT_ONLY", "browser_direct workers are contacted directly by the browser")
	}
	token, err := decryptWorkerToken(h.signingSecret, rec.authTokenEnc)
	if err != nil {
		return WorkerHealthResponse{}, httpx.Internal("failed to decrypt worker token")
	}
	now := time.Now().UTC()
	out := WorkerHealthResponse{CheckedAt: now, Status: "offline"}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(rec.dto.EndpointURL, "/")+"/health", nil)
	if err != nil {
		out.Error = "invalid worker URL"
		return out, nil
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	client := h.httpClientFactory(5 * time.Second)
	resp, err := client.Do(req)
	if err != nil {
		out.Error = err.Error()
		return out, nil
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		out.Error = "health check failed with HTTP " + http.StatusText(resp.StatusCode)
		if out.Error == "health check failed with HTTP " {
			out.Error = "health check returned non-2xx status"
		}
		return out, nil
	}
	var parsed struct {
		OK      bool   `json:"ok"`
		Engine  string `json:"engine"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		out.Error = "invalid health JSON response"
		return out, nil
	}
	out.OK = parsed.OK
	out.Engine = parsed.Engine
	out.Version = parsed.Version
	if parsed.OK {
		out.Status = "online"
	} else {
		out.Status = "degraded"
	}
	return out, nil
}

func (h *Handler) ProxyWorkerSlice(w http.ResponseWriter, r *http.Request) {
	wsID, _, err := h.requireReadAccess(r)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	workerID, err := httpx.ParseUUIDParam(r, "workerId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	rec, err := h.getWorkerRecord(r.Context(), wsID, workerID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := h.relaySliceRequest(w, r, rec); err != nil {
		httpx.WriteError(w, err)
	}
}

func (h *Handler) relaySliceRequest(w http.ResponseWriter, r *http.Request, rec workerRecord) error {
	if rec.dto.Mode == WorkerModeBrowserDirect {
		return httpx.BadRequest("BROWSER_DIRECT_ONLY", "browser_direct workers are contacted directly by the browser")
	}
	if !rec.dto.Enabled {
		return httpx.Conflict("WORKER_DISABLED", "slicer worker is disabled")
	}
	token, err := decryptWorkerToken(h.signingSecret, rec.authTokenEnc)
	if err != nil {
		return httpx.Internal("failed to decrypt worker token")
	}

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(5 * time.Minute))
	r.Body = http.MaxBytesReader(w, r.Body, maxWorkerSliceUploadBytes)
	targetURL := strings.TrimRight(rec.dto.EndpointURL, "/") + "/slice"
	outReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, targetURL, r.Body)
	if err != nil {
		return httpx.BadRequest("INVALID_ENDPOINT", "invalid worker URL")
	}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		outReq.Header.Set("Content-Type", ct)
	}
	if token != "" {
		outReq.Header.Set("Authorization", "Bearer "+token)
	}

	client := h.httpClientFactory(240 * time.Second)
	resp, err := client.Do(outReq)
	if err != nil {
		return httpx.NewError(http.StatusBadGateway, "WORKER_UNREACHABLE", err.Error())
	}
	defer resp.Body.Close()

	ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	}
	if stats := resp.Header.Get("X-Slice-Stats"); stats != "" {
		w.Header().Set("X-Slice-Stats", stats)
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, maxWorkerSliceUploadBytes))
	return nil
}
