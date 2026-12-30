package compute

import (
	"time"

	"github.com/google/uuid"
	"github.com/infoflow/infoflow/backend/internal/modules/node"
)

// Options configures the compute HTTP handler.
type Options struct {
	PublicURL     string
	SigningSecret string
	MaxBundleMB   int64
}

// SharedDataDirDTO describes a node-local read-only shared data directory mapping.
// Host paths can only be modified via the node local GUI, never via Web APIs.
type SharedDataDirDTO struct {
	Alias string `json:"alias"`
	Path  string `json:"path"`
}

// WorkspaceBindingDTO represents a compute node's binding and policy for one workspace.
type WorkspaceBindingDTO struct {
	ID             uuid.UUID          `json:"id"`
	NodeID         uuid.UUID          `json:"node_id"`
	WorkspaceID    uuid.UUID          `json:"workspace_id"`
	WorkspaceName  string             `json:"workspace_name,omitempty"`
	WorkspaceSlug  string             `json:"workspace_slug,omitempty"`
	NodeName       string             `json:"node_name,omitempty"`
	DisplayName    string             `json:"display_name"`
	Enabled        bool               `json:"enabled"`
	AllowMCP            bool               `json:"allow_mcp"`
	AllowMCPSubmit      bool               `json:"allow_mcp_submit"`
	AllowSlicer         bool               `json:"allow_slicer"`
	AllowTaskCondaEnv   bool               `json:"allow_task_conda_env"`
	AllowSharedCondaEnv bool               `json:"allow_shared_conda_env"`
	MaxConcurrency      int                `json:"max_concurrency"`
	StorageQuotaGB int                `json:"storage_quota_gb"`
	IsolateStorage bool               `json:"isolate_storage"`
	IsolatePython  bool               `json:"isolate_python"`
	SharedDataDirs []SharedDataDirDTO `json:"shared_data_dirs"`
	CreatedBy      *uuid.UUID         `json:"created_by,omitempty"`
	CreatedAt      time.Time          `json:"created_at"`
	UpdatedAt      time.Time          `json:"updated_at"`
}

// ComputeAccess summarizes the resolved access rights for a user on a compute node in a workspace.
type ComputeAccess struct {
	WorkspaceRole  string
	IsSystemAdmin  bool
	IsAdmin        bool
	CanSubmit      bool
	AllowMCP       bool
	AllowMCPSubmit bool
	Binding        WorkspaceBindingDTO
}

