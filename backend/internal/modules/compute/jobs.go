package compute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/auth"
	"github.com/infoflow/infoflow/backend/internal/httpx"
	"github.com/infoflow/infoflow/backend/internal/id"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
	"github.com/jackc/pgx/v5"
)

const (
	DefaultJobTimeoutSec = 86400  // 24 hours
	MinJobTimeoutSec     = 60     // 60 seconds
	MaxJobTimeoutSec     = 604800 // 7 days

	minJobPriority   = -1000
	maxJobPriority   = 1000
	maxJobNameLen    = 200
	maxJobCommandLen = 32768
	maxEnvPresetLen  = 200
	maxExtraEnvVars  = 64
	maxEnvKeyLen     = 128
	maxEnvValLen     = 4096
	maxSubdirLen     = 512
)

var (
	envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	forbiddenEnvKeys = map[string]struct{}{
		"PATH":                  {},
		"LD_PRELOAD":            {},
		"LD_LIBRARY_PATH":       {},
		"LD_AUDIT":              {},
		"DYLD_INSERT_LIBRARIES": {},
		"BASH_ENV":              {},
		"ENV":                   {},
		"PROMPT_COMMAND":        {},
		"IFS":                   {},
		"COMSPEC":               {},
		"PATHEXT":               {},
	}

	validJobStatuses = map[string]struct{}{
		"queued":     {},
		"preparing":  {},
		"running":    {},
		"cancelling": {},
		"succeeded":  {},
		"failed":     {},
		"cancelled":  {},
		"timeout":    {},
	}
)

// SubmitJobRequest describes a compute job submission payload shared by HTTP and MCP handlers.
type SubmitJobRequest struct {
	NodeID                  *uuid.UUID        `json:"node_id"`
	Name                    string            `json:"name"`
	Command                 string            `json:"command"`
	EnvPreset               string            `json:"env_preset"`
	AutoInstallRequirements bool              `json:"auto_install_requirements"`
	ExtraEnv                map[string]string `json:"extra_env"`
	BundleID                *uuid.UUID        `json:"bundle_id"`
	WorkingSubdir           string            `json:"working_subdir"`
	OutputSubdir            string            `json:"output_subdir"`
	CondaEnvMode            string            `json:"conda_env_mode,omitempty"`
	CondaPythonVersion      string            `json:"conda_python_version,omitempty"`
	CondaPackages           []string          `json:"conda_packages,omitempty"`
	CondaPipPackages        []string          `json:"conda_pip_packages,omitempty"`
	CondaTorchGPU           string            `json:"conda_torch_gpu,omitempty"`
	Priority                int               `json:"priority"`
	TimeoutSec              *int              `json:"timeout_sec"`
}

type validatedJobSubmission struct {
	Name                    string
	Command                 string
	EnvPreset               string
	AutoInstallRequirements bool
	ExtraEnv                map[string]string
	BundleID                *uuid.UUID
	WorkingSubdir           string
	OutputSubdir            string
	CondaEnvMode            string
	CondaPythonVersion      string
	CondaPackages           []string
	CondaPipPackages        []string
	CondaTorchGPU           string
	Priority                int
	TimeoutSec              int
}

