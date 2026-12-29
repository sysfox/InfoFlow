package node

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/ota"
	"github.com/jackc/pgx/v5"
)

//go:embed install_agent.sh
var installScriptTemplate string

var (
	requireWorkspaceRoleFn = auth.RequireWorkspaceRole
	isInstanceOwnerFn      = auth.IsInstanceOwner
)

func (h *Handler) requireReleaseAdmin(ctx context.Context, wsID, userID uuid.UUID) error {
	if _, err := requireWorkspaceRoleFn(ctx, h.db, wsID, userID, auth.RoleOwner); err != nil {
		return err
	}
	isAdmin, err := isInstanceOwnerFn(ctx, h.db, userID)
	if err != nil {
		return err
	}
	if !isAdmin {
		return httpx.Forbidden("ADMIN_REQUIRED", "system admin privileges are required to manage global agent releases")
	}
	return nil
}

var validVersionRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,63}$`)

func isValidReleaseVersion(v string) bool {
	return validVersionRe.MatchString(v) && !strings.Contains(v, "..")
}

func (h *Handler) signRelease(version, osName, arch, shaHex string) string {
	mac := hmac.New(sha256.New, []byte(h.signingSecret))
	mac.Write([]byte("v1|" + version + "|" + osName + "|" + arch + "|" + shaHex))
	return hex.EncodeToString(mac.Sum(nil))
}

func (h *Handler) signInstallerDownload(releaseID uuid.UUID, expUnix int64) string {
	mac := hmac.New(sha256.New, []byte(h.signingSecret))
	mac.Write([]byte(fmt.Sprintf("dl|%s|%d", releaseID.String(), expUnix)))
	return hex.EncodeToString(mac.Sum(nil))
}

func (h *Handler) verifyInstallerDownload(releaseID uuid.UUID, expStr, sigStr string) bool {
	if h.signingSecret == "" {
		return false
	}
	expUnix, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().Unix() > expUnix {
		return false
	}
	expected := h.signInstallerDownload(releaseID, expUnix)
	return subtle.ConstantTimeCompare([]byte(expected), []byte(sigStr)) == 1
}

func normalizeNodeArch(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func validateReleaseForNode(rel NodeReleaseDTO, dto NodeDTO) error {
	nodeArch := normalizeNodeArch(dto.Arch)
	relOS := strings.ToLower(strings.TrimSpace(rel.OS))
	relArch := normalizeNodeArch(rel.Arch)
	if relOS != "linux" {
		return httpx.BadRequest("INCOMPATIBLE_RELEASE", fmt.Sprintf("release OS %q is incompatible with linux node", rel.OS))
	}
	if relArch != nodeArch {
		return httpx.BadRequest("INCOMPATIBLE_RELEASE", fmt.Sprintf("release arch %q does not match node arch %q", rel.Arch, nodeArch))
	}
	return nil
}

// ServeInstallScript returns the guided one-click Linux installer script with master URL injected.
func (h *Handler) ServeInstallScript(w http.ResponseWriter, r *http.Request) {
	masterURL := h.resolvePublicURL(r)
	script := strings.ReplaceAll(installScriptTemplate, "__DEFAULT_MASTER_URL__", masterURL)
	script = strings.ReplaceAll(script, "\r\n", "\n")
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(script))
}

// ListReleases returns all uploaded agent binaries.
func (h *Handler) ListReleases(w http.ResponseWriter, r *http.Request) {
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

	rows, err := h.db.Query(r.Context(), `
		SELECT id, version, os, arch, filename, sha256, signature, size_bytes, release_notes, is_latest, uploaded_by, created_at
		FROM node_releases
		ORDER BY created_at DESC
	`)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	list := make([]NodeReleaseDTO, 0)
	for rows.Next() {
		var dto NodeReleaseDTO
		if scanErr := rows.Scan(
			&dto.ID, &dto.Version, &dto.OS, &dto.Arch, &dto.Filename,
			&dto.SHA256, &dto.Signature, &dto.SizeBytes, &dto.ReleaseNotes,
			&dto.IsLatest, &dto.UploadedBy, &dto.CreatedAt,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		list = append(list, dto)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, list, int64(len(list)), len(list), 0)
}

// UploadRelease stores a compiled Linux agent binary, computes SHA-256 and HMAC signature.
func (h *Handler) UploadRelease(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if err := h.requireReleaseAdmin(r.Context(), wsID, p.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(5 * time.Minute))

	r.Body = http.MaxBytesReader(w, r.Body, h.maxBinaryBytes+(2<<20))
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_UPLOAD", "failed to parse multipart upload: "+err.Error()))
		return
	}

	version := strings.TrimSpace(r.FormValue("version"))
	osName := strings.ToLower(strings.TrimSpace(r.FormValue("os")))
	if osName == "" {
		osName = "linux"
	}
	arch := strings.ToLower(strings.TrimSpace(r.FormValue("arch")))
	releaseNotes := strings.TrimSpace(r.FormValue("release_notes"))
	isLatest := strings.EqualFold(r.FormValue("is_latest"), "true") || r.FormValue("is_latest") == "1"

	if !isValidReleaseVersion(version) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_VERSION", "invalid version string"))
		return
	}
	if osName != "linux" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_OS", "currently only linux agent releases are supported"))
		return
	}
	if arch != "amd64" && arch != "arm64" {
		httpx.WriteError(w, httpx.BadRequest("INVALID_ARCH", "arch must be 'amd64' or 'arm64'"))
		return
	}

	file, header, err := r.FormFile("binary")
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("MISSING_BINARY", "binary file field is required"))
		return
	}
	defer file.Close()

	if err := os.MkdirAll(h.releasesDir, 0o750); err != nil {
		httpx.WriteError(w, err)
		return
	}

	releaseID := id.New()
	storedName := fmt.Sprintf("infoflow-agent-%s-%s-%s-%s", version, osName, arch, releaseID.String()[:8])
	tmpPath := filepath.Join(h.releasesDir, ".tmp-"+storedName)
	finalPath := filepath.Join(h.releasesDir, storedName)

	outFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	hasher := sha256.New()
	limited := io.LimitReader(file, h.maxBinaryBytes+1)
	written, copyErr := io.Copy(io.MultiWriter(outFile, hasher), limited)
	closeErr := outFile.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(tmpPath)
		httpx.WriteError(w, httpx.Internal("failed to save agent binary"))
		return
	}
	if written == 0 {
		_ = os.Remove(tmpPath)
		httpx.WriteError(w, httpx.BadRequest("EMPTY_BINARY", "uploaded binary is empty"))
		return
	}
	if written > h.maxBinaryBytes {
		_ = os.Remove(tmpPath)
		httpx.WriteError(w, httpx.BadRequest("BINARY_TOO_LARGE", "binary exceeds maximum allowed size"))
		return
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		httpx.WriteError(w, err)
		return
	}

	shaHex := hex.EncodeToString(hasher.Sum(nil))
	sigHex := h.signRelease(version, osName, arch, shaHex)
	origName := filepath.Base(header.Filename)
	if origName == "." || origName == "" {
		origName = "infoflow-agent"
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		_ = os.Remove(finalPath)
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	if isLatest {
		if _, err := tx.Exec(r.Context(), `UPDATE node_releases SET is_latest = FALSE WHERE os = $1 AND arch = $2`, osName, arch); err != nil {
			_ = os.Remove(finalPath)
			httpx.WriteError(w, err)
			return
		}
	}

	var dto NodeReleaseDTO
	err = tx.QueryRow(r.Context(), `
		INSERT INTO node_releases (id, version, os, arch, filename, storage_path, sha256, signature, size_bytes, release_notes, is_latest, uploaded_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING id, version, os, arch, filename, sha256, signature, size_bytes, release_notes, is_latest, uploaded_by, created_at
	`, releaseID, version, osName, arch, origName, finalPath, shaHex, sigHex, written, releaseNotes, isLatest, p.UserID).Scan(
		&dto.ID, &dto.Version, &dto.OS, &dto.Arch, &dto.Filename,
		&dto.SHA256, &dto.Signature, &dto.SizeBytes, &dto.ReleaseNotes,
		&dto.IsLatest, &dto.UploadedBy, &dto.CreatedAt,
	)
	if err != nil {
		_ = os.Remove(finalPath)
		httpx.WriteError(w, httpx.Conflict("RELEASE_EXISTS", "failed to register release: "+err.Error()))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		_ = os.Remove(finalPath)
		httpx.WriteError(w, err)
		return
	}

	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "release.upload", dto.Version, map[string]any{
		"os":        dto.OS,
		"arch":      dto.Arch,
		"sha256":    dto.SHA256,
		"is_latest": dto.IsLatest,
	}, httpx.ClientIP(r))

	httpx.WriteJSON(w, http.StatusCreated, dto)
}

func (h *Handler) DeleteRelease(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	relID, err := httpx.ParseUUIDParam(r, "releaseId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if err := h.requireReleaseAdmin(r.Context(), wsID, p.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	var storagePath, version string
	err = h.db.QueryRow(r.Context(), `DELETE FROM node_releases WHERE id = $1 RETURNING storage_path, version`, relID).Scan(&storagePath, &version)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("release not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	_ = os.Remove(storagePath)
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "release.delete", version, nil, httpx.ClientIP(r))
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) SetLatestRelease(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	relID, err := httpx.ParseUUIDParam(r, "releaseId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if err := h.requireReleaseAdmin(r.Context(), wsID, p.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var osName, arch, version string
	err = tx.QueryRow(r.Context(), `SELECT os, arch, version FROM node_releases WHERE id = $1`, relID).Scan(&osName, &arch, &version)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("release not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE node_releases SET is_latest = FALSE WHERE os = $1 AND arch = $2`, osName, arch); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE node_releases SET is_latest = TRUE WHERE id = $1`, relID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		httpx.WriteError(w, err)
		return
	}
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "release.set_latest", version, map[string]any{"os": osName, "arch": arch}, httpx.ClientIP(r))
	w.WriteHeader(http.StatusNoContent)
}

// GetLatestReleaseForAgent returns the latest agent release metadata.
// Publicly returns a short-lived signed download URL so install-agent.sh can verify and download before enrolling.
func (h *Handler) GetLatestReleaseForAgent(w http.ResponseWriter, r *http.Request) {
	osName := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("os")))
	if osName == "" {
		osName = "linux"
	}
	arch := normalizeNodeArch(r.URL.Query().Get("arch"))

	var dto NodeReleaseDTO
	err := h.db.QueryRow(r.Context(), `
		SELECT id, version, os, arch, filename, sha256, signature, size_bytes, release_notes, is_latest, created_at
		FROM node_releases
		WHERE os = $1 AND arch = $2
		ORDER BY is_latest DESC, created_at DESC
		LIMIT 1
	`, osName, arch).Scan(
		&dto.ID, &dto.Version, &dto.OS, &dto.Arch, &dto.Filename,
		&dto.SHA256, &dto.Signature, &dto.SizeBytes, &dto.ReleaseNotes,
		&dto.IsLatest, &dto.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("no agent release available for "+osName+"/"+arch))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	expUnix := time.Now().Add(15 * time.Minute).Unix()
	sig := h.signInstallerDownload(dto.ID, expUnix)
	masterURL := h.resolvePublicURL(r)
	downloadURL := fmt.Sprintf("%s/api/v1/agent/releases/%s/download?exp=%d&sig=%s", masterURL, dto.ID.String(), expUnix, sig)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{
		"data": map[string]any{
			"release":      dto,
			"download_url": downloadURL,
		},
	})
}

// DownloadRelease serves an agent binary authenticated either by node bearer token or signed installer URL.
func (h *Handler) DownloadRelease(w http.ResponseWriter, r *http.Request) {
	relID, err := httpx.ParseUUIDParam(r, "releaseId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	expStr := r.URL.Query().Get("exp")
	sigStr := r.URL.Query().Get("sig")
	authorized := false
	if expStr != "" && sigStr != "" {
		authorized = h.verifyInstallerDownload(relID, expStr, sigStr)
	}
	if !authorized {
		if _, authErr := h.authenticateAgent(r.Context(), r); authErr == nil {
			authorized = true
		}
	}
	if !authorized {
		httpx.WriteError(w, httpx.Unauthorized("valid agent token or signed download URL required"))
		return
	}

	var storagePath, filename, shaHex string
	var sizeBytes int64
	err = h.db.QueryRow(r.Context(), `
		SELECT storage_path, filename, sha256, size_bytes
		FROM node_releases WHERE id = $1
	`, relID).Scan(&storagePath, &filename, &shaHex, &sizeBytes)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("release not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	f, err := os.Open(storagePath)
	if err != nil {
		httpx.WriteError(w, httpx.NotFound("release binary missing on disk"))
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", formatAttachmentDisposition(filename, "infoflow-agent"))
	w.Header().Set("Content-Length", strconv.FormatInt(sizeBytes, 10))
	w.Header().Set("X-InfoFlow-SHA256", shaHex)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

type triggerUpdateRequest struct {
	ReleaseID    *uuid.UUID `json:"release_id"`
	SyncIfNeeded *bool      `json:"sync_if_needed"`
}

func (h *Handler) ensureLatestReleasesSynced(ctx context.Context, actorUserID *uuid.UUID, requiredArches []string) (string, error) {
	if h.otaSvc == nil || len(requiredArches) == 0 {
		return "", nil
	}
	localByArch := h.localLatestVersionsByArch(ctx)
	missingLocal := false
	for _, a := range requiredArches {
		if localByArch[normalizeNodeArch(a)] == "" {
			missingLocal = true
			break
		}
	}

	checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	_, checkErr := h.otaSvc.CheckNow(checkCtx)
	cancel()
	if checkErr != nil {
		return "", fmt.Errorf("remote update check failed: %w", checkErr)
	}

	needSync := missingLocal
	if !needSync {
		for _, a := range requiredArches {
			norm := normalizeNodeArch(a)
			remoteVer := h.otaSvc.CachedRemoteVersionForArch(norm)
			if remoteVer != "" && (localByArch[norm] == "" || ota.IsNewer(remoteVer, localByArch[norm])) {
				needSync = true
				break
			}
		}
	}
	if !needSync {
		return "", nil
	}

	res, err := h.otaSvc.SyncAgents(ctx, false, actorUserID)
	if err != nil {
		return "", err
	}
	return res.Version, nil
}

// evaluateNodeUpdateDecision returns "dispatch", "up_to_date", or "error" for a node
// against a resolved release. When explicitRelease is false and remote sync failed,
// it never reports "up_to_date" (so callers surface the failure instead of lying),
// while still allowing dispatch if a strictly newer local release is already cached (air-gapped).
func evaluateNodeUpdateDecision(nodeVersion, releaseVersion string, explicitRelease bool, syncErr error) string {
	var isUpToDate bool
	if explicitRelease {
		isUpToDate = strings.TrimPrefix(strings.TrimSpace(nodeVersion), "v") == strings.TrimPrefix(strings.TrimSpace(releaseVersion), "v")
	} else {
		isUpToDate = strings.TrimSpace(nodeVersion) != "" && !ota.IsNewer(releaseVersion, nodeVersion)
	}
	if !isUpToDate {
		return "dispatch"
	}
	if !explicitRelease && syncErr != nil {
		return "error"
	}
	return "up_to_date"
}

// TriggerNodeUpdate instructs a connected node to download, verify, smoke-test, and apply an agent update.
func (h *Handler) TriggerNodeUpdate(w http.ResponseWriter, r *http.Request) {
	wsID, dto, p, err := h.requireNodeControl(r, "")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	var req triggerUpdateRequest
	if r.ContentLength > 0 {
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	var syncedVersion string
	var syncErr error
	shouldSync := req.ReleaseID == nil && (req.SyncIfNeeded == nil || *req.SyncIfNeeded)
	if shouldSync {
		syncedVersion, syncErr = h.ensureLatestReleasesSynced(r.Context(), &p.UserID, []string{normalizeNodeArch(dto.Arch)})
	}

	rel, err := h.resolveReleaseForNode(r, dto, req.ReleaseID)
	if err != nil {
		if syncErr != nil {
			httpx.WriteError(w, httpx.Conflict("OTA_SYNC_FAILED", "no local agent release found and automatic sync failed: "+syncErr.Error()))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	switch evaluateNodeUpdateDecision(dto.AgentVersion, rel.Version, req.ReleaseID != nil, syncErr) {
	case "error":
		httpx.WriteError(w, httpx.Conflict("OTA_SYNC_FAILED", syncErr.Error()))
		return
	case "up_to_date":
		h.hub.SetUpdateStatus(dto.ID, NodeUpdateStatus{
			TargetVersion: rel.Version,
			Stage:         "up_to_date",
			UpdatedAt:     time.Now().UTC(),
		})
		resp := map[string]any{
			"node_id":    dto.ID,
			"release_id": rel.ID,
			"version":    rel.Version,
			"status":     "up_to_date",
		}
		if syncedVersion != "" {
			resp["synced_version"] = syncedVersion
		}
		httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}

	masterURL := h.resolvePublicURL(r)
	cmd := h.buildUpdateCommand(rel, masterURL)

	h.recordAudit(r.Context(), wsID, &dto.ID, &p.UserID, "node.update_trigger", rel.Version, map[string]any{
		"release_id": rel.ID.String(),
		"from":       dto.AgentVersion,
		"to":         rel.Version,
	}, httpx.ClientIP(r))

	if err := h.hub.SendEnvelope(dto.ID, "update", cmd); err != nil {
		httpx.WriteError(w, httpx.Conflict("UPDATE_DISPATCH_FAILED", err.Error()))
		return
	}
	h.hub.SetUpdateStatus(dto.ID, NodeUpdateStatus{
		TargetVersion: rel.Version,
		Stage:         "dispatched",
		UpdatedAt:     time.Now().UTC(),
	})
	resp := map[string]any{
		"node_id":    dto.ID,
		"release_id": rel.ID,
		"version":    rel.Version,
		"status":     "dispatched",
	}
	if syncedVersion != "" {
		resp["synced_version"] = syncedVersion
	}
	httpx.WriteJSON(w, http.StatusAccepted, resp)
}

// BatchUpdate triggers updates on multiple online nodes in a workspace.
func (h *Handler) BatchUpdate(w http.ResponseWriter, r *http.Request) {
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
	var req struct {
		NodeIDs      []uuid.UUID `json:"node_ids"`
		NodeGroup    string      `json:"node_group"`
		ReleaseID    *uuid.UUID  `json:"release_id"`
		SyncIfNeeded *bool       `json:"sync_if_needed"`
	}
	if r.ContentLength > 0 {
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}

	targets, err := h.resolveTargetNodes(r.Context(), wsID, req.NodeIDs, req.NodeGroup)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var syncErr error
	shouldSync := req.ReleaseID == nil && (req.SyncIfNeeded == nil || *req.SyncIfNeeded)
	if shouldSync {
		archSet := make(map[string]struct{})
		var onlineArches []string
		for _, n := range targets {
			if !h.hub.IsOnline(n.ID) {
				continue
			}
			norm := normalizeNodeArch(n.Arch)
			if _, seen := archSet[norm]; !seen {
				archSet[norm] = struct{}{}
				onlineArches = append(onlineArches, norm)
			}
		}
		if len(onlineArches) > 0 {
			_, syncErr = h.ensureLatestReleasesSynced(r.Context(), &p.UserID, onlineArches)
		}
	}

	masterURL := h.resolvePublicURL(r)
	results := make([]map[string]any, 0, len(targets))
	for _, n := range targets {
		if !h.hub.IsOnline(n.ID) {
			results = append(results, map[string]any{"node_id": n.ID, "name": n.Name, "status": "offline"})
			continue
		}
		rel, rErr := h.resolveReleaseForNode(r, n, req.ReleaseID)
		if rErr != nil {
			errText := rErr.Error()
			if syncErr != nil {
				errText = errText + " (auto-sync failed: " + syncErr.Error() + ")"
			}
			results = append(results, map[string]any{"node_id": n.ID, "name": n.Name, "status": "no_release", "error": errText})
			continue
		}
		switch evaluateNodeUpdateDecision(n.AgentVersion, rel.Version, req.ReleaseID != nil, syncErr) {
		case "error":
			results = append(results, map[string]any{
				"node_id": n.ID,
				"name":    n.Name,
				"status":  "error",
				"version": n.AgentVersion,
				"error":   syncErr.Error(),
			})
			continue
		case "up_to_date":
			results = append(results, map[string]any{"node_id": n.ID, "name": n.Name, "status": "up_to_date", "version": rel.Version})
			continue
		}
		cmd := h.buildUpdateCommand(rel, masterURL)
		if err := h.hub.SendEnvelope(n.ID, "update", cmd); err != nil {
			results = append(results, map[string]any{"node_id": n.ID, "name": n.Name, "status": "error", "error": err.Error()})
			continue
		}
		h.hub.SetUpdateStatus(n.ID, NodeUpdateStatus{
			TargetVersion: rel.Version,
			Stage:         "dispatched",
			UpdatedAt:     time.Now().UTC(),
		})
		h.recordAudit(r.Context(), wsID, &n.ID, &p.UserID, "node.update_trigger", rel.Version, map[string]any{"batch": true}, httpx.ClientIP(r))
		results = append(results, map[string]any{"node_id": n.ID, "name": n.Name, "status": "dispatched", "version": rel.Version})
	}
	httpx.WriteJSON(w, http.StatusAccepted, results)
}

func (h *Handler) resolveReleaseForNode(r *http.Request, dto NodeDTO, releaseID *uuid.UUID) (NodeReleaseDTO, error) {
	var rel NodeReleaseDTO
	var err error
	if releaseID != nil {
		err = h.db.QueryRow(r.Context(), `
			SELECT id, version, os, arch, filename, sha256, signature, size_bytes, release_notes, is_latest, created_at
			FROM node_releases WHERE id = $1
		`, *releaseID).Scan(
			&rel.ID, &rel.Version, &rel.OS, &rel.Arch, &rel.Filename,
			&rel.SHA256, &rel.Signature, &rel.SizeBytes, &rel.ReleaseNotes,
			&rel.IsLatest, &rel.CreatedAt,
		)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return rel, httpx.NotFound("matching agent release not found")
			}
			return rel, err
		}
		if vErr := validateReleaseForNode(rel, dto); vErr != nil {
			return rel, vErr
		}
		return rel, nil
	}

	arch := normalizeNodeArch(dto.Arch)
	err = h.db.QueryRow(r.Context(), `
		SELECT id, version, os, arch, filename, sha256, signature, size_bytes, release_notes, is_latest, created_at
		FROM node_releases
		WHERE os = 'linux' AND arch = $1
		ORDER BY is_latest DESC, created_at DESC
		LIMIT 1
	`, arch).Scan(
		&rel.ID, &rel.Version, &rel.OS, &rel.Arch, &rel.Filename,
		&rel.SHA256, &rel.Signature, &rel.SizeBytes, &rel.ReleaseNotes,
		&rel.IsLatest, &rel.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return rel, httpx.NotFound("matching agent release not found")
		}
		return rel, err
	}
	return rel, nil
}

// ImportAgentRelease verifies and persists a binary fetched by the OTA service into node_releases.
func (h *Handler) ImportAgentRelease(ctx context.Context, in ota.ImportAgentReleaseInput) (ota.ImportAgentReleaseResult, error) {
	version := strings.TrimSpace(in.Version)
	osName := strings.ToLower(strings.TrimSpace(in.OS))
	if osName == "" {
		osName = "linux"
	}
	arch := strings.ToLower(strings.TrimSpace(in.Arch))

	if !isValidReleaseVersion(version) {
		return ota.ImportAgentReleaseResult{}, fmt.Errorf("invalid agent version %q", version)
	}
	if osName != "linux" {
		return ota.ImportAgentReleaseResult{}, fmt.Errorf("unsupported agent OS %q", osName)
	}
	if arch != "amd64" && arch != "arm64" {
		return ota.ImportAgentReleaseResult{}, fmt.Errorf("unsupported agent arch %q", arch)
	}
	if len(in.Data) == 0 {
		return ota.ImportAgentReleaseResult{}, errors.New("agent binary is empty")
	}
	if int64(len(in.Data)) > h.maxBinaryBytes {
		return ota.ImportAgentReleaseResult{}, fmt.Errorf("agent binary exceeds maximum allowed size (%d bytes)", h.maxBinaryBytes)
	}

	sum := sha256.Sum256(in.Data)
	actualSHA := hex.EncodeToString(sum[:])
	expectedSHA := strings.ToLower(strings.TrimSpace(in.SHA256))
	if expectedSHA == "" || subtle.ConstantTimeCompare([]byte(actualSHA), []byte(expectedSHA)) != 1 {
		return ota.ImportAgentReleaseResult{}, fmt.Errorf("agent binary SHA-256 mismatch: expected %s, got %s", expectedSHA, actualSHA)
	}

	// Idempotency check if (version, os, arch) already exists.
	var existingID uuid.UUID
	var existingSHA string
	err := h.db.QueryRow(ctx, `
		SELECT id, sha256 FROM node_releases WHERE version = $1 AND os = $2 AND arch = $3
	`, version, osName, arch).Scan(&existingID, &existingSHA)
	if err == nil {
		if !strings.EqualFold(existingSHA, actualSHA) {
			return ota.ImportAgentReleaseResult{}, fmt.Errorf("release %s (%s/%s) already exists with a different SHA-256", version, osName, arch)
		}
		if in.IsLatest {
			tx, txErr := h.db.Begin(ctx)
			if txErr != nil {
				return ota.ImportAgentReleaseResult{}, txErr
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, txErr = tx.Exec(ctx, `UPDATE node_releases SET is_latest = FALSE WHERE os = $1 AND arch = $2`, osName, arch); txErr != nil {
				return ota.ImportAgentReleaseResult{}, txErr
			}
			if _, txErr = tx.Exec(ctx, `UPDATE node_releases SET is_latest = TRUE WHERE id = $1`, existingID); txErr != nil {
				return ota.ImportAgentReleaseResult{}, txErr
			}
			if txErr = tx.Commit(ctx); txErr != nil {
				return ota.ImportAgentReleaseResult{}, txErr
			}
		}
		return ota.ImportAgentReleaseResult{
			ReleaseID: existingID,
			Version:   version,
			OS:        osName,
			Arch:      arch,
			SHA256:    actualSHA,
			Skipped:   true,
		}, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return ota.ImportAgentReleaseResult{}, err
	}

	if err := os.MkdirAll(h.releasesDir, 0o750); err != nil {
		return ota.ImportAgentReleaseResult{}, err
	}

	releaseID := id.New()
	storedName := fmt.Sprintf("infoflow-agent-%s-%s-%s-%s", version, osName, arch, releaseID.String()[:8])
	tmpPath := filepath.Join(h.releasesDir, ".tmp-"+storedName)
	finalPath := filepath.Join(h.releasesDir, storedName)

	if err := os.WriteFile(tmpPath, in.Data, 0o640); err != nil {
		return ota.ImportAgentReleaseResult{}, err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return ota.ImportAgentReleaseResult{}, err
	}

	sigHex := h.signRelease(version, osName, arch, actualSHA)
	origName := filepath.Base(strings.TrimSpace(in.Filename))
	if origName == "." || origName == "" {
		origName = fmt.Sprintf("infoflow-agent-v%s-%s-%s", version, osName, arch)
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		_ = os.Remove(finalPath)
		return ota.ImportAgentReleaseResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if in.IsLatest {
		if _, err := tx.Exec(ctx, `UPDATE node_releases SET is_latest = FALSE WHERE os = $1 AND arch = $2`, osName, arch); err != nil {
			_ = os.Remove(finalPath)
			return ota.ImportAgentReleaseResult{}, err
		}
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO node_releases (id, version, os, arch, filename, storage_path, sha256, signature, size_bytes, release_notes, is_latest, uploaded_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`, releaseID, version, osName, arch, origName, finalPath, actualSHA, sigHex, int64(len(in.Data)), strings.TrimSpace(in.ReleaseNotes), in.IsLatest, in.ActorUserID)
	if err != nil {
		_ = os.Remove(finalPath)
		return ota.ImportAgentReleaseResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		_ = os.Remove(finalPath)
		return ota.ImportAgentReleaseResult{}, err
	}

	return ota.ImportAgentReleaseResult{
		ReleaseID: releaseID,
		Version:   version,
		OS:        osName,
		Arch:      arch,
		SHA256:    actualSHA,
		Imported:  true,
	}, nil
}

