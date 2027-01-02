package node

import (
	"bytes"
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
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/db"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/ota"
	"github.com/infoflow/infoflow/backend/internal/storage"
	"github.com/jackc/pgx/v5"
)

//go:embed install_agent.sh
var installScriptTemplate string

//go:embed install_compute.sh
var computeInstallShTemplate string

//go:embed install_compute.ps1
var computeInstallPs1Template string

var (
	requireWorkspaceRoleFn     = auth.RequireWorkspaceRole
	isInstanceOwnerFn          = auth.IsInstanceOwner
	resolveUpdateTargetNodesFn = func(h *Handler, ctx context.Context, wsID uuid.UUID, nodeIDs []uuid.UUID, group string, includeCompute bool) ([]NodeDTO, error) {
		return h.resolveUpdateTargetNodes(ctx, wsID, nodeIDs, group, includeCompute)
	}
	hasBoundComputeNodeFn = func(h *Handler, ctx context.Context, wsID uuid.UUID, nodeIDs []uuid.UUID) (bool, error) {
		return h.hasBoundComputeNode(ctx, wsID, nodeIDs)
	}
	resolveReleaseForNodeFn = func(h *Handler, r *http.Request, dto NodeDTO, releaseID *uuid.UUID) (NodeReleaseDTO, error) {
		return h.resolveReleaseForNode(r, dto, releaseID)
	}
	lookupReleaseByIDFn = func(h *Handler, ctx context.Context, relID uuid.UUID) (NodeReleaseDTO, string, error) {
		return h.lookupReleaseByID(ctx, relID)
	}
	ensureLatestReleasesSyncedForTargetsFn = func(h *Handler, ctx context.Context, actorUserID *uuid.UUID, targets []releaseTarget) (string, error) {
		return h.ensureLatestReleasesSyncedForTargets(ctx, actorUserID, targets)
	}
)

type nodeReleaseUsageProvider struct {
	db *db.Manager
}

func (p nodeReleaseUsageProvider) Name() string { return "releases" }