var (
	pythonVersionPattern = regexp.MustCompile(`^3\.[0-9]{1,2}(\.[0-9]{1,2})?$`)
	packageSpecPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\-=<>!~,\[\]:/+@]{0,127}$`)
)

// SanitizeTaskDirName converts a task name into a safe filesystem folder prefix.
// Preserves Unicode letters/digits (e.g. Chinese), strips path separators and control chars,
// replaces whitespace/punctuation with '-', collapses hyphens, and caps length at 48 runes.
func SanitizeTaskDirName(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.TrimSpace(name) {
		if unicode.IsControl(r) {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	cleaned := strings.Trim(b.String(), "-.")
	if cleaned == "" {
		return "task"
	}
	runes := []rune(cleaned)
	if len(runes) > 48 {
		cleaned = strings.Trim(string(runes[:48]), "-.")
	}
	if cleaned == "" {
		return "task"
	}
	return cleaned
}

// BuildTaskDir returns the normalized relative task directory: task/YYYY-MM-DD/<name>-<uuid>.
func BuildTaskDir(now time.Time, name string, jobID uuid.UUID) string {
	date := now.UTC().Format("2006-01-02")
	slug := SanitizeTaskDirName(name)
	return fmt.Sprintf("task/%s/%s-%s", date, slug, jobID.String())
}

func validatePythonVersion(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "3.11", nil
	}
	if !pythonVersionPattern.MatchString(v) {
		return "", httpx.BadRequest("INVALID_PYTHON_VERSION", "conda_python_version must match 3.X or 3.X.Y")
	}
	return v, nil
}

func validateTorchGPUTag(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "auto", "cu118", "cu121", "cu124", "cu126", "cu128":
		return v, nil
	default:
		return "", httpx.BadRequest("INVALID_TORCH_GPU", "torch_gpu must be one of '', 'auto', 'cu118', 'cu121', 'cu124', 'cu126', 'cu128'")
	}
}

func validatePackageSpecs(raw []string) ([]string, error) {
	if len(raw) > 64 {
		return nil, httpx.BadRequest("INVALID_PACKAGES", "at most 64 packages are allowed")
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s := strings.TrimSpace(item)
		if s == "" {
			continue
		}
		if !packageSpecPattern.MatchString(s) {
			return nil, httpx.BadRequest("INVALID_PACKAGES", fmt.Sprintf("invalid package specification %q", s))
		}
		out = append(out, s)
	}
	return out, nil
}

func validateSafeRelSubdir(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if strings.ContainsRune(raw, 0) {
		return "", httpx.BadRequest("INVALID_PATH", "subdirectory must not contain NUL bytes")
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > maxSubdirLen {
		return "", httpx.BadRequest("INVALID_PATH", "subdirectory path is too long")
	}
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		return "", httpx.BadRequest("INVALID_PATH", "subdirectory must be relative")
	}
	// Reject Windows drive letters like C:/ or C:foo.
	if len(normalized) >= 2 && ((normalized[0] >= 'A' && normalized[0] <= 'Z') || (normalized[0] >= 'a' && normalized[0] <= 'z')) && normalized[1] == ':' {
		return "", httpx.BadRequest("INVALID_PATH", "subdirectory must be relative")
	}
	parts := strings.Split(normalized, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", httpx.BadRequest("INVALID_PATH", "subdirectory must not contain parent traversal")
		}
		clean = append(clean, seg)
	}
	return strings.Join(clean, "/"), nil
}

func isReservedOutputSubdir(clean string) bool {
	if clean == "" {
		return false
	}
	first := clean
	if idx := strings.IndexByte(first, '/'); idx >= 0 {
		first = first[:idx]
	}
	switch strings.ToLower(first) {
	case "logs", "work":
		return true
	default:
		return false
	}
}

func isForbiddenEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	if strings.HasPrefix(upper, "INFOFLOW_") {
		return true
	}
	_, blocked := forbiddenEnvKeys[upper]
	return blocked
}

// ValidateJobSubmission validates a compute job submission request without touching the database.
func (h *Handler) ValidateJobSubmission(req SubmitJobRequest) error {
	_, err := validateJobSubmission(req)
	return err
}

func validateJobSubmission(req SubmitJobRequest) (validatedJobSubmission, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > maxJobNameLen {
		return validatedJobSubmission{}, httpx.BadRequest("INVALID_NAME", "name must be between 1 and 200 characters")
	}
	cmd := strings.TrimSpace(req.Command)
	if cmd == "" || len(cmd) > maxJobCommandLen {
		return validatedJobSubmission{}, httpx.BadRequest("INVALID_COMMAND", "command must be between 1 and 32768 bytes")
	}
	envPreset := strings.TrimSpace(req.EnvPreset)
	if len(envPreset) > maxEnvPresetLen {
		return validatedJobSubmission{}, httpx.BadRequest("INVALID_ENV_PRESET", "env_preset is too long")
	}
	for _, r := range envPreset {
		if unicode.IsControl(r) {
			return validatedJobSubmission{}, httpx.BadRequest("INVALID_ENV_PRESET", "env_preset must not contain control characters")
		}
	}

	timeoutSec := DefaultJobTimeoutSec
	if req.TimeoutSec != nil {
		timeoutSec = *req.TimeoutSec
	}
	if timeoutSec < MinJobTimeoutSec || timeoutSec > MaxJobTimeoutSec {
		return validatedJobSubmission{}, httpx.BadRequest("INVALID_TIMEOUT", "timeout_sec must be between 60 and 604800 seconds")
	}
	if req.Priority < minJobPriority || req.Priority > maxJobPriority {
		return validatedJobSubmission{}, httpx.BadRequest("INVALID_PRIORITY", "priority must be between -1000 and 1000")
	}

	if len(req.ExtraEnv) > maxExtraEnvVars {
		return validatedJobSubmission{}, httpx.BadRequest("TOO_MANY_ENV_VARS", fmt.Sprintf("extra_env supports at most %d entries", maxExtraEnvVars))
	}
	cleanEnv := make(map[string]string, len(req.ExtraEnv))
	for k, v := range req.ExtraEnv {
		if len(k) == 0 || len(k) > maxEnvKeyLen || !envKeyPattern.MatchString(k) {
			return validatedJobSubmission{}, httpx.BadRequest("INVALID_ENV_KEY", fmt.Sprintf("invalid environment variable key %q", k))
		}
		if isForbiddenEnvKey(k) {
			return validatedJobSubmission{}, httpx.BadRequest("INVALID_ENV_KEY", fmt.Sprintf("environment variable key %q is reserved", k))
		}
		if len(v) > maxEnvValLen || strings.ContainsRune(v, 0) {
			return validatedJobSubmission{}, httpx.BadRequest("INVALID_ENV_VALUE", fmt.Sprintf("invalid value for environment variable %q", k))
		}
		cleanEnv[k] = v
	}

	workingSubdir, err := validateSafeRelSubdir(req.WorkingSubdir)
	if err != nil {
		return validatedJobSubmission{}, err
	}
	outputSubdir, err := validateSafeRelSubdir(req.OutputSubdir)
	if err != nil {
		return validatedJobSubmission{}, err
	}
	if outputSubdir == "" {
		outputSubdir = "outputs"
	} else if isReservedOutputSubdir(outputSubdir) {
		return validatedJobSubmission{}, httpx.BadRequest("INVALID_PATH", "output_subdir must not use reserved directory 'logs' or 'work'")
	}

	condaMode := strings.ToLower(strings.TrimSpace(req.CondaEnvMode))
	if condaMode == "" {
		condaMode = "existing"
	}
	if condaMode != "existing" && condaMode != "per_task" {
		return validatedJobSubmission{}, httpx.BadRequest("INVALID_CONDA_MODE", "conda_env_mode must be 'existing' or 'per_task'")
	}
	var condaPyVer string
	var condaPkgs []string
	var condaPipPkgs []string
	var condaTorchGPU string
	if condaMode == "per_task" {
		condaPyVer, err = validatePythonVersion(req.CondaPythonVersion)
		if err != nil {
			return validatedJobSubmission{}, err
		}
		condaPkgs, err = validatePackageSpecs(req.CondaPackages)
		if err != nil {
			return validatedJobSubmission{}, err
		}
		condaPipPkgs, err = validatePackageSpecs(req.CondaPipPackages)
		if err != nil {
			return validatedJobSubmission{}, err
		}
		condaTorchGPU, err = validateTorchGPUTag(req.CondaTorchGPU)
		if err != nil {
			return validatedJobSubmission{}, err
		}
	} else {
		condaPkgs = []string{}
		condaPipPkgs = []string{}
	}

	return validatedJobSubmission{
		Name:                    name,
		Command:                 cmd,
		EnvPreset:               envPreset,
		AutoInstallRequirements: req.AutoInstallRequirements,
		ExtraEnv:                cleanEnv,
		BundleID:                req.BundleID,
		WorkingSubdir:           workingSubdir,
		OutputSubdir:            outputSubdir,
		CondaEnvMode:            condaMode,
		CondaPythonVersion:      condaPyVer,
		CondaPackages:           condaPkgs,
		CondaPipPackages:        condaPipPkgs,
		CondaTorchGPU:           condaTorchGPU,
		Priority:                req.Priority,
		TimeoutSec:              timeoutSec,
	}, nil
}

const jobSelectCols = `
	j.id, j.workspace_id, j.node_id, COALESCE(n.name, j.node_name_snapshot, ''), j.node_name_snapshot,
	j.submitted_by, COALESCE(u.name, ''),
	j.source, j.name, j.command, j.env_preset, j.auto_install_requirements,
	j.extra_env, j.bundle_id, j.working_subdir, j.output_subdir,
	j.task_dir, j.conda_env_mode, j.conda_python_version, j.conda_packages, j.conda_pip_packages, j.conda_torch_gpu,
	j.status, j.priority, j.timeout_sec, j.exit_code, j.error_message,
	j.log_tail, j.artifacts_purged, j.artifacts_summary,
	j.artifacts_storage_backend, j.artifacts_storage_bucket, j.artifacts_storage_prefix,
	j.artifacts_archive_status, j.artifacts_archive_error, j.artifacts_manifest,
	j.artifacts_archived_at, j.artifacts_expires_at,
	j.gpu_peak_util, j.gpu_peak_mem_mb,
	j.queued_at, j.started_at, j.finished_at, j.created_at, j.updated_at