func (h *Handler) latestReleaseForArch(ctx context.Context, arch string) (NodeReleaseDTO, error) {
	normArch := normalizeNodeArch(arch)
	var rel NodeReleaseDTO
	err := h.db.QueryRow(ctx, `
		SELECT id, version, os, arch, filename, sha256, signature, size_bytes, release_notes, is_latest, created_at
		FROM node_releases
		WHERE os = 'linux' AND arch = $1
		ORDER BY is_latest DESC, created_at DESC
		LIMIT 1
	`, normArch).Scan(
		&rel.ID, &rel.Version, &rel.OS, &rel.Arch, &rel.Filename,
		&rel.SHA256, &rel.Signature, &rel.SizeBytes, &rel.ReleaseNotes,
		&rel.IsLatest, &rel.CreatedAt,
	)
	return rel, err
}

func (h *Handler) buildUpdateCommand(rel NodeReleaseDTO, masterURL string) UpdateCommandPayload {
	expUnix := time.Now().Add(15 * time.Minute).Unix()
	sig := h.signInstallerDownload(rel.ID, expUnix)
	return UpdateCommandPayload{
		ReleaseID:   rel.ID,
		Version:     rel.Version,
		DownloadURL: fmt.Sprintf("%s/api/v1/agent/releases/%s/download?exp=%d&sig=%s", strings.TrimRight(masterURL, "/"), rel.ID.String(), expUnix, sig),
		SHA256:      rel.SHA256,
		Signature:   rel.Signature,
		SizeBytes:   rel.SizeBytes,
	}
}