func (p nodeReleaseUsageProvider) CountS3Objects(ctx context.Context, bucket string) (int64, error) {
	if p.db == nil || p.db.ActivePool() == nil {
		return 0, nil
	}
	var count int64
	err := p.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM node_releases
		WHERE storage_backend = 's3' AND ($1 = '' OR storage_bucket = $1)
	`, bucket).Scan(&count)
	return count, err
}

// WithStorage attaches the unified object storage service so agent releases are persisted
// to COS/S3 when enabled while keeping local disk fallback and reads for existing releases.
func (h *Handler) WithStorage(svc storage.Service) *Handler {
	h.storage = svc
	if svc != nil {
		svc.RegisterUsageProvider(nodeReleaseUsageProvider{db: h.db})
	}
	return h
}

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

const defaultComputeMaxBinaryBytes = 128 << 20 // 128 MiB for embedded local GUI

func (h *Handler) maxBinaryBytesForKind(agentKind string) int64 {
	if agentKind == NodeKindCompute && h.maxBinaryBytes < defaultComputeMaxBinaryBytes {
		return defaultComputeMaxBinaryBytes
	}
	return h.maxBinaryBytes
}

func (h *Handler) signRelease(version, osName, arch, shaHex string) string {
	mac := hmac.New(sha256.New, []byte(h.signingSecret))
	mac.Write([]byte("v1|" + version + "|" + osName + "|" + arch + "|" + shaHex))
	return hex.EncodeToString(mac.Sum(nil))
}

func (h *Handler) signReleaseForKind(agentKind, version, osName, arch, shaHex string) string {
	if normalizeNodeKind(agentKind) == NodeKindCompute {
		mac := hmac.New(sha256.New, []byte(h.signingSecret))
		mac.Write([]byte("v2|compute|" + version + "|" + osName + "|" + arch + "|" + shaHex))
		return hex.EncodeToString(mac.Sum(nil))
	}
	return h.signRelease(version, osName, arch, shaHex)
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

func normalizeNodeOS(nodeKind, platform, osName string) string {
	if normalizeNodeKind(nodeKind) != NodeKindCompute {
		return "linux"
	}
	fallback := ""
	for _, candidate := range []string{platform, osName} {
		c := strings.ToLower(strings.TrimSpace(candidate))
		if c == "" {
			continue
		}
		if c == "windows" || strings.Contains(c, "windows") || c == "win32" {
			return "windows"
		}
		if strings.Contains(c, "linux") || strings.Contains(c, "ubuntu") || strings.Contains(c, "debian") ||
			strings.Contains(c, "centos") || strings.Contains(c, "fedora") || strings.Contains(c, "alpine") ||
			strings.Contains(c, "arch") || strings.Contains(c, "rocky") || strings.Contains(c, "rhel") ||
			strings.Contains(c, "red hat") || strings.Contains(c, "opensuse") || strings.Contains(c, "suse") ||
			strings.Contains(c, "pop!_os") || strings.Contains(c, "pop_os") {
			return "linux"
		}
		if fallback == "" {
			fallback = c
		}
	}
	if fallback != "" {
		return fallback
	}
	return "linux"
}

func isAllowedReleasePlatform(agentKind, osName, arch string) bool {
	switch normalizeNodeKind(agentKind) {
	case NodeKindGateway:
		return osName == "linux" && (arch == "amd64" || arch == "arm64")
	case NodeKindCompute:
		if osName == "linux" {
			return arch == "amd64" || arch == "arm64"
		}
		if osName == "windows" {
			return arch == "amd64"
		}
		return false
	default:
		return false
	}
}

func validateReleaseForNode(rel NodeReleaseDTO, dto NodeDTO) error {
	nodeKind := normalizeNodeKind(dto.NodeKind)
	relKind := normalizeNodeKind(rel.AgentKind)
	if relKind != nodeKind {
		return httpx.BadRequest("INCOMPATIBLE_RELEASE", fmt.Sprintf("release agent_kind %q does not match node kind %q", relKind, nodeKind))
	}

	nodeArch := normalizeNodeArch(dto.Arch)
	relOS := strings.ToLower(strings.TrimSpace(rel.OS))
	relArch := normalizeNodeArch(rel.Arch)
	if !isAllowedReleasePlatform(relKind, relOS, relArch) {
		return httpx.BadRequest("INCOMPATIBLE_RELEASE", fmt.Sprintf("release %s/%s is unsupported for %s node", rel.OS, rel.Arch, nodeKind))
	}
	if nodeKind == NodeKindCompute && (strings.TrimSpace(dto.Platform) != "" || strings.TrimSpace(dto.OSName) != "") {
		nodeOS := normalizeNodeOS(nodeKind, dto.Platform, dto.OSName)
		if relOS != nodeOS {
			return httpx.BadRequest("INCOMPATIBLE_RELEASE", fmt.Sprintf("release OS %q does not match node OS %q", rel.OS, nodeOS))
		}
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

// ServeComputeInstallSh serves the Linux compute agent installer script with master URL injected.
func (h *Handler) ServeComputeInstallSh(w http.ResponseWriter, r *http.Request) {
	masterURL := h.resolvePublicURL(r)
	script := strings.ReplaceAll(computeInstallShTemplate, "__DEFAULT_MASTER_URL__", masterURL)
	script = strings.ReplaceAll(script, "\r\n", "\n")
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(script))
}

// ServeComputeInstallPs1 serves the Windows compute agent installer script with master URL injected.
func (h *Handler) ServeComputeInstallPs1(w http.ResponseWriter, r *http.Request) {
	masterURL := h.resolvePublicURL(r)
	script := strings.ReplaceAll(computeInstallPs1Template, "__DEFAULT_MASTER_URL__", masterURL)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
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
	if _, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}

	kindFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("agent_kind")))
	if kindFilter != "" && kindFilter != NodeKindGateway && kindFilter != NodeKindCompute {
		httpx.WriteError(w, httpx.BadRequest("INVALID_AGENT_KIND", "agent_kind must be 'gateway' or 'compute'"))
		return
	}

	rows, err := h.db.Query(r.Context(), `
		SELECT id, agent_kind, version, os, arch, filename, sha256, signature, size_bytes, release_notes, is_latest, uploaded_by, created_at,
		       storage_backend, storage_bucket, storage_key
		FROM node_releases
		WHERE ($1 = '' OR agent_kind = $1)
		ORDER BY created_at DESC
	`, kindFilter)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	list := make([]NodeReleaseDTO, 0)
	for rows.Next() {
		var dto NodeReleaseDTO
		if scanErr := rows.Scan(
			&dto.ID, &dto.AgentKind, &dto.Version, &dto.OS, &dto.Arch, &dto.Filename,
			&dto.SHA256, &dto.Signature, &dto.SizeBytes, &dto.ReleaseNotes,
			&dto.IsLatest, &dto.UploadedBy, &dto.CreatedAt,
			&dto.StorageBackend, &dto.StorageBucket, &dto.StorageKey,
		); scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		dto.AgentKind = normalizeNodeKind(dto.AgentKind)
		list = append(list, dto)
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, list, int64(len(list)), len(list), 0)
}

// UploadRelease stores a compiled agent binary, computes SHA-256 and HMAC signature.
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

	r.Body = http.MaxBytesReader(w, r.Body, h.maxBinaryBytesForKind(NodeKindCompute)+(2<<20))
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_UPLOAD", "failed to parse multipart upload: "+err.Error()))
		return
	}

	agentKind := normalizeNodeKind(r.FormValue("agent_kind"))
	if agentKind != NodeKindGateway && agentKind != NodeKindCompute {
		httpx.WriteError(w, httpx.BadRequest("INVALID_AGENT_KIND", "agent_kind must be 'gateway' or 'compute'"))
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
	if !isAllowedReleasePlatform(agentKind, osName, arch) {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PLATFORM", fmt.Sprintf("unsupported %s release platform %s/%s", agentKind, osName, arch)))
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
	prefix := "infoflow-agent"
	if agentKind == NodeKindCompute {
		prefix = "infoflow-compute-agent"
	}
	storedName := fmt.Sprintf("%s-%s-%s-%s-%s", prefix, version, osName, arch, releaseID.String()[:8])
	tmpPath := filepath.Join(h.releasesDir, ".tmp-"+storedName)
	finalPath := filepath.Join(h.releasesDir, storedName)

	outFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o640)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	maxBytes := h.maxBinaryBytesForKind(agentKind)
	hasher := sha256.New()
	limited := io.LimitReader(file, maxBytes+1)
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
	if written > maxBytes {
		_ = os.Remove(tmpPath)
		httpx.WriteError(w, httpx.BadRequest("BINARY_TOO_LARGE", "binary exceeds maximum allowed size"))
		return
	}

	shaHex := hex.EncodeToString(hasher.Sum(nil))
	sigHex := h.signReleaseForKind(agentKind, version, osName, arch, shaHex)
	origName := filepath.Base(header.Filename)
	if origName == "." || origName == "" {
		origName = prefix
	}

	storageBackend := storage.BackendLocal
	storageBucket := ""
	storageKey := ""
	storagePath := finalPath
	var uploadedRef storage.ObjectRef
	uploadedToS3 := false

	if h.storage != nil && h.storage.IsWriteS3() {
		key, buildErr := h.storage.BuildKey(storage.KeySpec{
			Domain:  storage.DomainReleases,
			Kind:    agentKind,
			ScopeID: osName + "-" + arch,
			RelPath: storedName,
		})
		if buildErr != nil {
			slog.Warn("failed to build COS key for release; falling back to local disk", "version", version, "err", buildErr)
		} else {
			if f, openErr := os.Open(tmpPath); openErr != nil {
				slog.Warn("failed to open temp release for COS upload; falling back to local disk", "version", version, "err", openErr)
			} else {
				ref, _, putErr := h.storage.PutObject(r.Context(), key, f, storage.PutOptions{
					ContentType:        "application/octet-stream",
					ContentDisposition: storage.BuildContentDisposition("attachment", effectiveReleaseDownloadFilename(origName, osName)),
				})
				_ = f.Close()
				if putErr != nil {
					slog.Warn("failed to upload release to COS; falling back to local disk", "version", version, "key", key, "err", putErr)
				} else {
					_ = os.Remove(tmpPath)
					storageBackend = storage.BackendS3
					storageBucket = ref.Bucket
					storageKey = ref.Key
					storagePath = ""
					uploadedRef = ref
					uploadedToS3 = true
				}
			}
		}
	}

	if !uploadedToS3 {
		if err := os.Rename(tmpPath, finalPath); err != nil {
			_ = os.Remove(tmpPath)
			httpx.WriteError(w, err)
			return
		}
	}

	cleanupFile := func() {
		if uploadedToS3 && h.storage != nil {
			_ = h.storage.DeleteObject(context.Background(), uploadedRef)
		} else {
			_ = os.Remove(finalPath)
		}
	}

	tx, err := h.db.Begin(r.Context())
	if err != nil {
		cleanupFile()
		httpx.WriteError(w, err)
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	if isLatest {
		if _, err := tx.Exec(r.Context(), `UPDATE node_releases SET is_latest = FALSE WHERE agent_kind = $1 AND os = $2 AND arch = $3`, agentKind, osName, arch); err != nil {
			cleanupFile()
			httpx.WriteError(w, err)
			return
		}
	}

	var dto NodeReleaseDTO
	err = tx.QueryRow(r.Context(), `
		INSERT INTO node_releases (id, agent_kind, version, os, arch, filename, storage_path, storage_backend, storage_bucket, storage_key, sha256, signature, size_bytes, release_notes, is_latest, uploaded_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		RETURNING id, agent_kind, version, os, arch, filename, sha256, signature, size_bytes, release_notes, is_latest, uploaded_by, created_at,
		          storage_backend, storage_bucket, storage_key
	`, releaseID, agentKind, version, osName, arch, origName, storagePath, storageBackend, storageBucket, storageKey, shaHex, sigHex, written, releaseNotes, isLatest, p.UserID).Scan(
		&dto.ID, &dto.AgentKind, &dto.Version, &dto.OS, &dto.Arch, &dto.Filename,
		&dto.SHA256, &dto.Signature, &dto.SizeBytes, &dto.ReleaseNotes,
		&dto.IsLatest, &dto.UploadedBy, &dto.CreatedAt,
		&dto.StorageBackend, &dto.StorageBucket, &dto.StorageKey,
	)
	if err != nil {
		cleanupFile()
		httpx.WriteError(w, httpx.Conflict("RELEASE_EXISTS", "failed to register release: "+err.Error()))
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		cleanupFile()
		httpx.WriteError(w, err)
		return
	}

	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "release.upload", dto.Version, map[string]any{
		"agent_kind": dto.AgentKind,
		"os":         dto.OS,
		"arch":       dto.Arch,
		"sha256":     dto.SHA256,
		"is_latest":  dto.IsLatest,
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

	var storageBackend, storageBucket, storageKey, storagePath, version string
	err = h.db.QueryRow(r.Context(), `
		DELETE FROM node_releases WHERE id = $1
		RETURNING storage_backend, storage_bucket, storage_key, storage_path, version
	`, relID).Scan(&storageBackend, &storageBucket, &storageKey, &storagePath, &version)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("release not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	if storageBackend == storage.BackendS3 && storageKey != "" && h.storage != nil {
		if delErr := h.storage.DeleteObject(r.Context(), storage.ObjectRef{
			Backend: storage.BackendS3,
			Bucket:  storageBucket,
			Key:     storageKey,
		}); delErr != nil && !errors.Is(delErr, storage.ErrObjectNotFound) && !errors.Is(delErr, os.ErrNotExist) {
			slog.Warn("failed to delete agent release from COS", "release_id", relID, "key", storageKey, "err", delErr)
		}
	} else if storagePath != "" {
		_ = os.Remove(storagePath)
	}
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

	var agentKind, osName, arch, version string
	err = tx.QueryRow(r.Context(), `SELECT agent_kind, os, arch, version FROM node_releases WHERE id = $1`, relID).Scan(&agentKind, &osName, &arch, &version)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("release not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	agentKind = normalizeNodeKind(agentKind)
	if _, err := tx.Exec(r.Context(), `UPDATE node_releases SET is_latest = FALSE WHERE agent_kind = $1 AND os = $2 AND arch = $3`, agentKind, osName, arch); err != nil {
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
	h.recordAudit(r.Context(), wsID, nil, &p.UserID, "release.set_latest", version, map[string]any{"agent_kind": agentKind, "os": osName, "arch": arch}, httpx.ClientIP(r))
	w.WriteHeader(http.StatusNoContent)
}

// GetLatestReleaseForAgent returns the latest agent release metadata.
// Publicly returns a short-lived signed download URL so install scripts can verify and download before enrolling.
func (h *Handler) GetLatestReleaseForAgent(w http.ResponseWriter, r *http.Request) {
	agentKind := normalizeNodeKind(r.URL.Query().Get("agent_kind"))
	if agentKind != NodeKindGateway && agentKind != NodeKindCompute {
		httpx.WriteError(w, httpx.BadRequest("INVALID_AGENT_KIND", "agent_kind must be 'gateway' or 'compute'"))
		return
	}
	osName := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("os")))
	if osName == "" {
		osName = "linux"
	}
	arch := normalizeNodeArch(r.URL.Query().Get("arch"))

	var dto NodeReleaseDTO
	err := h.db.QueryRow(r.Context(), `
		SELECT id, agent_kind, version, os, arch, filename, sha256, signature, size_bytes, release_notes, is_latest, created_at
		FROM node_releases
		WHERE agent_kind = $1 AND os = $2 AND arch = $3
		ORDER BY is_latest DESC, created_at DESC
		LIMIT 1
	`, agentKind, osName, arch).Scan(
		&dto.ID, &dto.AgentKind, &dto.Version, &dto.OS, &dto.Arch, &dto.Filename,
		&dto.SHA256, &dto.Signature, &dto.SizeBytes, &dto.ReleaseNotes,
		&dto.IsLatest, &dto.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("no agent release available for "+agentKind+"/"+osName+"/"+arch))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	dto.AgentKind = normalizeNodeKind(dto.AgentKind)

	expUnix := time.Now().Add(15 * time.Minute).Unix()
	sig := h.signInstallerDownload(dto.ID, expUnix)
	masterURL := h.resolvePublicURL(r)
	downloadPath := fmt.Sprintf("/api/v1/agent/releases/%s/download?exp=%d&sig=%s", dto.ID.String(), expUnix, sig)
	downloadURL := masterURL + downloadPath

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{
		"data": map[string]any{
			"release":       dto,
			"download_url":  downloadURL,
			"download_path": downloadPath,
		},
	})
}

func (h *Handler) resolveReleaseFilePath(storagePath string) (string, error) {
	trimmed := strings.TrimSpace(storagePath)
	if trimmed != "" {
		if info, err := os.Stat(trimmed); err == nil && info.Mode().IsRegular() {
			return trimmed, nil
		}
	}
	if strings.TrimSpace(h.releasesDir) == "" || trimmed == "" {
		return "", os.ErrNotExist
	}
	base := filepath.Base(strings.ReplaceAll(trimmed, "\\", "/"))
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base, "/\\") {
		return "", os.ErrNotExist
	}
	cleanDir := filepath.Clean(h.releasesDir)
	candidate := filepath.Clean(filepath.Join(cleanDir, base))
	if filepath.Dir(candidate) != cleanDir {
		return "", os.ErrNotExist
	}
	if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
		return candidate, nil
	}
	return "", os.ErrNotExist
}

func effectiveReleaseDownloadFilename(filename, osName string) string {
	name := filepath.Base(strings.TrimSpace(filename))
	if name == "" || name == "." || name == "/" {
		name = "infoflow-agent"
	}
	if strings.EqualFold(strings.TrimSpace(osName), "windows") && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		name += ".exe"
	}
	return name
}

func (h *Handler) lookupReleaseByID(ctx context.Context, relID uuid.UUID) (NodeReleaseDTO, string, error) {
	var dto NodeReleaseDTO
	var storagePath string
	err := h.db.QueryRow(ctx, `
		SELECT id, agent_kind, version, os, arch, filename, storage_path, sha256, signature, size_bytes, release_notes, is_latest, uploaded_by, created_at
		FROM node_releases
		WHERE id = $1
	`, relID).Scan(
		&dto.ID, &dto.AgentKind, &dto.Version, &dto.OS, &dto.Arch, &dto.Filename, &storagePath,
		&dto.SHA256, &dto.Signature, &dto.SizeBytes, &dto.ReleaseNotes,
		&dto.IsLatest, &dto.UploadedBy, &dto.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return NodeReleaseDTO{}, "", httpx.NotFound("release not found")
		}
		return NodeReleaseDTO{}, "", err
	}
	dto.AgentKind = normalizeNodeKind(dto.AgentKind)
	return dto, storagePath, nil
}

// GetWorkspaceReleaseDownloadURL returns a short-lived signed download URL for any workspace non-guest member.
func (h *Handler) GetWorkspaceReleaseDownloadURL(w http.ResponseWriter, r *http.Request) {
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
	if _, err := requireWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID, auth.RoleOwner, auth.RoleAdmin, auth.RoleMember); err != nil {
		httpx.WriteError(w, err)
		return
	}

	dto, storagePath, err := lookupReleaseByIDFn(h, r.Context(), relID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	if _, statErr := h.resolveReleaseFilePath(storagePath); statErr != nil {
		httpx.WriteError(w, httpx.NotFound("release binary missing on disk"))
		return
	}

	expUnix := time.Now().Add(15 * time.Minute).Unix()
	sig := h.signInstallerDownload(dto.ID, expUnix)
	masterURL := h.resolvePublicURL(r)
	downloadPath := fmt.Sprintf("/api/v1/agent/releases/%s/download?exp=%d&sig=%s", dto.ID.String(), expUnix, sig)
	downloadURL := masterURL + downloadPath

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{
		"data": map[string]any{
			"release":       dto,
			"download_url":  downloadURL,
			"download_path": downloadPath,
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

	var storageBackend, storageBucket, storageKey, storagePath, filename, osName, shaHex string
	var sizeBytes int64
	err = h.db.QueryRow(r.Context(), `
		SELECT storage_backend, storage_bucket, storage_key, storage_path, filename, os, sha256, size_bytes
		FROM node_releases WHERE id = $1
	`, relID).Scan(&storageBackend, &storageBucket, &storageKey, &storagePath, &filename, &osName, &shaHex, &sizeBytes)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.NotFound("release not found"))
			return
		}
		httpx.WriteError(w, err)
		return
	}

	var reader io.ReadCloser
	if storageBackend == storage.BackendS3 && storageKey != "" {
		if h.storage == nil {
			httpx.WriteError(w, storage.ErrNotConfigured)
			return
		}
		// Stream through the master instead of issuing a 302 redirect because the
		// agent updater disables HTTP redirects and enforces same-origin downloads.
		rc, openErr := h.storage.OpenObject(r.Context(), storage.ObjectRef{
			Backend: storage.BackendS3,
			Bucket:  storageBucket,
			Key:     storageKey,
		})
		if openErr != nil {
			if errors.Is(openErr, storage.ErrObjectNotFound) || errors.Is(openErr, os.ErrNotExist) {
				httpx.WriteError(w, httpx.NotFound("release binary missing in object storage"))
				return
			}
			httpx.WriteError(w, openErr)
			return
		}
		reader = rc
	} else {
		resolvedPath, err := h.resolveReleaseFilePath(storagePath)
		if err != nil {
			httpx.WriteError(w, httpx.NotFound("release binary missing on disk"))
			return
		}
		f, err := os.Open(resolvedPath)
		if err != nil {
			httpx.WriteError(w, httpx.NotFound("release binary missing on disk"))
			return
		}
		reader = f
	}
	defer reader.Close()

	downloadFilename := effectiveReleaseDownloadFilename(filename, osName)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", formatAttachmentDisposition(downloadFilename, "infoflow-agent"))
	w.Header().Set("Content-Length", strconv.FormatInt(sizeBytes, 10))
	w.Header().Set("X-InfoFlow-SHA256", shaHex)
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, reader)
}

type triggerUpdateRequest struct {
	ReleaseID    *uuid.UUID `json:"release_id"`
	SyncIfNeeded *bool      `json:"sync_if_needed"`
}

type releaseTarget struct {
	agentKind string
	osName    string
	arch      string
}

func (h *Handler) ensureLatestReleasesSynced(ctx context.Context, actorUserID *uuid.UUID, requiredArches []string) (string, error) {
	targets := make([]releaseTarget, 0, len(requiredArches))
	for _, a := range requiredArches {
		targets = append(targets, releaseTarget{
			agentKind: NodeKindGateway,
			osName:    "linux",
			arch:      normalizeNodeArch(a),
		})
	}
	return h.ensureLatestReleasesSyncedForTargets(ctx, actorUserID, targets)
}

func (h *Handler) ensureLatestReleasesSyncedForTargets(ctx context.Context, actorUserID *uuid.UUID, targets []releaseTarget) (string, error) {
	if h.otaSvc == nil || len(targets) == 0 {
		return "", nil
	}
	localByTarget := h.localLatestVersionsByTarget(ctx)
	missingLocal := false
	for _, t := range targets {
		if localByTarget[releasePlatformKey(t.agentKind, t.osName, t.arch)] == "" {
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
		for _, t := range targets {
			key := releasePlatformKey(t.agentKind, t.osName, t.arch)
			remoteVer := h.otaSvc.CachedRemoteVersionForTarget(t.agentKind, t.osName, t.arch)
			if remoteVer != "" && (localByTarget[key] == "" || ota.IsNewer(remoteVer, localByTarget[key])) {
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
	wsID, dto, p, err := h.requireNodeControl(r, "lifecycle")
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
		kind := normalizeNodeKind(dto.NodeKind)
		osName := normalizeNodeOS(kind, dto.Platform, dto.OSName)
		syncedVersion, syncErr = h.ensureLatestReleasesSyncedForTargets(r.Context(), &p.UserID, []releaseTarget{{
			agentKind: kind,
			osName:    osName,
			arch:      normalizeNodeArch(dto.Arch),
		}})
	}

	rel, err := resolveReleaseForNodeFn(h, r, dto, req.ReleaseID)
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

	if err := h.hub.sendMessage(dto.ID, "update", cmd); err != nil {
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

func (h *Handler) resolveUpdateTargetNodes(ctx context.Context, wsID uuid.UUID, nodeIDs []uuid.UUID, group string, includeCompute bool) ([]NodeDTO, error) {
	group = strings.TrimSpace(group)
	rows, err := h.db.Query(ctx, `
		SELECT `+nodeSelectCols+`
		FROM nodes
		WHERE status != 'revoked'
		  AND (
			(node_kind = 'gateway' AND workspace_id = $1)
			OR ($4 AND node_kind = 'compute' AND EXISTS (
				SELECT 1 FROM node_workspace_bindings b
				WHERE b.node_id = nodes.id AND b.workspace_id = $1
			))
		  )
		  AND ($2::uuid[] IS NULL OR cardinality($2::uuid[]) = 0 OR id = ANY($2::uuid[]))
		  AND ($3 = '' OR node_group = $3)
		ORDER BY name ASC
	`, wsID, nodeIDs, group, includeCompute)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]NodeDTO, 0)
	for rows.Next() {
		dto, scanErr := h.scanNodeDTO(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, dto)
	}
	return out, rows.Err()
}

func (h *Handler) hasBoundComputeNode(ctx context.Context, wsID uuid.UUID, nodeIDs []uuid.UUID) (bool, error) {
	if len(nodeIDs) == 0 {
		return false, nil
	}
	var exists bool
	err := h.db.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM nodes n
			JOIN node_workspace_bindings b ON b.node_id = n.id
			WHERE b.workspace_id = $1
			  AND n.node_kind = 'compute'
			  AND n.id = ANY($2::uuid[])
		)
	`, wsID, nodeIDs).Scan(&exists)
	return exists, err
}