`

const insertJobSQL = `
	WITH inserted AS (
		INSERT INTO compute_jobs (
			id, workspace_id, node_id, node_name_snapshot, submitted_by, source, name, command,
			env_preset, auto_install_requirements, extra_env, bundle_id,
			working_subdir, output_subdir, task_dir, conda_env_mode, conda_python_version, conda_packages, conda_pip_packages, conda_torch_gpu,
			status, priority, timeout_sec
		) VALUES (
			$1, $2, $3, COALESCE((SELECT name FROM nodes WHERE id = $3), ''), $4, $5, $6, $7,
			$8, $9, $10::jsonb, $11,
			$12, $13, $14, $15, $16, $17::jsonb, $18::jsonb, $19,
			'queued', $20, $21
		)
		RETURNING *
	)
	SELECT ` + jobSelectCols + `
	FROM inserted j
	LEFT JOIN nodes n ON n.id = j.node_id
	LEFT JOIN users u ON u.id = j.submitted_by
`

const cancelQueuedJobSQL = `
	WITH updated AS (
		UPDATE compute_jobs
		SET status = 'cancelled', finished_at = NOW(), updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2 AND status = 'queued'
		RETURNING *
	)
	SELECT ` + jobSelectCols + `
	FROM updated j
	LEFT JOIN nodes n ON n.id = j.node_id
	LEFT JOIN users u ON u.id = j.submitted_by
`

const cancelActiveJobSQL = `
	WITH updated AS (
		UPDATE compute_jobs
		SET status = 'cancelling', updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2 AND status IN ('preparing', 'running')
		RETURNING *
	)
	SELECT ` + jobSelectCols + `
	FROM updated j
	LEFT JOIN nodes n ON n.id = j.node_id
	LEFT JOIN users u ON u.id = j.submitted_by