// ComputeNodeMemberDTO represents an explicit member grant for a compute node in a workspace.
type ComputeNodeMemberDTO struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	NodeID      uuid.UUID  `json:"node_id"`
	UserID      uuid.UUID  `json:"user_id"`
	UserName    string     `json:"user_name,omitempty"`
	UserEmail   string     `json:"user_email,omitempty"`
	AvatarColor string     `json:"avatar_color,omitempty"`
	AvatarURL   string     `json:"avatar_url"`
	GrantedBy   *uuid.UUID `json:"granted_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

// ComputeNodeDTO represents a compute node enriched with workspace binding policy and live metrics.
type ComputeNodeDTO struct {
	ID                  uuid.UUID                 `json:"id"`
	WorkspaceID         uuid.UUID                 `json:"workspace_id"`
	Name                string                    `json:"name"`
	DisplayName         string                    `json:"display_name"`
	NodeKind            string                    `json:"node_kind"`
	Status              string                    `json:"status"`
	Connected           bool                      `json:"connected"`
	Hostname            string                    `json:"hostname"`
	OSName              string                    `json:"os_name"`
	OSVersion           string                    `json:"os_version"`
	Arch                string                    `json:"arch"`
	Platform            string                    `json:"platform"`
	CPUModel            string                    `json:"cpu_model"`
	CPUCores            int                       `json:"cpu_cores"`
	MemTotalBytes       int64                     `json:"mem_total_bytes"`
	DiskTotalBytes      int64                     `json:"disk_total_bytes"`
	AgentVersion        string                    `json:"agent_version"`
	AutoUpdate          bool                      `json:"auto_update"`
	AvailableVersion    string                    `json:"available_version,omitempty"`
	UpdateStatus        *node.NodeUpdateStatus    `json:"update_status,omitempty"`
	ComputeConfig       *node.ComputeConfig       `json:"compute_config,omitempty"`
	ComputeCapabilities *node.ComputeCapabilities `json:"compute_capabilities,omitempty"`
	LatestMetrics       *node.TelemetrySnapshot   `json:"latest_metrics,omitempty"`
	LastSeenAt          *time.Time                `json:"last_seen_at,omitempty"`
	Binding             WorkspaceBindingDTO       `json:"binding"`
	RunningJobs         int                       `json:"running_jobs"`
	QueuedJobs          int                       `json:"queued_jobs"`
	IsAdmin             bool                      `json:"is_admin"`
	IsSystemAdmin       bool                      `json:"is_system_admin"`
	CanSubmit           bool                      `json:"can_submit"`
}

// QueueJobRow is the internal row projection used when constructing masked queue views.
type QueueJobRow struct {
	ID                      uuid.UUID
	WorkspaceID             uuid.UUID
	NodeID                  uuid.UUID
	SubmittedBy             *uuid.UUID
	SubmitterName           string
	Source                  string
	Name                    string
	Command                 string
	EnvPreset               string
	AutoInstallRequirements bool
	ExtraEnv                map[string]string
	BundleID                *uuid.UUID
	WorkingSubdir           string
	OutputSubdir            string
	TaskDir                 string
	CondaEnvMode            string
	CondaPythonVersion      string
	CondaPackages           []string
	CondaPipPackages        []string
	CondaTorchGPU           string
	Status                  string
	Priority                int
	TimeoutSec              int
	QueuedAt                time.Time
	StartedAt               *time.Time
	CreatedAt               time.Time
}

// ForeignQueueEntry contains strictly the redacted occupancy fields visible to other workspaces.
// It intentionally excludes id, workspace_id, name, command, submitted_by, env_preset, extra_env,
// logs, and artifact metadata.
type ForeignQueueEntry struct {
	IsExternal    bool       `json:"is_external"`
	Status        string     `json:"status"`
	QueuePosition int        `json:"queue_position"`
	StartedAt     *time.Time `json:"started_at"`
}

// LocalQueueEntry represents a queue entry belonging to the caller's workspace.
// For non-admin members viewing another member's job, Command, ExtraEnv, and internal paths are cleared.
type LocalQueueEntry struct {
	IsExternal              bool              `json:"is_external"`
	ID                      uuid.UUID         `json:"id"`
	WorkspaceID             uuid.UUID         `json:"workspace_id"`
	NodeID                  uuid.UUID         `json:"node_id"`
	SubmittedBy             *uuid.UUID        `json:"submitted_by,omitempty"`
	SubmitterName           string            `json:"submitter_name"`
	Source                  string            `json:"source"`
	Name                    string            `json:"name"`
	Command                 string            `json:"command"`
	EnvPreset               string            `json:"env_preset"`
	AutoInstallRequirements bool              `json:"auto_install_requirements"`
	ExtraEnv                map[string]string `json:"extra_env"`
	BundleID                *uuid.UUID        `json:"bundle_id,omitempty"`
	WorkingSubdir           string            `json:"working_subdir"`
	OutputSubdir            string            `json:"output_subdir"`
	TaskDir                 string            `json:"task_dir,omitempty"`
	CondaEnvMode            string            `json:"conda_env_mode,omitempty"`
	CondaPythonVersion      string            `json:"conda_python_version,omitempty"`
	CondaPackages           []string          `json:"conda_packages,omitempty"`
	CondaPipPackages        []string          `json:"conda_pip_packages,omitempty"`
	CondaTorchGPU           string            `json:"conda_torch_gpu,omitempty"`
	Status                  string            `json:"status"`
	Priority                int               `json:"priority"`
	TimeoutSec              int               `json:"timeout_sec"`
	QueuePosition           int               `json:"queue_position"`
	QueuedAt                time.Time         `json:"queued_at"`
	StartedAt               *time.Time        `json:"started_at"`
	CreatedAt               time.Time         `json:"created_at"`
	IsMine                  bool              `json:"is_mine"`
}

// BuildQueueEntry enforces cross-workspace masking and intra-workspace member redaction.
func BuildQueueEntry(row QueueJobRow, viewerWSID, viewerUserID uuid.UUID, isAdmin bool, queuePosition int) any {
	if row.WorkspaceID != viewerWSID {
		return ForeignQueueEntry{
			IsExternal:    true,
			Status:        row.Status,
			QueuePosition: queuePosition,
			StartedAt:     row.StartedAt,
		}
	}

	isMine := row.SubmittedBy != nil && *row.SubmittedBy == viewerUserID
	cmd := row.Command
	extraEnv := row.ExtraEnv
	bundleID := row.BundleID
	workingSubdir := row.WorkingSubdir
	outputSubdir := row.OutputSubdir
	taskDir := row.TaskDir
	condaEnvMode := row.CondaEnvMode
	condaPyVer := row.CondaPythonVersion
	condaPkgs := row.CondaPackages
	condaPipPkgs := row.CondaPipPackages
	condaTorchGPU := row.CondaTorchGPU
	autoInstall := row.AutoInstallRequirements

	if !isAdmin && !isMine {
		cmd = ""
		extraEnv = map[string]string{}
		bundleID = nil
		workingSubdir = ""
		outputSubdir = ""
		taskDir = ""
		condaPyVer = ""
		condaPkgs = nil
		condaPipPkgs = nil
		condaTorchGPU = ""
		autoInstall = false
	} else {
		if extraEnv == nil {
			extraEnv = map[string]string{}
		} else {
			copied := make(map[string]string, len(extraEnv))
			for k, v := range extraEnv {
				copied[k] = v
			}
			extraEnv = copied
		}
		if condaPkgs != nil {
			cp := make([]string, len(condaPkgs))
			copy(cp, condaPkgs)
			condaPkgs = cp
		}
		if condaPipPkgs != nil {
			cp := make([]string, len(condaPipPkgs))
			copy(cp, condaPipPkgs)
			condaPipPkgs = cp
		}
	}

	return LocalQueueEntry{
		IsExternal:              false,
		ID:                      row.ID,
		WorkspaceID:             row.WorkspaceID,
		NodeID:                  row.NodeID,
		SubmittedBy:             row.SubmittedBy,
		SubmitterName:           row.SubmitterName,
		Source:                  row.Source,
		Name:                    row.Name,
		Command:                 cmd,
		EnvPreset:               row.EnvPreset,
		AutoInstallRequirements: autoInstall,
		ExtraEnv:                extraEnv,
		BundleID:                bundleID,
		WorkingSubdir:           workingSubdir,
		OutputSubdir:            outputSubdir,
		TaskDir:                 taskDir,
		CondaEnvMode:            condaEnvMode,
		CondaPythonVersion:      condaPyVer,
		CondaPackages:           condaPkgs,
		CondaPipPackages:        condaPipPkgs,
		CondaTorchGPU:           condaTorchGPU,
		Status:                  row.Status,
		Priority:                row.Priority,
		TimeoutSec:              row.TimeoutSec,
		QueuePosition:           queuePosition,
		QueuedAt:                row.QueuedAt,
		StartedAt:               row.StartedAt,
		CreatedAt:               row.CreatedAt,
		IsMine:                  isMine,
	}
}

// ArtifactManifestEntry describes an archived output file recorded in compute_jobs.artifacts_manifest.
type ArtifactManifestEntry struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	MimeType  string `json:"mime_type"`
	SHA256    string `json:"sha256,omitempty"`
}

// BundleDTO represents an input code/project bundle cached on a compute node or stored in S3/COS.
type BundleDTO struct {
	ID             uuid.UUID  `json:"id"`
	WorkspaceID    uuid.UUID  `json:"workspace_id"`
	NodeID         *uuid.UUID `json:"node_id"`
	UploadedBy     *uuid.UUID `json:"uploaded_by,omitempty"`
	Filename       string     `json:"filename"`
	SizeBytes      int64      `json:"size_bytes"`
	SHA256         string     `json:"sha256"`
	StorageMode    string     `json:"storage_mode"`
	StorageBackend string     `json:"storage_backend"`
	StorageKey     string     `json:"storage_key,omitempty"`
	StorageBucket  string     `json:"storage_bucket,omitempty"`
	UploadStatus   string     `json:"upload_status"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// JobDTO represents a compute job returned by job CRUD endpoints.
