package node

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

const (
	AuthCodePrefix  = "ifac_"
	NodeTokenPrefix = "ifnd_"

	NodeKindGateway = "gateway"
	NodeKindCompute = "compute"

	StatusOnline  = "online"
	StatusOffline = "offline"
	StatusRevoked = "revoked"

	DefaultTelemetryIntervalSec = 2
	DefaultTelemetryIntervalMs  = 2000
	FastTelemetryIntervalMs     = 200
	MinTelemetryIntervalMs      = 200
	MaxTelemetryIntervalMs      = 3600000
	TelemetryRevertDelay        = 3 * time.Second
	AlertEvalMinInterval        = 1 * time.Second
	PrinterPersistInterval      = 2 * time.Second
	MetricsPersistInterval      = 15 * time.Second
	MaxRPCSize                  = 16 << 20 // 16 MiB WS frame limit
)

// ComputeMessageHandler receives compute.* WebSocket frames forwarded by AgentWS.
type ComputeMessageHandler func(ctx context.Context, nodeID, wsID uuid.UUID, msgType string, payload json.RawMessage)

// GPUMetric describes a single GPU snapshot reported by a compute node.
type GPUMetric struct {
	Index       int     `json:"index"`
	Name        string  `json:"name"`
	UtilPercent float64 `json:"util_percent"`
	MemUsedMB   int64   `json:"mem_used_mb"`
	MemTotalMB  int64   `json:"mem_total_mb"`
	MemPercent  float64 `json:"mem_percent"`
	TempC       float64 `json:"temp_c"`
	PowerW      float64 `json:"power_w"`
}

// ComputeEnvPreset describes a detected software/runtime environment on a compute node.
type ComputeEnvPreset struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"` // matlab, python, conda, mamba, uv, venv
	Name      string `json:"name"`
	Version   string `json:"version,omitempty"`
	Path      string `json:"path,omitempty"`
	ReadOnly  bool   `json:"read_only,omitempty"`
	IsDefault bool   `json:"is_default,omitempty"`
	Managed   bool   `json:"managed,omitempty"`
}

// ComputeSlicerInfo describes an optional host OrcaSlicer CLI installation on a compute node.
type ComputeSlicerInfo struct {
	Available bool   `json:"available"`
	Engine    string `json:"engine,omitempty"`
	Version   string `json:"version,omitempty"`
	Path      string `json:"path,omitempty"`
}

// ComputeCapabilities holds the latest hardware/software probe snapshot for a compute node.
type ComputeCapabilities struct {
	GPUs           []GPUMetric        `json:"gpus,omitempty"`
	Envs           []ComputeEnvPreset `json:"envs,omitempty"`
	OSFamily       string             `json:"os_family,omitempty"`
	HasDesktop     bool               `json:"has_desktop,omitempty"`
	DiskFreeBytes  int64              `json:"disk_free_bytes,omitempty"`
	AgentPlatform  string             `json:"agent_platform,omitempty"`
	Slicer         *ComputeSlicerInfo `json:"slicer,omitempty"`
	CondaAvailable bool               `json:"conda_available,omitempty"`
	CondaBin       string             `json:"conda_bin,omitempty"`
	CUDAVersion    string             `json:"cuda_version,omitempty"`
	S3Transfer     bool               `json:"s3_transfer,omitempty"`
}

// ComputeConfig mirrors the node-local compute configuration reported by the agent.
type ComputeConfig struct {
	GlobalMaxConcurrency   int             `json:"global_max_concurrency,omitempty"`
	GCRetentionDays        int             `json:"gc_retention_days,omitempty"`
	GCDiskHighWatermarkPct int             `json:"gc_disk_high_watermark_pct,omitempty"`
	DataRoot               string          `json:"data_root,omitempty"`
	Paused                 bool            `json:"paused,omitempty"`
	DefaultTimeoutSec      int             `json:"default_timeout_sec,omitempty"`
	MaxBundleMB            int64           `json:"max_bundle_mb,omitempty"`
	AllowSlicer            *bool           `json:"allow_slicer,omitempty"`
	AllowPrinterControl    *bool           `json:"allow_printer_control,omitempty"`
	OrcaSlicerBin          string          `json:"orca_slicer_bin,omitempty"`
	AllowRemoteEnvManage   *bool           `json:"allow_remote_env_manage,omitempty"`
	EnvReadOnlyOverrides   map[string]bool `json:"env_read_only_overrides,omitempty"`
}