`

const updateJobPrioritySQL = `
	WITH updated AS (
		UPDATE compute_jobs
		SET priority = $3, updated_at = NOW()
		WHERE id = $1 AND workspace_id = $2 AND status = 'queued'
		RETURNING *
	)
	SELECT ` + jobSelectCols + `
	FROM updated j
	LEFT JOIN nodes n ON n.id = j.node_id
	LEFT JOIN users u ON u.id = j.submitted_by
`

func scanJobDTO(row interface{ Scan(dest ...any) error }) (JobDTO, error) {
	var dto JobDTO
	var envRaw, condaPkgsRaw, condaPipPkgsRaw, summaryRaw, manifestRaw []byte
	err := row.Scan(
		&dto.ID, &dto.WorkspaceID, &dto.NodeID, &dto.NodeName, &dto.NodeNameSnapshot,
		&dto.SubmittedBy, &dto.SubmitterName,
		&dto.Source, &dto.Name, &dto.Command, &dto.EnvPreset, &dto.AutoInstallRequirements,
		&envRaw, &dto.BundleID, &dto.WorkingSubdir, &dto.OutputSubdir,
		&dto.TaskDir, &dto.CondaEnvMode, &dto.CondaPythonVersion, &condaPkgsRaw, &condaPipPkgsRaw, &dto.CondaTorchGPU,
		&dto.Status, &dto.Priority, &dto.TimeoutSec, &dto.ExitCode, &dto.ErrorMessage,
		&dto.LogTail, &dto.ArtifactsPurged, &summaryRaw,
		&dto.ArtifactsStorageBackend, &dto.ArtifactsStorageBucket, &dto.ArtifactsStoragePrefix,
		&dto.ArtifactsArchiveStatus, &dto.ArtifactsArchiveError, &manifestRaw,
		&dto.ArtifactsArchivedAt, &dto.ArtifactsExpiresAt,
		&dto.GPUPeakUtil, &dto.GPUPeakMemMB,
		&dto.QueuedAt, &dto.StartedAt, &dto.FinishedAt, &dto.CreatedAt, &dto.UpdatedAt,
	)
	if err != nil {
		return dto, err
	}
	if len(envRaw) > 0 {
		_ = json.Unmarshal(envRaw, &dto.ExtraEnv)
	}
	if dto.ExtraEnv == nil {
		dto.ExtraEnv = map[string]string{}
	}
	if len(condaPkgsRaw) > 0 {
		_ = json.Unmarshal(condaPkgsRaw, &dto.CondaPackages)
	}
	if len(condaPipPkgsRaw) > 0 {
		_ = json.Unmarshal(condaPipPkgsRaw, &dto.CondaPipPackages)
	}
	if len(summaryRaw) > 0 {
		_ = json.Unmarshal(summaryRaw, &dto.ArtifactsSummary)
	}
	if dto.ArtifactsSummary == nil {
		dto.ArtifactsSummary = map[string]any{}
	}
	if len(manifestRaw) > 0 {
		_ = json.Unmarshal(manifestRaw, &dto.ArtifactsManifest)
	}
	if dto.ArtifactsManifest == nil {
		dto.ArtifactsManifest = []ArtifactManifestEntry{}
	}
	return dto, nil
}

func redactJobForViewer(dto JobDTO, viewerUserID uuid.UUID, isAdmin bool) JobDTO {
	dto.IsMine = dto.SubmittedBy != nil && *dto.SubmittedBy == viewerUserID
	if !isAdmin && !dto.IsMine {
		dto.Command = ""
		dto.AutoInstallRequirements = false
		dto.ExtraEnv = map[string]string{}
		dto.BundleID = nil
		dto.WorkingSubdir = ""
		dto.OutputSubdir = ""
		dto.TaskDir = ""
		dto.CondaPythonVersion = ""
		dto.CondaPackages = nil
		dto.CondaPipPackages = nil
		dto.CondaTorchGPU = ""
		dto.ErrorMessage = ""
		dto.LogTail = ""
		dto.ArtifactsSummary = map[string]any{}
		dto.ArtifactsStorageBucket = ""
		dto.ArtifactsStoragePrefix = ""
		dto.ArtifactsArchiveError = ""
		dto.ArtifactsManifest = []ArtifactManifestEntry{}
	}
	return dto
}

const queryJobReadSQL = `
	SELECT ` + jobSelectCols + `
	FROM compute_jobs j
	LEFT JOIN nodes n ON n.id = j.node_id
	LEFT JOIN users u ON u.id = j.submitted_by
	WHERE j.id = $1 AND j.workspace_id = $2
`

const queryJobForWriteSQL = `
	SELECT ` + jobSelectCols + `
	FROM compute_jobs j
	LEFT JOIN nodes n ON n.id = j.node_id
	LEFT JOIN users u ON u.id = j.submitted_by
	WHERE j.id = $1 AND j.workspace_id = $2
	FOR KEY SHARE OF j
`

const validateBundleSQL = `
	SELECT storage_mode, node_id, upload_status
	FROM compute_bundles
	WHERE id = $1 AND workspace_id = $2
	FOR KEY SHARE