type JobDTO struct {
	ID                      uuid.UUID               `json:"id"`
	WorkspaceID             uuid.UUID               `json:"workspace_id"`
	NodeID                  *uuid.UUID              `json:"node_id"`
	NodeName                string                  `json:"node_name,omitempty"`
	NodeNameSnapshot        string                  `json:"node_name_snapshot,omitempty"`
	SubmittedBy             *uuid.UUID              `json:"submitted_by,omitempty"`
	SubmitterName           string                  `json:"submitter_name,omitempty"`
	Source                  string                  `json:"source"`
	Name                    string                  `json:"name"`
	Command                 string                  `json:"command"`
	EnvPreset               string                  `json:"env_preset"`
	AutoInstallRequirements bool                    `json:"auto_install_requirements"`
	ExtraEnv                map[string]string       `json:"extra_env"`
	BundleID                *uuid.UUID              `json:"bundle_id,omitempty"`
	WorkingSubdir           string                  `json:"working_subdir"`
	OutputSubdir            string                  `json:"output_subdir"`
	TaskDir                 string                  `json:"task_dir,omitempty"`
	CondaEnvMode            string                  `json:"conda_env_mode,omitempty"`
	CondaPythonVersion      string                  `json:"conda_python_version,omitempty"`
	CondaPackages           []string                `json:"conda_packages,omitempty"`
	CondaPipPackages        []string                `json:"conda_pip_packages,omitempty"`
	CondaTorchGPU           string                  `json:"conda_torch_gpu,omitempty"`
	Status                  string                  `json:"status"`
	Priority                int                     `json:"priority"`
	TimeoutSec              int                     `json:"timeout_sec"`
	ExitCode                *int                    `json:"exit_code,omitempty"`
	ErrorMessage            string                  `json:"error_message"`
	LogTail                 string                  `json:"log_tail"`
	ArtifactsPurged         bool                    `json:"artifacts_purged"`
	ArtifactsSummary        map[string]any          `json:"artifacts_summary"`
	ArtifactsStorageBackend string                  `json:"artifacts_storage_backend"`
	ArtifactsStorageBucket  string                  `json:"artifacts_storage_bucket,omitempty"`
	ArtifactsStoragePrefix  string                  `json:"artifacts_storage_prefix,omitempty"`
	ArtifactsArchiveStatus  string                  `json:"artifacts_archive_status"`
	ArtifactsArchiveError   string                  `json:"artifacts_archive_error,omitempty"`
	ArtifactsManifest       []ArtifactManifestEntry `json:"artifacts_manifest"`
	ArtifactsArchivedAt     *time.Time              `json:"artifacts_archived_at,omitempty"`
	ArtifactsExpiresAt      *time.Time              `json:"artifacts_expires_at,omitempty"`
	GPUPeakUtil             *float64                `json:"gpu_peak_util,omitempty"`
	GPUPeakMemMB            *int64                  `json:"gpu_peak_mem_mb,omitempty"`
	QueuedAt                time.Time               `json:"queued_at"`
	StartedAt               *time.Time              `json:"started_at,omitempty"`
	FinishedAt              *time.Time              `json:"finished_at,omitempty"`
	CreatedAt               time.Time               `json:"created_at"`
	UpdatedAt               time.Time               `json:"updated_at"`
	IsMine                  bool                    `json:"is_mine"`
}

// LogChunk represents a streaming stdout/stderr/system log chunk from a compute agent.
type LogChunk struct {
	JobID       uuid.UUID `json:"job_id"`
	Stream      string    `json:"stream"`
	Data        string    `json:"data"`
	Offset      int64     `json:"offset,omitempty"`
	Timestamp   time.Time `json:"ts,omitempty"`
	Stage       string    `json:"stage,omitempty"`
	ProgressPct *int      `json:"progress_pct,omitempty"`
	EOF         bool      `json:"eof,omitempty"`
	Overflow    bool      `json:"overflow,omitempty"`
}

// LogSink receives live compute job log chunks forwarded by HandleAgentMessage.
type LogSink interface {
	Publish(jobID uuid.UUID, chunk LogChunk)
}