// DispatchLatestUpdateAll sends update commands to all online nodes with auto_update=true
// whose current agent_version is strictly older than the latest release for their arch.
func (h *Handler) DispatchLatestUpdateAll(ctx context.Context) ([]ota.AgentAutoDispatchResult, error) {
	masterURL := h.publicURL
	if masterURL == "" {
		masterURL = ota.PublicURLFromContext(ctx)
	}
	if masterURL == "" {
		return nil, errors.New("INFOFLOW_PUBLIC_URL must be configured for automatic agent OTA dispatch")
	}

	rows, err := h.db.Query(ctx, `
		SELECT id, workspace_id, name, arch, agent_version
		FROM nodes
		WHERE status = 'online' AND auto_update = TRUE
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type candidate struct {
		id      uuid.UUID
		wsID    uuid.UUID
		name    string
		arch    string
		version string
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if scanErr := rows.Scan(&c.id, &c.wsID, &c.name, &c.arch, &c.version); scanErr != nil {
			return nil, scanErr
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	results := make([]ota.AgentAutoDispatchResult, 0, len(candidates))
	for _, c := range candidates {
		if !h.hub.IsOnline(c.id) {
			results = append(results, ota.AgentAutoDispatchResult{NodeID: c.id, Name: c.name, Status: "offline"})
			continue
		}
		rel, relErr := h.latestReleaseForArch(ctx, c.arch)
		if relErr != nil {
			results = append(results, ota.AgentAutoDispatchResult{NodeID: c.id, Name: c.name, Status: "no_release", Error: relErr.Error()})
			continue
		}
		if !ota.IsNewer(rel.Version, c.version) {
			results = append(results, ota.AgentAutoDispatchResult{NodeID: c.id, Name: c.name, Status: "up_to_date", Version: c.version})
			continue
		}
		cmd := h.buildUpdateCommand(rel, masterURL)
		if sendErr := h.hub.SendEnvelope(c.id, "update", cmd); sendErr != nil {
			results = append(results, ota.AgentAutoDispatchResult{NodeID: c.id, Name: c.name, Status: "error", Error: sendErr.Error()})
			continue
		}
		h.hub.SetUpdateStatus(c.id, NodeUpdateStatus{
			TargetVersion: rel.Version,
			Stage:         "dispatched",
			UpdatedAt:     time.Now().UTC(),
		})
		h.recordAudit(ctx, c.wsID, &c.id, nil, "node.update_auto_trigger", rel.Version, map[string]any{
			"release_id": rel.ID.String(),
			"from":       c.version,
			"to":         rel.Version,
		}, "")
		results = append(results, ota.AgentAutoDispatchResult{NodeID: c.id, Name: c.name, Status: "dispatched", Version: rel.Version})
	}
	return results, nil
}

// DispatchLatestUpdateForNode dispatches the latest release to a single reconnecting node
// if and only if the release version is strictly newer than currentVersion.
func (h *Handler) DispatchLatestUpdateForNode(ctx context.Context, wsID, nodeID uuid.UUID, arch, currentVersion string) (bool, error) {
	masterURL := h.publicURL
	if masterURL == "" {
		masterURL = ota.PublicURLFromContext(ctx)
	}
	if masterURL == "" {
		return false, errors.New("INFOFLOW_PUBLIC_URL is not configured")
	}
	if !h.hub.IsOnline(nodeID) {
		return false, nil
	}
	rel, err := h.latestReleaseForArch(ctx, arch)
	if err != nil {
		return false, err
	}
	if !ota.IsNewer(rel.Version, currentVersion) {
		return false, nil
	}
	cmd := h.buildUpdateCommand(rel, masterURL)
	if err := h.hub.SendEnvelope(nodeID, "update", cmd); err != nil {
		return false, err
	}
	h.hub.SetUpdateStatus(nodeID, NodeUpdateStatus{
		TargetVersion: rel.Version,
		Stage:         "dispatched",
		UpdatedAt:     time.Now().UTC(),
	})
	h.recordAudit(ctx, wsID, &nodeID, nil, "node.update_auto_trigger", rel.Version, map[string]any{
		"release_id": rel.ID.String(),
		"from":       currentVersion,
		"to":         rel.Version,
		"reason":     "reconnect",
	}, "")
	return true, nil
}

// GetAgentOTAStatus returns agent OTA settings, cached remote manifest, and sync status.
func (h *Handler) GetAgentOTAStatus(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if err := h.requireReleaseAdmin(r.Context(), wsID, p.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if h.otaSvc == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("agent OTA service unavailable"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, h.otaSvc.Status(r.Context()))
}

// UpdateAgentOTASettings updates singleton agent OTA policy and mirror settings.
func (h *Handler) UpdateAgentOTASettings(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if err := h.requireReleaseAdmin(r.Context(), wsID, p.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if h.otaSvc == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("agent OTA service unavailable"))
		return
	}
	var patch ota.SettingsPatch
	if err := httpx.DecodeJSON(r, &patch); err != nil {
		httpx.WriteError(w, err)
		return
	}
	updated, err := h.otaSvc.SaveSettings(r.Context(), &p.UserID, patch)
	if err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_OTA_SETTINGS", err.Error()))
		return
	}
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "release.ota_settings_update", updated.EffectiveBaseURL, map[string]any{
		"auto_check_enabled":     updated.AutoCheckEnabled,
		"check_interval_minutes": updated.CheckIntervalMinutes,
		"auto_sync_releases":     updated.AutoSyncReleases,
		"auto_update_nodes":      updated.AutoUpdateNodes,
	}, httpx.ClientIP(r))
	httpx.WriteJSON(w, http.StatusOK, updated)
}

// CheckAgentOTA triggers an immediate remote agent-manifest.json check.
func (h *Handler) CheckAgentOTA(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if err := h.requireReleaseAdmin(r.Context(), wsID, p.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if h.otaSvc == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("agent OTA service unavailable"))
		return
	}
	snap, err := h.otaSvc.CheckNow(r.Context())
	if err != nil {
		httpx.WriteError(w, httpx.Conflict("OTA_CHECK_FAILED", err.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, snap)
}

type syncAgentReleasesRequest struct {
	DispatchOnline bool `json:"dispatch_online"`
}

// SyncAgentReleases downloads verified linux/amd64 and linux/arm64 binaries from the release source.
func (h *Handler) SyncAgentReleases(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	if err := h.requireReleaseAdmin(r.Context(), wsID, p.UserID); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if h.otaSvc == nil {
		httpx.WriteError(w, httpx.ServiceUnavailable("agent OTA service unavailable"))
		return
	}
	var req syncAgentReleasesRequest
	if r.ContentLength > 0 {
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, err)
			return
		}
	}
	syncCtx := ota.WithPublicURL(r.Context(), h.resolvePublicURL(r))
	res, syncErr := h.otaSvc.SyncAgents(syncCtx, req.DispatchOnline, &p.UserID)
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "release.sync", res.Version, map[string]any{
		"dispatch_online": req.DispatchOnline,
		"items":           len(res.Items),
		"had_error":       syncErr != nil,
	}, httpx.ClientIP(r))
	if syncErr != nil {
		httpx.WriteError(w, httpx.Conflict("OTA_SYNC_FAILED", syncErr.Error()))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}