// BatchUpdate triggers updates on multiple online nodes in a workspace.
func (h *Handler) BatchUpdate(w http.ResponseWriter, r *http.Request) {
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

	isSysAdmin, err := isInstanceOwnerFn(r.Context(), h.db, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	canControlCompute := isSysAdmin && p.AuthKind == auth.AuthCookie
	if len(req.NodeIDs) > 0 && !canControlCompute {
		hasCompute, cErr := hasBoundComputeNodeFn(h, r.Context(), wsID, req.NodeIDs)
		if cErr != nil {
			httpx.WriteError(w, cErr)
			return
		}
		if hasCompute {
			if !isSysAdmin {
				httpx.WriteError(w, httpx.Forbidden("ADMIN_REQUIRED", "system admin privileges are required to trigger compute node updates"))
				return
			}
			httpx.WriteError(w, httpx.Forbidden("SESSION_REQUIRED", "interactive session is required to trigger compute node updates"))
			return
		}
	}

	targets, err := resolveUpdateTargetNodesFn(h, r.Context(), wsID, req.NodeIDs, req.NodeGroup, canControlCompute)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	var syncErr error
	shouldSync := req.ReleaseID == nil && (req.SyncIfNeeded == nil || *req.SyncIfNeeded)
	if shouldSync {
		targetSet := make(map[string]struct{})
		var syncTargets []releaseTarget
		for _, n := range targets {
			if !h.hub.IsOnline(n.ID) {
				continue
			}
			kind := normalizeNodeKind(n.NodeKind)
			osName := normalizeNodeOS(kind, n.Platform, n.OSName)
			arch := normalizeNodeArch(n.Arch)
			key := releasePlatformKey(kind, osName, arch)
			if _, seen := targetSet[key]; !seen {
				targetSet[key] = struct{}{}
				syncTargets = append(syncTargets, releaseTarget{
					agentKind: kind,
					osName:    osName,
					arch:      arch,
				})
			}
		}
		if len(syncTargets) > 0 {
			_, syncErr = ensureLatestReleasesSyncedForTargetsFn(h, r.Context(), &p.UserID, syncTargets)
		}
	}

	masterURL := h.resolvePublicURL(r)
	results := make([]map[string]any, 0, len(targets))
	for _, n := range targets {
		if !h.hub.IsOnline(n.ID) {
			results = append(results, map[string]any{"node_id": n.ID, "name": n.Name, "status": "offline"})
			continue
		}
		rel, rErr := resolveReleaseForNodeFn(h, r, n, req.ReleaseID)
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
		if err := h.hub.sendMessage(n.ID, "update", cmd); err != nil {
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
			SELECT id, agent_kind, version, os, arch, filename, sha256, signature, size_bytes, release_notes, is_latest, created_at
			FROM node_releases WHERE id = $1
		`, *releaseID).Scan(
			&rel.ID, &rel.AgentKind, &rel.Version, &rel.OS, &rel.Arch, &rel.Filename,
			&rel.SHA256, &rel.Signature, &rel.SizeBytes, &rel.ReleaseNotes,
			&rel.IsLatest, &rel.CreatedAt,
		)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return rel, httpx.NotFound("matching agent release not found")
			}
			return rel, err
		}
		rel.AgentKind = normalizeNodeKind(rel.AgentKind)
		if vErr := validateReleaseForNode(rel, dto); vErr != nil {
			return rel, vErr
		}
		return rel, nil
	}

	kind := normalizeNodeKind(dto.NodeKind)
	osName := normalizeNodeOS(kind, dto.Platform, dto.OSName)
	arch := normalizeNodeArch(dto.Arch)
	err = h.db.QueryRow(r.Context(), `
		SELECT id, agent_kind, version, os, arch, filename, sha256, signature, size_bytes, release_notes, is_latest, created_at
		FROM node_releases
		WHERE agent_kind = $1 AND os = $2 AND arch = $3
		ORDER BY is_latest DESC, created_at DESC
		LIMIT 1
	`, kind, osName, arch).Scan(
		&rel.ID, &rel.AgentKind, &rel.Version, &rel.OS, &rel.Arch, &rel.Filename,
		&rel.SHA256, &rel.Signature, &rel.SizeBytes, &rel.ReleaseNotes,
		&rel.IsLatest, &rel.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return rel, httpx.NotFound("matching agent release not found")
		}
		return rel, err
	}
	rel.AgentKind = normalizeNodeKind(rel.AgentKind)
	return rel, nil
}

// ImportAgentRelease verifies and persists a binary fetched by the OTA service into node_releases.
func (h *Handler) ImportAgentRelease(ctx context.Context, in ota.ImportAgentReleaseInput) (ota.ImportAgentReleaseResult, error) {
	agentKind := normalizeNodeKind(in.AgentKind)
	if agentKind != NodeKindGateway && agentKind != NodeKindCompute {
		return ota.ImportAgentReleaseResult{}, fmt.Errorf("unsupported agent kind %q", in.AgentKind)
	}
	version := strings.TrimSpace(in.Version)
	osName := strings.ToLower(strings.TrimSpace(in.OS))
	if osName == "" {
		osName = "linux"
	}
	arch := strings.ToLower(strings.TrimSpace(in.Arch))

	if !isValidReleaseVersion(version) {
		return ota.ImportAgentReleaseResult{}, fmt.Errorf("invalid agent version %q", version)
	}
	if !isAllowedReleasePlatform(agentKind, osName, arch) {
		return ota.ImportAgentReleaseResult{}, fmt.Errorf("unsupported %s agent platform %s/%s", agentKind, osName, arch)
	}
	if len(in.Data) == 0 {
		return ota.ImportAgentReleaseResult{}, errors.New("agent binary is empty")
	}
	maxBytes := h.maxBinaryBytesForKind(agentKind)
	if int64(len(in.Data)) > maxBytes {
		return ota.ImportAgentReleaseResult{}, fmt.Errorf("agent binary exceeds maximum allowed size (%d bytes)", maxBytes)
	}

	sum := sha256.Sum256(in.Data)
	actualSHA := hex.EncodeToString(sum[:])
	expectedSHA := strings.ToLower(strings.TrimSpace(in.SHA256))
	if expectedSHA == "" || subtle.ConstantTimeCompare([]byte(actualSHA), []byte(expectedSHA)) != 1 {
		return ota.ImportAgentReleaseResult{}, fmt.Errorf("agent binary SHA-256 mismatch: expected %s, got %s", expectedSHA, actualSHA)
	}

	// Idempotency check if (agent_kind, version, os, arch) already exists.
	var existingID uuid.UUID
	var existingSHA string
	err := h.db.QueryRow(ctx, `
		SELECT id, sha256 FROM node_releases WHERE agent_kind = $1 AND version = $2 AND os = $3 AND arch = $4
	`, agentKind, version, osName, arch).Scan(&existingID, &existingSHA)
	if err == nil {
		if !strings.EqualFold(existingSHA, actualSHA) {
			return ota.ImportAgentReleaseResult{}, fmt.Errorf("release %s %s (%s/%s) already exists with a different SHA-256", agentKind, version, osName, arch)
		}
		if in.IsLatest {
			tx, txErr := h.db.Begin(ctx)
			if txErr != nil {
				return ota.ImportAgentReleaseResult{}, txErr
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, txErr = tx.Exec(ctx, `UPDATE node_releases SET is_latest = FALSE WHERE agent_kind = $1 AND os = $2 AND arch = $3`, agentKind, osName, arch); txErr != nil {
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
			AgentKind: agentKind,
			Version:   version,
			OS:        osName,
			Arch:      arch,
			SHA256:    actualSHA,
			Skipped:   true,
		}, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return ota.ImportAgentReleaseResult{}, err
	}

	releaseID := id.New()
	prefix := "infoflow-agent"
	if agentKind == NodeKindCompute {
		prefix = "infoflow-compute-agent"
	}
	storedName := fmt.Sprintf("%s-%s-%s-%s-%s", prefix, version, osName, arch, releaseID.String()[:8])

	sigHex := h.signReleaseForKind(agentKind, version, osName, arch, actualSHA)
	origName := filepath.Base(strings.TrimSpace(in.Filename))
	if origName == "." || origName == "" {
		origName = fmt.Sprintf("%s-v%s-%s-%s", prefix, version, osName, arch)
	}

	storageBackend := storage.BackendLocal
	storageBucket := ""
	storageKey := ""
	storagePath := filepath.Join(h.releasesDir, storedName)
	var uploadedRef storage.ObjectRef
	uploadedToS3 := false

	if h.storage != nil && h.storage.IsWriteS3() {
		key, buildErr := h.storage.BuildKey(storage.KeySpec{
			Domain:  storage.DomainReleases,
			Kind:    agentKind,
			ScopeID: osName + "-" + arch,
			RelPath: storedName,
		})
		if buildErr != nil {
			slog.Warn("failed to build COS key for imported release; falling back to local disk", "version", version, "err", buildErr)
		} else {
			ref, _, putErr := h.storage.PutObject(ctx, key, bytes.NewReader(in.Data), storage.PutOptions{
				ContentType:        "application/octet-stream",
				ContentDisposition: storage.BuildContentDisposition("attachment", effectiveReleaseDownloadFilename(origName, osName)),
			})
			if putErr != nil {
				slog.Warn("failed to upload imported release to COS; falling back to local disk", "version", version, "key", key, "err", putErr)
			} else {
				storageBackend = storage.BackendS3
				storageBucket = ref.Bucket
				storageKey = ref.Key
				storagePath = ""
				uploadedRef = ref
				uploadedToS3 = true
			}
		}
	}

	if !uploadedToS3 {
		if err := os.MkdirAll(h.releasesDir, 0o750); err != nil {
			return ota.ImportAgentReleaseResult{}, err
		}
		tmpPath := filepath.Join(h.releasesDir, ".tmp-"+storedName)
		if err := os.WriteFile(tmpPath, in.Data, 0o640); err != nil {
			return ota.ImportAgentReleaseResult{}, err
		}
		if err := os.Rename(tmpPath, storagePath); err != nil {
			_ = os.Remove(tmpPath)
			return ota.ImportAgentReleaseResult{}, err
		}
	}

	cleanupFile := func() {
		if uploadedToS3 && h.storage != nil {
			_ = h.storage.DeleteObject(context.Background(), uploadedRef)
		} else {
			_ = os.Remove(storagePath)
		}
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		cleanupFile()
		return ota.ImportAgentReleaseResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if in.IsLatest {
		if _, err := tx.Exec(ctx, `UPDATE node_releases SET is_latest = FALSE WHERE agent_kind = $1 AND os = $2 AND arch = $3`, agentKind, osName, arch); err != nil {
			cleanupFile()
			return ota.ImportAgentReleaseResult{}, err
		}
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO node_releases (id, agent_kind, version, os, arch, filename, storage_path, storage_backend, storage_bucket, storage_key, sha256, signature, size_bytes, release_notes, is_latest, uploaded_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
	`, releaseID, agentKind, version, osName, arch, origName, storagePath, storageBackend, storageBucket, storageKey, actualSHA, sigHex, int64(len(in.Data)), strings.TrimSpace(in.ReleaseNotes), in.IsLatest, in.ActorUserID)
	if err != nil {
		cleanupFile()
		return ota.ImportAgentReleaseResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		cleanupFile()
		return ota.ImportAgentReleaseResult{}, err
	}

	return ota.ImportAgentReleaseResult{
		ReleaseID: releaseID,
		AgentKind: agentKind,
		Version:   version,
		OS:        osName,
		Arch:      arch,
		SHA256:    actualSHA,
		Imported:  true,
	}, nil
}

func (h *Handler) latestReleaseForTarget(ctx context.Context, agentKind, osName, arch string) (NodeReleaseDTO, error) {
	normKind := normalizeNodeKind(agentKind)
	normOS := strings.ToLower(strings.TrimSpace(osName))
	if normOS == "" {
		normOS = "linux"
	}
	normArch := normalizeNodeArch(arch)
	var rel NodeReleaseDTO
	err := h.db.QueryRow(ctx, `
		SELECT id, agent_kind, version, os, arch, filename, sha256, signature, size_bytes, release_notes, is_latest, created_at
		FROM node_releases
		WHERE agent_kind = $1 AND os = $2 AND arch = $3
		ORDER BY is_latest DESC, created_at DESC
		LIMIT 1
	`, normKind, normOS, normArch).Scan(
		&rel.ID, &rel.AgentKind, &rel.Version, &rel.OS, &rel.Arch, &rel.Filename,
		&rel.SHA256, &rel.Signature, &rel.SizeBytes, &rel.ReleaseNotes,
		&rel.IsLatest, &rel.CreatedAt,
	)
	rel.AgentKind = normalizeNodeKind(rel.AgentKind)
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
		SELECT id, workspace_id, name, node_kind, os_name, platform, arch, agent_version
		FROM nodes
		WHERE status = 'online' AND auto_update = TRUE
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type candidate struct {
		id       uuid.UUID
		wsID     uuid.UUID
		name     string
		nodeKind string
		osName   string
		platform string
		arch     string
		version  string
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if scanErr := rows.Scan(&c.id, &c.wsID, &c.name, &c.nodeKind, &c.osName, &c.platform, &c.arch, &c.version); scanErr != nil {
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
		kind := normalizeNodeKind(c.nodeKind)
		osName := normalizeNodeOS(kind, c.platform, c.osName)
		rel, relErr := h.latestReleaseForTarget(ctx, kind, osName, c.arch)
		if relErr != nil {
			results = append(results, ota.AgentAutoDispatchResult{NodeID: c.id, Name: c.name, Status: "no_release", Error: relErr.Error()})
			continue
		}
		if !ota.IsNewer(rel.Version, c.version) {
			results = append(results, ota.AgentAutoDispatchResult{NodeID: c.id, Name: c.name, Status: "up_to_date", Version: c.version})
			continue
		}
		cmd := h.buildUpdateCommand(rel, masterURL)
		if sendErr := h.hub.sendMessage(c.id, "update", cmd); sendErr != nil {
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
			"agent_kind": kind,
			"from":       c.version,
			"to":         rel.Version,
		}, "")
		results = append(results, ota.AgentAutoDispatchResult{NodeID: c.id, Name: c.name, Status: "dispatched", Version: rel.Version})
	}
	return results, nil
}

var lookupNodePlatformFn = func(h *Handler, ctx context.Context, nodeID uuid.UUID) (nodeKind, osName, platform string, err error) {
	if h.db == nil || h.db.ActivePool() == nil {
		return "", "", "", errors.New("database is not configured")
	}
	err = h.db.QueryRow(ctx, `SELECT node_kind, os_name, platform FROM nodes WHERE id = $1`, nodeID).Scan(&nodeKind, &osName, &platform)
	return nodeKind, osName, platform, err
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
	dbKind, dbOS, dbPlatform, qErr := lookupNodePlatformFn(h, ctx, nodeID)
	if qErr != nil {
		return false, qErr
	}
	kind := normalizeNodeKind(dbKind)
	osName := normalizeNodeOS(kind, dbPlatform, dbOS)
	rel, err := h.latestReleaseForTarget(ctx, kind, osName, arch)
	if err != nil {
		return false, err
	}
	if !ota.IsNewer(rel.Version, currentVersion) {
		return false, nil
	}
	cmd := h.buildUpdateCommand(rel, masterURL)
	if err := h.hub.sendMessage(nodeID, "update", cmd); err != nil {
		return false, err
	}
	h.hub.SetUpdateStatus(nodeID, NodeUpdateStatus{
		TargetVersion: rel.Version,
		Stage:         "dispatched",
		UpdatedAt:     time.Now().UTC(),
	})
	h.recordAudit(ctx, wsID, &nodeID, nil, "node.update_auto_trigger", rel.Version, map[string]any{
		"release_id": rel.ID.String(),
		"agent_kind": kind,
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