// Envelope is the unified JSON frame exchanged over /api/v1/agent/ws.
type Envelope struct {
	Type    string          `json:"type"`
	ID      string          `json:"id,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type WelcomePayload struct {
	NodeID               string        `json:"node_id"`
	TelemetryIntervalSec int           `json:"telemetry_interval_sec"`
	TelemetryIntervalMS  int           `json:"telemetry_interval_ms,omitempty"`
	AutoUpdate           bool          `json:"auto_update"`
	AllowRemoteExec      bool          `json:"allow_remote_exec"`
	AllowTerminal        bool          `json:"allow_terminal"`
	AllowFileManage      bool          `json:"allow_file_manage"`
	Monitors             []MonitorSpec `json:"monitors"`
	ServerTime           time.Time     `json:"server_time"`
}

// TelemetryControlPayload dynamically tunes agent sampling cadence and live printer pushes.
type TelemetryControlPayload struct {
	TelemetryIntervalMS *int             `json:"telemetry_interval_ms,omitempty"`
	PrinterLiveTargets  []map[string]any `json:"printer_live_targets,omitempty"`
}

// PrinterStatusPushPayload carries a pushed live printer status snapshot from a gateway agent.
type PrinterStatusPushPayload struct {
	PrinterID  string            `json:"printer_id"`
	Online     bool              `json:"online"`
	State      string            `json:"state"`
	Status     json.RawMessage   `json:"status,omitempty"`
	HMSDecoded []json.RawMessage `json:"hms_decoded,omitempty"`
	Timestamp  time.Time         `json:"ts"`
}

type HostInfo struct {
	Hostname       string   `json:"hostname"`
	OSName         string   `json:"os_name"`
	OSVersion      string   `json:"os_version"`
	KernelVersion  string   `json:"kernel_version"`
	Arch           string   `json:"arch"`
	Platform       string   `json:"platform"`
	Virtualization string   `json:"virtualization"`
	CPUModel       string   `json:"cpu_model"`
	CPUCores       int      `json:"cpu_cores"`
	MemTotalBytes  int64    `json:"mem_total_bytes"`
	SwapTotalBytes int64    `json:"swap_total_bytes"`
	DiskTotalBytes int64    `json:"disk_total_bytes"`
	IPAddresses    []string `json:"ip_addresses"`
	AgentVersion   string   `json:"agent_version"`
}

type DiskMount struct {
	MountPoint  string  `json:"mount_point"`
	Device      string  `json:"device"`
	FSType      string  `json:"fs_type"`
	TotalBytes  int64   `json:"total_bytes"`
	UsedBytes   int64   `json:"used_bytes"`
	AvailBytes  int64   `json:"avail_bytes"`
	UsedPercent float64 `json:"used_percent"`
}

type TempReading struct {
	Label   string  `json:"label"`
	Celsius float64 `json:"celsius"`
}

type TelemetrySnapshot struct {
	Timestamp      time.Time     `json:"ts"`
	CPUPercent     float64       `json:"cpu_percent"`
	MemUsedBytes   int64         `json:"mem_used_bytes"`
	MemTotalBytes  int64         `json:"mem_total_bytes"`
	MemPercent     float64       `json:"mem_percent"`
	SwapUsedBytes  int64         `json:"swap_used_bytes"`
	SwapTotalBytes int64         `json:"swap_total_bytes"`
	SwapPercent    float64       `json:"swap_percent"`
	DiskUsedBytes  int64         `json:"disk_used_bytes"`
	DiskTotalBytes int64         `json:"disk_total_bytes"`
	DiskPercent    float64       `json:"disk_percent"`
	Disks          []DiskMount   `json:"disks,omitempty"`
	Load1          float64       `json:"load1"`
	Load5          float64       `json:"load5"`
	Load15         float64       `json:"load15"`
	NetInSpeed     int64         `json:"net_in_speed"`
	NetOutSpeed    int64         `json:"net_out_speed"`
	NetTotalIn     int64         `json:"net_total_in"`
	NetTotalOut    int64         `json:"net_total_out"`
	DiskReadSpeed  int64         `json:"disk_read_speed"`
	DiskWriteSpeed int64         `json:"disk_write_speed"`
	TCPConns       int           `json:"tcp_conns"`
	UDPConns       int           `json:"udp_conns"`
	ProcessCount   int           `json:"process_count"`
	UptimeSec      int64         `json:"uptime_sec"`
	Temps          []TempReading `json:"temps,omitempty"`
	GPUs           []GPUMetric   `json:"gpus,omitempty"`
}

type RPCRequest struct {
	Op      string          `json:"op"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type RPCResponse struct {
	OK      bool            `json:"ok"`
	Error   string          `json:"error,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type PTYOpenPayload struct {
	SessionID string `json:"session_id"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
	Shell     string `json:"shell,omitempty"`
}

type PTYInputPayload struct {
	SessionID string `json:"session_id"`
	DataB64   string `json:"data_b64"`
}

type PTYResizePayload struct {
	SessionID string `json:"session_id"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
}

type PTYClosePayload struct {
	SessionID string `json:"session_id"`
}

type PTYOutputPayload struct {
	SessionID string `json:"session_id"`
	DataB64   string `json:"data_b64"`
}

type PTYExitPayload struct {
	SessionID string `json:"session_id"`
	ExitCode  int    `json:"exit_code"`
	Reason    string `json:"reason,omitempty"`
}

type MonitorSpec struct {
	ID          uuid.UUID `json:"id"`
	Name        string    `json:"name"`
	MonitorType string    `json:"monitor_type"`
	Target      string    `json:"target"`
	IntervalSec int       `json:"interval_sec"`
	TimeoutSec  int       `json:"timeout_sec"`
}

type MonitorResultPayload struct {
	MonitorID  uuid.UUID `json:"monitor_id"`
	Success    bool      `json:"success"`
	LatencyMS  int       `json:"latency_ms"`
	StatusCode int       `json:"status_code"`
	ErrorMsg   string    `json:"error_msg"`
	CheckedAt  time.Time `json:"checked_at"`
}

type UpdateCommandPayload struct {
	ReleaseID   uuid.UUID `json:"release_id"`
	Version     string    `json:"version"`
	DownloadURL string    `json:"download_url"`
	SHA256      string    `json:"sha256"`
	Signature   string    `json:"signature"`
	SizeBytes   int64     `json:"size_bytes"`
}

type UpdateStatusPayload struct {
	ReleaseID string `json:"release_id,omitempty"`
	Version   string `json:"version"`
	Stage     string `json:"stage"` // downloading, verifying, smoke_test, replacing, restarting, failed, up_to_date
	Message   string `json:"message,omitempty"`
}

// NodeUpdateStatus tracks the live agent update lifecycle in memory for UI feedback.
type NodeUpdateStatus struct {
	TargetVersion string    `json:"target_version"`
	Stage         string    `json:"stage"` // dispatched, downloading, verifying, smoke_test, replacing, restarting, succeeded, up_to_date, failed
	Message       string    `json:"message,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type ExecRequestPayload struct {
	Command    string `json:"command"`
	WorkingDir string `json:"working_dir,omitempty"`
	TimeoutSec int    `json:"timeout_sec"`
}

type ExecResultPayload struct {
	ExitCode   int    `json:"exit_code"`
	Stdout     string `json:"stdout"`
	Stderr     string `json:"stderr"`
	DurationMS int64  `json:"duration_ms"`
	TimedOut   bool   `json:"timed_out"`
}

// API DTOs

type NodeAuthCodeDTO struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	Label       string     `json:"label"`
	CodePrefix  string     `json:"code_prefix"`
	NodeGroup   string     `json:"node_group"`
	NodeKind    string     `json:"node_kind"`
	MaxUses     int        `json:"max_uses"`
	UsedCount   int        `json:"used_count"`
	ExpiresAt   time.Time  `json:"expires_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	CreatedBy   *uuid.UUID `json:"created_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

type NodeDTO struct {
	ID                  uuid.UUID            `json:"id"`
	WorkspaceID         uuid.UUID            `json:"workspace_id"`
	AuthCodeID          *uuid.UUID           `json:"auth_code_id,omitempty"`
	Name                string               `json:"name"`
	NodeGroup           string               `json:"node_group"`
	NodeKind            string               `json:"node_kind"`
	ComputeConfig       *ComputeConfig       `json:"compute_config,omitempty"`
	ComputeCapabilities *ComputeCapabilities `json:"compute_capabilities,omitempty"`
	Tags                []string             `json:"tags"`
	Note                string               `json:"note"`
	MachineID           string               `json:"machine_id"`
	Status              string               `json:"status"`
	Connected           bool                 `json:"connected"`
	AutoUpdate          bool                 `json:"auto_update"`
	AllowRemoteExec     bool                 `json:"allow_remote_exec"`
	AllowTerminal       bool                 `json:"allow_terminal"`
	AllowFileManage     bool                 `json:"allow_file_manage"`
	Hostname            string               `json:"hostname"`
	OSName              string               `json:"os_name"`
	OSVersion           string               `json:"os_version"`
	KernelVersion       string               `json:"kernel_version"`
	Arch                string               `json:"arch"`
	Platform            string               `json:"platform"`
	Virtualization      string               `json:"virtualization"`
	CPUModel            string               `json:"cpu_model"`
	CPUCores            int                  `json:"cpu_cores"`
	MemTotalBytes       int64                `json:"mem_total_bytes"`
	SwapTotalBytes      int64                `json:"swap_total_bytes"`
	DiskTotalBytes      int64                `json:"disk_total_bytes"`
	IPAddresses         []string             `json:"ip_addresses"`
	PublicIP            string               `json:"public_ip"`
	AgentVersion        string               `json:"agent_version"`
	AvailableVersion    string               `json:"available_version,omitempty"`
	UpdateStatus        *NodeUpdateStatus    `json:"update_status,omitempty"`
	LatestMetrics       *TelemetrySnapshot   `json:"latest_metrics,omitempty"`
	NetTotalIn          int64                `json:"net_total_in"`
	NetTotalOut         int64                `json:"net_total_out"`
	LastSeenAt          *time.Time           `json:"last_seen_at,omitempty"`
	EnrolledAt          time.Time            `json:"enrolled_at"`
	CreatedAt           time.Time            `json:"created_at"`
	UpdatedAt           time.Time            `json:"updated_at"`
}

type NodeMetricPointDTO struct {
	RecordedAt     time.Time `json:"recorded_at"`
	CPUPercent     float64   `json:"cpu_percent"`
	MemPercent     float64   `json:"mem_percent"`
	SwapPercent    float64   `json:"swap_percent"`
	DiskPercent    float64   `json:"disk_percent"`
	Load1          float64   `json:"load1"`
	Load5          float64   `json:"load5"`
	Load15         float64   `json:"load15"`
	NetInSpeed     int64     `json:"net_in_speed"`
	NetOutSpeed    int64     `json:"net_out_speed"`
	NetTotalIn     int64     `json:"net_total_in"`
	NetTotalOut    int64     `json:"net_total_out"`
	DiskReadSpeed  int64     `json:"disk_read_speed"`
	DiskWriteSpeed int64     `json:"disk_write_speed"`
	TCPConns       int       `json:"tcp_conns"`
	UDPConns       int       `json:"udp_conns"`
	ProcessCount   int       `json:"process_count"`
	UptimeSec      int64     `json:"uptime_sec"`
	GPUPercent     float64   `json:"gpu_percent"`
	GPUMemPercent  float64   `json:"gpu_mem_percent"`
}

type NodeReleaseDTO struct {
	ID           uuid.UUID  `json:"id"`
	AgentKind    string     `json:"agent_kind"`
	Version      string     `json:"version"`
	OS           string     `json:"os"`
	Arch         string     `json:"arch"`
	Filename     string     `json:"filename"`
	SHA256       string     `json:"sha256"`
	Signature    string     `json:"signature"`
	SizeBytes    int64      `json:"size_bytes"`
	ReleaseNotes string     `json:"release_notes"`
	IsLatest       bool       `json:"is_latest"`
	UploadedBy     *uuid.UUID `json:"uploaded_by,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	StorageBackend string     `json:"storage_backend,omitempty"`
	StorageBucket  string     `json:"storage_bucket,omitempty"`
	StorageKey     string     `json:"storage_key,omitempty"`
}

type NodeTaskDTO struct {
	ID            uuid.UUID   `json:"id"`
	WorkspaceID   uuid.UUID   `json:"workspace_id"`
	Name          string      `json:"name"`
	Command       string      `json:"command"`
	WorkingDir    string      `json:"working_dir"`
	TimeoutSec    int         `json:"timeout_sec"`
	CronExpr      string      `json:"cron_expr"`
	TargetNodeIDs []uuid.UUID `json:"target_node_ids"`
	TargetGroup   string      `json:"target_group"`
	Enabled       bool        `json:"enabled"`
	LastRunAt     *time.Time  `json:"last_run_at,omitempty"`
	NextRunAt     *time.Time  `json:"next_run_at,omitempty"`
	CreatedBy     *uuid.UUID  `json:"created_by,omitempty"`
	CreatedAt     time.Time   `json:"created_at"`
	UpdatedAt     time.Time   `json:"updated_at"`
}

type NodeTaskRunDTO struct {
	ID          uuid.UUID  `json:"id"`
	WorkspaceID uuid.UUID  `json:"workspace_id"`
	TaskID      *uuid.UUID `json:"task_id,omitempty"`
	NodeID      uuid.UUID  `json:"node_id"`
	NodeName    string     `json:"node_name,omitempty"`
	Command     string     `json:"command"`
	WorkingDir  string     `json:"working_dir"`
	Status      string     `json:"status"`
	ExitCode    *int       `json:"exit_code,omitempty"`
	Stdout      string     `json:"stdout"`
	Stderr      string     `json:"stderr"`
	DurationMS  int64      `json:"duration_ms"`
	TriggeredBy *uuid.UUID `json:"triggered_by,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

type NodeMonitorDTO struct {
	ID            uuid.UUID   `json:"id"`
	WorkspaceID   uuid.UUID   `json:"workspace_id"`
	Name          string      `json:"name"`
	MonitorType   string      `json:"monitor_type"`
	Target        string      `json:"target"`
	IntervalSec   int         `json:"interval_sec"`
	TimeoutSec    int         `json:"timeout_sec"`
	TargetNodeIDs []uuid.UUID `json:"target_node_ids"`
	Enabled       bool        `json:"enabled"`
	CreatedBy     *uuid.UUID  `json:"created_by,omitempty"`
	CreatedAt     time.Time   `json:"created_at"`
	UpdatedAt     time.Time   `json:"updated_at"`
	UptimePct24h  float64     `json:"uptime_pct_24h"`
	AvgLatencyMS  float64     `json:"avg_latency_ms"`
	LastSuccess   *bool       `json:"last_success,omitempty"`
	LastCheckedAt *time.Time  `json:"last_checked_at,omitempty"`
}

type NodeMonitorResultDTO struct {
	ID         int64     `json:"id"`
	MonitorID  uuid.UUID `json:"monitor_id"`
	NodeID     uuid.UUID `json:"node_id"`
	NodeName   string    `json:"node_name,omitempty"`
	Success    bool      `json:"success"`
	LatencyMS  int       `json:"latency_ms"`
	StatusCode int       `json:"status_code"`
	ErrorMsg   string    `json:"error_msg"`
	CheckedAt  time.Time `json:"checked_at"`
}

type NodeAlertRuleDTO struct {
	ID            uuid.UUID   `json:"id"`
	WorkspaceID   uuid.UUID   `json:"workspace_id"`
	Name          string      `json:"name"`
	Metric        string      `json:"metric"`
	Operator      string      `json:"operator"`
	Threshold     float64     `json:"threshold"`
	DurationSec   int         `json:"duration_sec"`
	CooldownSec   int         `json:"cooldown_sec"`
	TargetNodeIDs []uuid.UUID `json:"target_node_ids"`
	WebhookURL    string      `json:"webhook_url"`
	Enabled       bool        `json:"enabled"`
	CreatedBy     *uuid.UUID  `json:"created_by,omitempty"`
	CreatedAt     time.Time   `json:"created_at"`
	UpdatedAt     time.Time   `json:"updated_at"`
}

type NodeAlertEventDTO struct {
	ID           uuid.UUID  `json:"id"`
	WorkspaceID  uuid.UUID  `json:"workspace_id"`
	RuleID       *uuid.UUID `json:"rule_id,omitempty"`
	NodeID       *uuid.UUID `json:"node_id,omitempty"`
	NodeName     string     `json:"node_name,omitempty"`
	Severity     string     `json:"severity"`
	Status       string     `json:"status"`
	Metric       string     `json:"metric"`
	CurrentValue float64    `json:"current_value"`
	Threshold    float64    `json:"threshold"`
	Message      string     `json:"message"`
	TriggeredAt  time.Time  `json:"triggered_at"`
	ResolvedAt   *time.Time `json:"resolved_at,omitempty"`
}

type NodeAuditLogDTO struct {
	ID          uuid.UUID      `json:"id"`
	WorkspaceID uuid.UUID      `json:"workspace_id"`
	NodeID      *uuid.UUID     `json:"node_id,omitempty"`
	NodeName    string         `json:"node_name,omitempty"`
	ActorUserID *uuid.UUID     `json:"actor_user_id,omitempty"`
	ActorName   string         `json:"actor_name,omitempty"`
	Action      string         `json:"action"`
	Target      string         `json:"target"`
	Details     map[string]any `json:"details"`
	SourceIP    string         `json:"source_ip"`
	CreatedAt   time.Time      `json:"created_at"`
}

type FleetSummaryDTO struct {
	TotalNodes         int        `json:"total_nodes"`
	OnlineNodes        int        `json:"online_nodes"`
	OfflineNodes       int        `json:"offline_nodes"`
	RevokedNodes       int        `json:"revoked_nodes"`
	TotalCPUCores      int        `json:"total_cpu_cores"`
	AvgCPUPercent      float64    `json:"avg_cpu_percent"`
	AvgMemPercent      float64    `json:"avg_mem_percent"`
	TotalNetInSpeed    int64      `json:"total_net_in_speed"`
	TotalNetOutSpeed   int64      `json:"total_net_out_speed"`
	TotalNetIn         int64      `json:"total_net_in"`
	TotalNetOut        int64      `json:"total_net_out"`
	FiringAlerts       int        `json:"firing_alerts"`
	OutdatedNodes      int        `json:"outdated_nodes"`
	LatestAgentVersion string     `json:"latest_agent_version,omitempty"`
	RemoteAgentVersion string     `json:"remote_agent_version,omitempty"`
	ServerVersion      string     `json:"server_version,omitempty"`
	OTALastCheckedAt   *time.Time `json:"ota_last_checked_at,omitempty"`
	OTACheckFailed     bool       `json:"ota_check_failed,omitempty"`
}

// Camera streaming payloads exchanged over /api/v1/agent/ws.

type CameraOpenPayload struct {
	SessionID string          `json:"session_id"`
	Target    json.RawMessage `json:"target"`
	FPS       int             `json:"fps,omitempty"`
}

type CameraClosePayload struct {
	SessionID string `json:"session_id"`
}

type CameraFramePayload struct {
	SessionID   string `json:"session_id"`
	JPEGB64     string `json:"jpeg_b64"`
	TimestampMS uint64 `json:"timestamp_ms"`
}

type CameraExitPayload struct {
	SessionID string `json:"session_id"`
	Reason    string `json:"reason,omitempty"`
}

// 3D Printer DTOs

type NodePrinterDTO struct {
	ID              uuid.UUID       `json:"id"`
	WorkspaceID     uuid.UUID       `json:"workspace_id"`
	NodeID          uuid.UUID       `json:"node_id"`
	NodeName        string          `json:"node_name,omitempty"`
	NodeConnected   bool            `json:"node_connected"`
	Online          bool            `json:"online"`
	Brand           string          `json:"brand"`
	Model           string          `json:"model"`
	Name            string          `json:"name"`
	Serial          string          `json:"serial"`
	IP              string          `json:"ip"`
	Port            int             `json:"port"`
	HasAccessCode   bool            `json:"has_access_code"`
	AccessCodeHint  string          `json:"access_code_hint"`
	ConnectionMode  string          `json:"connection_mode"`
	FirmwareVersion string          `json:"firmware_version"`
	Verified        bool            `json:"verified"`
	Note            string          `json:"note"`
	Tags            []string        `json:"tags"`
	Extra           map[string]any  `json:"extra"`
	LastState       string          `json:"last_state"`
	LastStatus      json.RawMessage `json:"last_status,omitempty"`
	LastSeenAt      *time.Time      `json:"last_seen_at,omitempty"`
	CreatedBy       *uuid.UUID      `json:"created_by,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

type PrinterFleetSummaryDTO struct {
	TotalPrinters   int `json:"total_printers"`
	FlashForgeCount int `json:"flashforge_count"`
	BambuLabCount   int `json:"bambulab_count"`
	PrintingCount   int `json:"printing_count"`
	PausedCount     int `json:"paused_count"`
	ErrorCount         int `json:"error_count"`
	OnlineNodeCount    int `json:"online_node_count"`
	OnlinePrinterCount int `json:"online_printer_count"`
}