`

func (h *Handler) queryJobInWorkspace(ctx context.Context, wsID, jobID uuid.UUID) (JobDTO, error) {
	return h.scanJobByQuery(ctx, queryJobReadSQL, wsID, jobID)
}

func (h *Handler) queryJobInWorkspaceForWrite(ctx context.Context, wsID, jobID uuid.UUID) (JobDTO, error) {
	return h.scanJobByQuery(ctx, queryJobForWriteSQL, wsID, jobID)
}

func (h *Handler) scanJobByQuery(ctx context.Context, sql string, wsID, jobID uuid.UUID) (JobDTO, error) {
	row := h.db.QueryRow(ctx, sql, jobID, wsID)
	dto, err := scanJobDTO(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return JobDTO{}, httpx.NotFound("compute job not found")
		}
		return JobDTO{}, err
	}
	return dto, nil
}

func (h *Handler) authorizeJobNode(ctx context.Context, wsID, nodeID, userID uuid.UUID, requireAdmin bool) (ComputeAccess, error) {
	access, err := h.AuthorizeComputeAccess(ctx, wsID, nodeID, userID, requireAdmin)
	if err == nil || requireAdmin {
		return access, err
	}
	var apiErr *httpx.APIError
	if errors.As(err, &apiErr) && apiErr.Code == "NODE_DISABLED" {
		if adminAccess, adminErr := h.AuthorizeComputeAccess(ctx, wsID, nodeID, userID, true); adminErr == nil {
			return adminAccess, nil
		}
	}
	return ComputeAccess{}, err
}

func (h *Handler) authorizeJobNodePtr(ctx context.Context, wsID uuid.UUID, job JobDTO, userID uuid.UUID, requireAdmin bool) (ComputeAccess, error) {
	if job.NodeID != nil {
		return h.authorizeJobNode(ctx, wsID, *job.NodeID, userID, requireAdmin)
	}
	wsRole, err := getWorkspaceRoleFn(ctx, h.db, wsID, userID)
	if err != nil {
		return ComputeAccess{}, err
	}
	if wsRole != auth.RoleOwner && wsRole != auth.RoleAdmin && wsRole != auth.RoleMember {
		return ComputeAccess{}, httpx.Forbidden("FORBIDDEN", "guests cannot access compute jobs")
	}
	isSysAdmin, err := isInstanceOwnerFn(ctx, h.db, userID)
	if err != nil {
		return ComputeAccess{}, err
	}
	isWSAdmin := auth.IsWorkspaceManager(wsRole)
	if requireAdmin && !isWSAdmin {
		return ComputeAccess{}, httpx.Forbidden("FORBIDDEN", "workspace owner or admin role is required")
	}
	if !isWSAdmin && (job.SubmittedBy == nil || *job.SubmittedBy != userID) {
		return ComputeAccess{}, httpx.Forbidden("FORBIDDEN", "not authorized to access this compute job")
	}
	return ComputeAccess{
		WorkspaceRole: wsRole,
		IsSystemAdmin: isSysAdmin,
		IsAdmin:       isWSAdmin,
	}, nil
}

func (h *Handler) validateBundleForJob(ctx context.Context, wsID, nodeID, bundleID uuid.UUID) error {
	var storageMode, uploadStatus string
	var bundleNodeID *uuid.UUID
	err := h.db.QueryRow(ctx, validateBundleSQL, bundleID, wsID).Scan(&storageMode, &bundleNodeID, &uploadStatus)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.NotFound("bundle not found")
		}
		return err
	}
	switch storageMode {
	case "s3_stored":
		if uploadStatus != "ready" {
			return httpx.Conflict("BUNDLE_NOT_READY", "S3 bundle upload is not yet complete")
		}
		return nil
	case "node_cached":
		if bundleNodeID == nil || *bundleNodeID != nodeID {
			return httpx.NotFound("bundle not found on this compute node")
		}
		return nil
	default:
		return httpx.NewError(http.StatusGone, "BUNDLE_PURGED", "bundle has been purged")
	}
}

// LoadJob loads a compute job scoped to a workspace without applying viewer redaction.
func (h *Handler) LoadJob(ctx context.Context, wsID, jobID uuid.UUID) (JobDTO, error) {
	return h.queryJobInWorkspace(ctx, wsID, jobID)
}

// RedactJobForViewer sets IsMine and clears private job fields for non-admin viewers of other members' jobs.
func RedactJobForViewer(dto JobDTO, viewerUserID uuid.UUID, isAdmin bool) JobDTO {
	return redactJobForViewer(dto, viewerUserID, isAdmin)
}

func normalizeJobSource(source string) string {
	switch strings.ToLower(strings.TrimSpace(source)) {
	case "mcp":
		return "mcp"
	case "api":
		return "api"
	default:
		return "web"
	}
}

// CreateJob validates and enqueues a compute job using the provided source ("web", "api", or "mcp").
// Callers must authorize access to the target compute node first and record their own audit log.
func (h *Handler) CreateJob(ctx context.Context, wsID, nodeID, userID uuid.UUID, source string, req SubmitJobRequest) (JobDTO, error) {
	valid, err := validateJobSubmission(req)
	if err != nil {
		return JobDTO{}, err
	}
	if valid.BundleID != nil {
		if err := h.validateBundleForJob(ctx, wsID, nodeID, *valid.BundleID); err != nil {
			return JobDTO{}, err
		}
	}

	if valid.CondaEnvMode == "per_task" {
		binding, bErr := loadBindingFn(ctx, h.db, wsID, nodeID)
		if bErr != nil {
			return JobDTO{}, bErr
		}
		if !binding.AllowTaskCondaEnv {
			return JobDTO{}, httpx.Forbidden("TASK_CONDA_DISABLED", "per-task Conda environment creation is disabled for this workspace")
		}
		var cfgRaw []byte
		if qErr := h.db.QueryRow(ctx, `SELECT compute_config FROM nodes WHERE id = $1`, nodeID).Scan(&cfgRaw); qErr == nil && len(cfgRaw) > 2 {
			var cc node.ComputeConfig
			if json.Unmarshal(cfgRaw, &cc) == nil && cc.AllowRemoteEnvManage != nil && !*cc.AllowRemoteEnvManage {
				return JobDTO{}, httpx.Forbidden("ENV_MANAGE_HOST_DISABLED", "remote environment management is disabled on this compute node")
			}
		}
	}

	envJSON, err := json.Marshal(valid.ExtraEnv)
	if err != nil {
		return JobDTO{}, err
	}
	pkgsJSON, err := json.Marshal(valid.CondaPackages)
	if err != nil {
		return JobDTO{}, err
	}
	pipPkgsJSON, err := json.Marshal(valid.CondaPipPackages)
	if err != nil {
		return JobDTO{}, err
	}

	jobID := id.New()
	taskDir := BuildTaskDir(time.Now().UTC(), valid.Name, jobID)
	dto, err := scanJobDTO(h.db.QueryRow(ctx, insertJobSQL,
		jobID, wsID, nodeID, userID, normalizeJobSource(source), valid.Name, valid.Command,
		valid.EnvPreset, valid.AutoInstallRequirements, envJSON, valid.BundleID,
		valid.WorkingSubdir, valid.OutputSubdir, taskDir, valid.CondaEnvMode, valid.CondaPythonVersion, pkgsJSON, pipPkgsJSON, valid.CondaTorchGPU,
		valid.Priority, valid.TimeoutSec,
	))
	if err != nil {
		return JobDTO{}, err
	}
	dto.IsMine = true

	if h.hub != nil && h.hub.IsOnline(nodeID) {
		go func() {
			dispatchCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = h.TryDispatchNode(dispatchCtx, nodeID)
		}()
	}
	return dto, nil
}

// SubmitJob validates and enqueues a compute job for a bound compute node.
// Queued jobs may be submitted while the target node is offline (e.g. referencing a cached bundle).
func (h *Handler) SubmitJob(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())

	var urlNodeID uuid.UUID
	if rawNode := strings.TrimSpace(chi.URLParam(r, "nodeId")); rawNode != "" {
		parsed, pErr := id.Parse(rawNode)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid nodeId identifier"))
			return
		}
		urlNodeID = parsed
	}

	var req SubmitJobRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}

	nodeID := urlNodeID
	if nodeID == uuid.Nil && req.NodeID != nil {
		nodeID = *req.NodeID
	}
	if nodeID == uuid.Nil {
		httpx.WriteError(w, httpx.BadRequest("INVALID_NODE_ID", "node_id is required"))
		return
	}
	if urlNodeID != uuid.Nil && req.NodeID != nil && *req.NodeID != uuid.Nil && *req.NodeID != urlNodeID {
		httpx.WriteError(w, httpx.BadRequest("NODE_MISMATCH", "node_id does not match URL parameter"))
		return
	}

	if _, err := h.AuthorizeComputeAccess(r.Context(), wsID, nodeID, p.UserID, false); err != nil {
		httpx.WriteError(w, err)
		return
	}

	source := "web"
	if p.AuthKind == auth.AuthPAT {
		source = "api"
	}

	dto, err := h.CreateJob(r.Context(), wsID, nodeID, p.UserID, source, req)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	// Never log extra_env values in audit details.
	auditDetails := map[string]any{
		"job_id":                    dto.ID.String(),
		"source":                    dto.Source,
		"env_preset":                dto.EnvPreset,
		"auto_install_requirements": dto.AutoInstallRequirements,
		"timeout_sec":               dto.TimeoutSec,
		"priority":                  dto.Priority,
	}
	if dto.BundleID != nil {
		auditDetails["bundle_id"] = dto.BundleID.String()
	}
	h.recordAudit(r.Context(), wsID, &nodeID, &p.UserID, "compute.job.submit", dto.Name, auditDetails, httpx.ClientIP(r))

	httpx.WriteJSON(w, http.StatusCreated, dto)
}

// ListJobs lists compute jobs in a workspace. Non-admin members only see jobs on nodes they
// are authorized to access, with sensitive fields redacted for other members' jobs.
func (h *Handler) ListJobs(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())
	wsRole, err := getWorkspaceRoleFn(r.Context(), h.db, wsID, p.UserID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if wsRole != auth.RoleOwner && wsRole != auth.RoleAdmin && wsRole != auth.RoleMember {
		httpx.WriteError(w, httpx.Forbidden("FORBIDDEN", "guests cannot access compute jobs"))
		return
	}
	isAdmin := auth.IsWorkspaceManager(wsRole)

	var nodeFilter *uuid.UUID
	if raw := strings.TrimSpace(r.URL.Query().Get("node_id")); raw != "" {
		parsed, pErr := id.Parse(raw)
		if pErr != nil {
			httpx.WriteError(w, httpx.BadRequest("INVALID_ID", "invalid node_id identifier"))
			return
		}
		nodeFilter = &parsed
	}
	statusFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	if statusFilter != "" {
		if _, ok := validJobStatuses[statusFilter]; !ok {
			httpx.WriteError(w, httpx.BadRequest("INVALID_STATUS", "invalid job status filter"))
			return
		}
	}
	mineOnly := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("mine")), "true") || strings.TrimSpace(r.URL.Query().Get("mine")) == "1"
	limit, offset := httpx.ParsePagination(r, 50, 200)

	args := []any{wsID, nodeFilter, statusFilter, mineOnly, p.UserID}
	whereACL := ""
	if !isAdmin {
		whereACL = `
		  AND (
			(j.node_id IS NULL AND j.submitted_by = $5)
			OR EXISTS (
				SELECT 1 FROM node_workspace_bindings b
				JOIN compute_node_members m
				  ON m.workspace_id = b.workspace_id AND m.node_id = b.node_id AND m.user_id = $5
				WHERE b.workspace_id = j.workspace_id AND b.node_id = j.node_id AND b.enabled = TRUE
			)
		  )`
	}

	countSQL := `
		SELECT COUNT(*)
		FROM compute_jobs j
		WHERE j.workspace_id = $1
		  AND ($2::uuid IS NULL OR j.node_id = $2::uuid)
		  AND ($3 = '' OR j.status = $3)
		  AND (NOT $4::boolean OR j.submitted_by = $5)` + whereACL

	var total int64
	if err := h.db.QueryRow(r.Context(), countSQL, args...).Scan(&total); err != nil {
		httpx.WriteError(w, err)
		return
	}

	listSQL := `
		SELECT ` + jobSelectCols + `
		FROM compute_jobs j
		LEFT JOIN nodes n ON n.id = j.node_id
		LEFT JOIN users u ON u.id = j.submitted_by
		WHERE j.workspace_id = $1
		  AND ($2::uuid IS NULL OR j.node_id = $2::uuid)
		  AND ($3 = '' OR j.status = $3)
		  AND (NOT $4::boolean OR j.submitted_by = $5)` + whereACL + `
		ORDER BY j.created_at DESC, j.id DESC
		LIMIT $6 OFFSET $7`

	listArgs := append(args, limit, offset)
	rows, err := h.db.Query(r.Context(), listSQL, listArgs...)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	defer rows.Close()

	items := make([]JobDTO, 0)
	for rows.Next() {
		dto, scanErr := scanJobDTO(rows)
		if scanErr != nil {
			httpx.WriteError(w, scanErr)
			return
		}
		items = append(items, redactJobForViewer(dto, p.UserID, isAdmin))
	}
	if err := rows.Err(); err != nil {
		httpx.WriteError(w, err)
		return
	}
	httpx.WriteList(w, http.StatusOK, items, total, limit, offset)
}

// GetJob returns one compute job scoped to the workspace, redacting sensitive fields for other members.
func (h *Handler) GetJob(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	jobID, err := httpx.ParseUUIDParam(r, "jobId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())

	dto, err := h.queryJobInWorkspace(r.Context(), wsID, jobID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	access, err := h.authorizeJobNodePtr(r.Context(), wsID, dto, p.UserID, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}

	httpx.WriteJSON(w, http.StatusOK, redactJobForViewer(dto, p.UserID, access.IsAdmin))
}

func isTerminalJobStatus(status string) bool {
	switch status {
	case "succeeded", "failed", "cancelled", "timeout":
		return true
	default:
		return false
	}
}

// CancelJobForActor atomically transitions a compute job to cancelled (from queued) or
// cancelling (from preparing/running), enforcing RBAC, optional allow_mcp, and own-job rules.
// Returns prevStatus="" when the job was already in cancelling state.
func (h *Handler) CancelJobForActor(ctx context.Context, wsID, jobID, userID uuid.UUID, requireAllowMCP bool) (JobDTO, string, error) {
	for attempt := 0; attempt < 2; attempt++ {
		job, err := h.queryJobInWorkspaceForWrite(ctx, wsID, jobID)
		if err != nil {
			return JobDTO{}, "", err
		}
		var access ComputeAccess
		if requireAllowMCP {
			if job.NodeID == nil {
				return JobDTO{}, "", httpx.Conflict("JOB_NODE_DELETED", "compute node has been deleted")
			}
			access, err = h.AuthorizeComputeAccess(ctx, wsID, *job.NodeID, userID, false)
			if err != nil {
				return JobDTO{}, "", err
			}
			if !access.AllowMCP {
				return JobDTO{}, "", httpx.Forbidden("MCP_DISABLED", "MCP access is disabled for this compute node")
			}
		} else {
			access, err = h.authorizeJobNodePtr(ctx, wsID, job, userID, false)
			if err != nil {
				return JobDTO{}, "", err
			}
		}
		isOwner := job.SubmittedBy != nil && *job.SubmittedBy == userID
		if !access.IsAdmin && !isOwner {
			return JobDTO{}, "", httpx.Forbidden("FORBIDDEN", "only the submitter or workspace admin can cancel this job")
		}

		if isTerminalJobStatus(job.Status) {
			return JobDTO{}, "", httpx.Conflict("JOB_ALREADY_FINISHED", "compute job has already finished")
		}
		if job.Status == "cancelling" {
			job.IsMine = isOwner
			return job, "", nil
		}

		if job.Status == "queued" {
			updated, uErr := scanJobDTO(h.db.QueryRow(ctx, cancelQueuedJobSQL, jobID, wsID))
			if errors.Is(uErr, pgx.ErrNoRows) {
				continue
			}
			if uErr != nil {
				return JobDTO{}, "", uErr
			}
			updated.IsMine = isOwner
			h.untrackActiveJob(jobID)
			h.emitLog(jobID, LogChunk{JobID: jobID, Stream: "system", Data: "job cancelled\n", Timestamp: time.Now().UTC(), EOF: true})
			h.publishEvent(ctx, wsID, "compute.job.finished", updated.ID, updated.SubmittedBy)
			return updated, "queued", nil
		}

		updated, uErr := scanJobDTO(h.db.QueryRow(ctx, cancelActiveJobSQL, jobID, wsID))
		if errors.Is(uErr, pgx.ErrNoRows) {
			continue
		}
		if uErr != nil {
			return JobDTO{}, "", uErr
		}
		updated.IsMine = isOwner
		if updated.NodeID != nil {
			h.sendJobCancel(*updated.NodeID, updated.WorkspaceID, updated.ID)
		}
		return updated, job.Status, nil
	}

	return JobDTO{}, "", httpx.Conflict("JOB_STATE_CHANGED", "job state changed concurrently, please retry")
}

// CancelJob cancels a queued job directly or transitions preparing/running jobs to cancelling
// and sends compute.job_cancel to the compute agent.
func (h *Handler) CancelJob(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	jobID, err := httpx.ParseUUIDParam(r, "jobId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())

	updated, prevStatus, err := h.CancelJobForActor(r.Context(), wsID, jobID, p.UserID, false)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if prevStatus != "" {
		h.recordAudit(r.Context(), wsID, updated.NodeID, &p.UserID, "compute.job.cancel", updated.Name, map[string]any{
			"job_id": updated.ID.String(),
			"prev":   prevStatus,
			"status": updated.Status,
		}, httpx.ClientIP(r))
	}
	httpx.WriteJSON(w, http.StatusOK, updated)
}

func (h *Handler) sendJobCancel(nodeID, wsID, jobID uuid.UUID) {
	if h.hub == nil || !h.hub.IsOnline(nodeID) {
		return
	}
	raw, err := json.Marshal(map[string]string{
		"job_id":       jobID.String(),
		"workspace_id": wsID.String(),
	})
	if err != nil {
		return
	}
	_ = h.hub.SendEnvelope(nodeID, node.Envelope{
		Type:    "compute.job_cancel",
		ID:      jobID.String(),
		Payload: raw,
	})
}

type updateJobPriorityRequest struct {
	Priority *int `json:"priority"`
}

// UpdateJobPriority adjusts a queued job's scheduling priority (workspace owner/admin only).
func (h *Handler) UpdateJobPriority(w http.ResponseWriter, r *http.Request) {
	wsID, err := httpx.ParseUUIDParam(r, "wsId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	jobID, err := httpx.ParseUUIDParam(r, "jobId")
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	p := auth.MustPrincipal(r.Context())

	var req updateJobPriorityRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, err)
		return
	}
	if req.Priority == nil || *req.Priority < minJobPriority || *req.Priority > maxJobPriority {
		httpx.WriteError(w, httpx.BadRequest("INVALID_PRIORITY", "priority must be between -1000 and 1000"))
		return
	}

	job, err := h.queryJobInWorkspaceForWrite(r.Context(), wsID, jobID)
	if err != nil {
		httpx.WriteError(w, err)
		return
	}
	if job.NodeID == nil {
		httpx.WriteError(w, httpx.Conflict("JOB_NODE_DELETED", "compute node has been deleted"))
		return
	}
	if _, err := h.AuthorizeComputeAccess(r.Context(), wsID, *job.NodeID, p.UserID, true); err != nil {
		httpx.WriteError(w, err)
		return
	}

	updated, err := scanJobDTO(h.db.QueryRow(r.Context(), updateJobPrioritySQL, jobID, wsID, *req.Priority))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.WriteError(w, httpx.Conflict("JOB_NOT_QUEUED", "only queued jobs can have their priority updated"))
			return
		}
		httpx.WriteError(w, err)
		return
	}
	updated.IsMine = updated.SubmittedBy != nil && *updated.SubmittedBy == p.UserID

	h.recordAudit(r.Context(), wsID, updated.NodeID, &p.UserID, "compute.job.priority", updated.Name, map[string]any{
		"job_id":   updated.ID.String(),
		"priority": updated.Priority,
	}, httpx.ClientIP(r))

	httpx.WriteJSON(w, http.StatusOK, updated)
}
