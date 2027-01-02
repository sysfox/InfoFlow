export interface ApiErrorPayload {
  code: string;
  message: string;
  details?: Record<string, unknown>;
}

export interface DataResponse<T> {
  data: T;
}

export interface ListMeta {
  total: number;
  limit: number;
  offset: number;
}

export interface ListResponse<T> {
  data: T[];
  meta: ListMeta;
}

export interface SystemStatus {
  name: string;
  version?: string;
  initialized: boolean;
  registration_open: boolean;
  ui_embedded: boolean;
}

export interface User {
  id: string;
  email: string;
  name: string;
  avatar_color: string;
  avatar_url?: string;
  is_active: boolean;
  is_system_admin?: boolean;
  created_at: string;
  updated_at: string;
}

export interface AuthResponse {
  user: User;
  token?: string;
  workspace?: Workspace;
}

export type WorkspaceRole = "owner" | "admin" | "member" | "guest";
export type ProjectRole = "admin" | "member" | "viewer";
export type StateGroup = "backlog" | "unstarted" | "started" | "completed" | "cancelled";
export type IssuePriority = "urgent" | "high" | "medium" | "low" | "none";
export type CycleStatus = "upcoming" | "active" | "completed";
export type ModuleStatus = "planned" | "in_progress" | "paused" | "completed" | "cancelled";

export interface Workspace {
  id: string;
  name: string;
  slug: string;
  description: string;
  owner_id: string;
  role?: WorkspaceRole;
  logo_url?: string;
  created_at: string;
  updated_at: string;
}

export interface WorkspaceMember {
  workspace_id: string;
  user_id: string;
  role: WorkspaceRole;
  joined_at: string;
  user?: User;
  email?: string;
  name?: string;
  avatar_color?: string;
  avatar_url?: string;
}

export interface WorkspaceInvite {
  id: string;
  workspace_id: string;
  email: string | null;
  role: Exclude<WorkspaceRole, "owner">;
  project_ids: string[];
  max_uses: number | null;
  use_count: number;
  invited_by: string;
  expires_at: string;
  created_at: string;
  token?: string;
  invite_url?: string;
}

export interface InvitePreview {
  workspace_name: string;
  workspace_slug: string;
  role: Exclude<WorkspaceRole, "owner">;
  email_required: boolean;
  email_hint?: string;
  expires_at: string;
  inviter_name?: string;
  project_name?: string;
  project_role?: string;
}

export interface AcceptedUser {
  id: string;
  email: string;
  name: string;
  avatar_color: string;
  avatar_url?: string;
}

export interface AcceptInviteResponse {
  workspace_id: string;
  workspace_name: string;
  workspace_slug: string;
  role: Exclude<WorkspaceRole, "owner">;
  user: AcceptedUser;
  token?: string;
}

export interface APIToken {
  id: string;
  user_id: string;
  name: string;
  prefix: string;
  scopes?: string[];
  last_used_at: string | null;
  expires_at: string | null;
  created_at: string;
  token?: string;
}

export interface Project {
  id: string;
  workspace_id: string;
  name: string;
  identifier: string;
  description: string;
  icon: string;
  logo_url?: string;
  is_private: boolean;
  is_archived: boolean;
  issue_counter: number;
  created_by: string;
  role?: ProjectRole;
  created_at: string;
  updated_at: string;
}

export interface ProjectMember {
  project_id: string;
  user_id: string;
  role: ProjectRole;
  joined_at: string;
  user?: User;
  email?: string;
  name?: string;
  avatar_color?: string;
  avatar_url?: string;
}

export interface State {
  id: string;
  project_id: string;
  name: string;
  color: string;
  state_group: StateGroup;
  position: string;
  is_default: boolean;
  created_at: string;
  updated_at: string;
}

export interface Label {
  id: string;
  project_id: string;
  name: string;
  color: string;
  created_at: string;
}

export interface Issue {
  id: string;
  workspace_id: string;
  project_id: string;
  sequence_id: number;
  identifier: string;
  title: string;
  description: string;
  state_id: string;
  priority: IssuePriority;
  assignee_id: string | null;
  reporter_id: string;
  parent_id: string | null;
  position: string;
  start_date: string | null;
  due_date: string | null;
  estimate: number | null;
  label_ids?: string[];
  labels?: Label[];
  assignee?: User | null;
  reporter?: User | null;
  state?: State;
  cycle_ids?: string[];
  module_ids?: string[];
  created_at: string;
  updated_at: string;
}

export interface IssueComment {
  id: string;
  issue_id: string;
  author_id: string;
  body: string;
  author?: User;
  created_at: string;
  updated_at: string;
}

export interface IssueActivity {
  id: string;
  issue_id: string;
  actor_id: string | null;
  action: string;
  field: string;
  old_value: unknown;
  new_value: unknown;
  actor?: User | null;
  created_at: string;
}

export interface Cycle {
  id: string;
  project_id: string;
  name: string;
  description: string;
  start_date: string | null;
  end_date: string | null;
  status: CycleStatus;
  created_by: string;
  total_issues?: number;
  completed_issues?: number;
  created_at: string;
  updated_at: string;
}

export interface Module {
  id: string;
  project_id: string;
  name: string;
  description: string;
  status: ModuleStatus;
  lead_id: string | null;
  lead?: User | null;
  start_date: string | null;
  target_date: string | null;
  created_by: string;
  total_issues?: number;
  completed_issues?: number;
  created_at: string;
  updated_at: string;
}

export interface Page {
  id: string;
  workspace_id: string;
  project_id: string | null;
  parent_id: string | null;
  title: string;
  content: string;
  is_locked: boolean;
  author_id: string;
  updated_by: string;
  created_at: string;
  updated_at: string;
}

export interface Attachment {
  id: string;
  workspace_id: string;
  project_id: string | null;
  issue_id: string | null;
  page_id: string | null;
  filename: string;
  content_type: string;
  size_bytes: number;
  storage_key?: string;
  uploaded_by: string;
  created_at: string;
  url?: string;
}

export interface SignedAttachmentURL {
  url: string;
  expires_at?: string;
}

export interface SearchResult {
  issues: Issue[];
  pages: Page[];
}

export interface RealtimeEvent {
  event_id: string;
  type: string;
  workspace_id: string;
  project_id?: string;
  entity_id?: string;
  ts: string;
}

export interface InfoFlowRuntimeConfig {
  apiBaseUrl?: string;
  authMode?: "cookie" | "bearer";
}

// --- Sub-Node Management ---

export type NodeStatus = "online" | "offline" | "revoked";
export type NodeKind = "gateway" | "compute";

export interface GPUMetric {
  index: number;
  name: string;
  util_percent: number;
  mem_used_mb: number;
  mem_total_mb: number;
  mem_percent: number;
  temp_c: number;
  power_w: number;
}

export interface ComputeEnvPreset {
  id: string;
  kind: string;
  name: string;
  version?: string;
  path?: string;
  read_only?: boolean;
  is_default?: boolean;
}

export interface ComputeCapabilities {
  gpus?: GPUMetric[];
  envs?: ComputeEnvPreset[];
  os_family?: string;
  has_desktop?: boolean;
  disk_free_bytes?: number;
  agent_platform?: string;
  s3_transfer?: boolean;
}

export interface ComputeConfig {
  global_max_concurrency?: number;
  gc_retention_days?: number;
  gc_disk_high_watermark_pct?: number;
  data_root?: string;
  paused?: boolean;
  default_timeout_sec?: number;
  max_bundle_mb?: number;
}

export interface SharedDataDir {
  alias: string;
  path: string;
}

export interface NodeWorkspaceBinding {
  id: string;
  node_id: string;
  workspace_id: string;
  workspace_name?: string;
  workspace_slug?: string;
  node_name?: string;
  display_name: string;
  enabled: boolean;
  allow_mcp: boolean;
  allow_mcp_submit: boolean;
  max_concurrency: number;
  storage_quota_gb: number;
  isolate_storage: boolean;
  isolate_python: boolean;
  shared_data_dirs: SharedDataDir[];
  created_by?: string | null;
  created_at: string;
  updated_at: string;
}

export interface DiskMount {
  mount_point: string;
  device: string;
  fs_type: string;
  total_bytes: number;
  used_bytes: number;
  avail_bytes: number;
  used_percent: number;
}

export interface TempReading {
  label: string;
  celsius: number;
}

export interface TelemetrySnapshot {
  ts: string;
  cpu_percent: number;
  mem_used_bytes: number;
  mem_total_bytes: number;
  mem_percent: number;
  swap_used_bytes: number;
  swap_total_bytes: number;
  swap_percent: number;
  disk_used_bytes: number;
  disk_total_bytes: number;
  disk_percent: number;
  disks?: DiskMount[];
  load1: number;
  load5: number;
  load15: number;
  net_in_speed: number;
  net_out_speed: number;
  net_total_in: number;
  net_total_out: number;
  disk_read_speed: number;
  disk_write_speed: number;
  tcp_conns: number;
  udp_conns: number;
  process_count: number;
  uptime_sec: number;
  temps?: TempReading[];
  gpus?: GPUMetric[];
}

export type NodeUpdateStage =
  | "dispatched"
  | "downloading"
  | "verifying"
  | "smoke_test"
  | "replacing"
  | "restarting"
  | "succeeded"
  | "up_to_date"
  | "failed";

export interface NodeUpdateStatus {
  target_version: string;
  stage: NodeUpdateStage | string;
  message?: string;
  updated_at: string;
}

export interface NodeTriggerUpdateResult {
  node_id: string;
  release_id: string;
  version: string;
  status: "dispatched" | "up_to_date" | string;
  synced_version?: string;
}

export interface NodeBatchUpdateItem {
  node_id: string;
  name: string;
  status: "dispatched" | "up_to_date" | "offline" | "no_release" | "error" | string;
  version?: string;
  error?: string;
}

export interface ManagedNode {
  id: string;
  workspace_id: string;
  auth_code_id?: string | null;
  name: string;
  node_group: string;
  node_kind?: NodeKind;
  compute_config?: ComputeConfig | null;
  compute_capabilities?: ComputeCapabilities | null;
  tags: string[];
  note: string;
  machine_id: string;
  status: NodeStatus;
  connected: boolean;
  auto_update: boolean;
  allow_remote_exec: boolean;
  allow_terminal: boolean;
  allow_file_manage: boolean;
  hostname: string;
  os_name: string;
  os_version: string;
  kernel_version: string;
  arch: string;
  platform: string;
  virtualization: string;
  cpu_model: string;
  cpu_cores: number;
  mem_total_bytes: number;
  swap_total_bytes: number;
  disk_total_bytes: number;
  ip_addresses: string[];
  public_ip: string;
  agent_version: string;
  available_version?: string;
  update_status?: NodeUpdateStatus | null;
  latest_metrics?: TelemetrySnapshot | null;
  net_total_in: number;
  net_total_out: number;
  last_seen_at?: string | null;
  enrolled_at: string;
  created_at: string;
  updated_at: string;
}

export interface FleetSummary {
  total_nodes: number;
  online_nodes: number;
  offline_nodes: number;
  revoked_nodes: number;
  total_cpu_cores: number;
  avg_cpu_percent: number;
  avg_mem_percent: number;
  total_net_in_speed: number;
  total_net_out_speed: number;
  total_net_in: number;
  total_net_out: number;
  firing_alerts: number;
  outdated_nodes?: number;
  latest_agent_version?: string;
  remote_agent_version?: string;
  server_version?: string;
  ota_last_checked_at?: string | null;
  ota_check_failed?: boolean;
}

export interface NodeAuthCode {
  id: string;
  workspace_id: string;
  label: string;
  code_prefix: string;
  node_group: string;
  node_kind?: NodeKind;
  max_uses: number;
  used_count: number;
  expires_at: string;
  revoked_at?: string | null;
  created_by?: string | null;
  created_at: string;
}

export interface NodeAuthCodeCreateResult {
  auth_code: NodeAuthCode;
  code: string;
  install_cmd_guided: string;
  install_cmd_headless: string;
  install_cmd_linux?: string;
  install_cmd_windows?: string;
}

export interface NodeMetricPoint {
  recorded_at: string;
  cpu_percent: number;
  mem_percent: number;
  swap_percent: number;
  disk_percent: number;
  load1: number;
  load5: number;
  load15: number;
  net_in_speed: number;
  net_out_speed: number;
  net_total_in: number;
  net_total_out: number;
  disk_read_speed: number;
  disk_write_speed: number;
  tcp_conns: number;
  udp_conns: number;
  process_count: number;
  uptime_sec: number;
  gpu_percent?: number;
  gpu_mem_percent?: number;
}

export interface NodeRelease {
  id: string;
  agent_kind?: NodeKind;
  version: string;
  os: string;
  arch: "amd64" | "arm64";
  filename: string;
  sha256: string;
  signature: string;
  size_bytes: number;
  release_notes: string;
  is_latest: boolean;
  uploaded_by?: string | null;
  created_at: string;
}

export interface AgentOTASettings {
  update_base_url: string;
  effective_base_url: string;
  auto_check_enabled: boolean;
  check_interval_minutes: number;
  auto_sync_releases: boolean;
  auto_update_nodes: boolean;
  updated_at?: string | null;
}

export interface AgentManifestAsset {
  os: string;
  arch: string;
  file: string;
  url: string;
  size_bytes: number;
  sha256: string;
}

export interface AgentRemoteManifest {
  version: string;
  tag: string;
  releaseDate: string;
  minAgentVersion: string;
  minServerVersion: string;
  releaseNotes: string;
  assets: Record<string, AgentManifestAsset>;
}

export interface AgentOTASyncItem {
  key: string;
  os: string;
  arch: string;
  file: string;
  version: string;
  sha256?: string;
  status: "imported" | "skipped" | "failed";
  error?: string;
}

export interface AgentAutoDispatchResult {
  node_id: string;
  name: string;
  status: string;
  version?: string;
  error?: string;
}

export interface AgentOTASyncResult {
  version: string;
  synced_at: string;
  items: AgentOTASyncItem[];
  dispatched?: AgentAutoDispatchResult[];
}

export interface AgentOTASyncProgress {
  in_progress: boolean;
  version?: string;
  phase?: "fetching_manifest" | "downloading" | "importing" | "dispatching" | string;
  current_file?: string;
  current_key?: string;
  completed_assets: number;
  total_assets: number;
  downloaded_bytes: number;
  total_bytes: number;
  started_at?: string | null;
}

export interface AgentOTAStatus {
  server_version: string;
  settings: AgentOTASettings;
  remote_manifest?: AgentRemoteManifest | null;
  last_checked_at?: string | null;
  last_check_error?: string;
  last_synced_at?: string | null;
  last_sync_version?: string;
  last_sync_result?: AgentOTASyncResult | null;
  sync_progress?: AgentOTASyncProgress | null;
}

export interface NodeTask {
  id: string;
  workspace_id: string;
  name: string;
  command: string;
  working_dir: string;
  timeout_sec: number;
  cron_expr: string;
  target_node_ids: string[];
  target_group: string;
  enabled: boolean;
  last_run_at?: string | null;
  next_run_at?: string | null;
  created_by?: string | null;
  created_at: string;
  updated_at: string;
}

export interface NodeTaskRun {
  id: string;
  workspace_id: string;
  task_id?: string | null;
  node_id: string;
  node_name?: string;
  command: string;
  working_dir: string;
  status: "pending" | "running" | "succeeded" | "failed" | "timeout" | "offline";
  exit_code?: number | null;
  stdout: string;
  stderr: string;
  duration_ms: number;
  triggered_by?: string | null;
  started_at?: string | null;
  finished_at?: string | null;
  created_at: string;
}

export interface NodeMonitor {
  id: string;
  workspace_id: string;
  name: string;
  monitor_type: "tcp" | "http";
  target: string;
  interval_sec: number;
  timeout_sec: number;
  target_node_ids: string[];
  enabled: boolean;
  uptime_pct_24h: number;
  avg_latency_ms: number;
  last_success?: boolean | null;
  last_checked_at?: string | null;
  created_at: string;
  updated_at: string;
}

export interface NodeMonitorResult {
  id: number;
  monitor_id: string;
  node_id: string;
  node_name?: string;
  success: boolean;
  latency_ms: number;
  status_code: number;
  error_msg: string;
  checked_at: string;
}

export interface NodeAlertRule {
  id: string;
  workspace_id: string;
  name: string;
  metric: "offline" | "cpu" | "memory" | "disk" | "load1" | "net_traffic";
  operator: "gt" | "lt" | "eq";
  threshold: number;
  duration_sec: number;
  cooldown_sec: number;
  target_node_ids: string[];
  webhook_url: string;
  enabled: boolean;
  created_at: string;
  updated_at: string;
}

export interface NodeAlertEvent {
  id: string;
  workspace_id: string;
  rule_id?: string | null;
  node_id?: string | null;
  node_name?: string;
  severity: "info" | "warning" | "critical";
  status: "firing" | "resolved";
  metric: string;
  current_value: number;
  threshold: number;
  message: string;
  triggered_at: string;
  resolved_at?: string | null;
}

export interface NodeAuditLog {
  id: string;
  workspace_id: string;
  node_id?: string | null;
  node_name?: string;
  actor_user_id?: string | null;
  actor_name?: string;
  action: string;
  target: string;
  details: Record<string, unknown>;
  source_ip: string;
  created_at: string;
}

export interface RemoteFileEntry {
  name: string;
  path: string;
  is_dir: boolean;
  is_symlink: boolean;
  size: number;
  mode: string;
  modified_at: number;
}

export interface RemoteFileReadResult {
  path: string;
  name: string;
  size: number;
  is_text: boolean;
  content_b64: string;
  content_text?: string | null;
}

export interface RemoteProcess {
  pid: number;
  name: string;
  state: string;
  uid: number;
  rss_bytes: number;
  cmdline: string;
}

export interface RemoteService {
  name: string;
  load_state: string;
  active_state: string;
  sub_state: string;
  description: string;
}

// --- Global Object Storage (COS / S3 + EdgeOne) ---

export type StorageProvider = "cos" | "s3";
export type CdnAuthMode = "edgeone_type_a" | "edgeone_type_d" | "presigned_s3";
export type StorageEffectiveMode = "local" | "s3";

export interface StoragePublicSettings {
  enabled: boolean;
  provider: StorageProvider;
  endpoint: string;
  region: string;
  bucket: string;
  key_prefix: string;
  force_path_style: boolean;
  access_key_id_masked: string;
  access_key_id_configured: boolean;
  secret_access_key_masked: string;
  secret_access_key_configured: boolean;
  cdn_base_url: string;
  cdn_auth_mode: CdnAuthMode;
  cdn_auth_key_masked: string;
  cdn_auth_key_configured: boolean;
  cdn_auth_param: string;
  cdn_ts_param: string;
  cdn_url_ttl_sec: number;
  upload_url_ttl_sec: number;
  output_archive_enabled: boolean;
  output_max_archive_mb: number;
  output_max_archive_files: number;
  retention_days: number;
  moderation_enabled?: boolean;
  moderation_biz_type?: string;
  moderation_block_suspect?: boolean;
  moderation_fail_open?: boolean;
  moderation_timeout_sec?: number;
  updated_by?: string | null;
  updated_at?: string | null;
}

export interface StorageSettingsInput {
  enabled?: boolean;
  provider?: StorageProvider;
  endpoint?: string;
  region?: string;
  bucket?: string;
  key_prefix?: string;
  force_path_style?: boolean;
  access_key_id?: string;
  secret_access_key?: string;
  clear_access_key?: boolean;
  clear_secret_key?: boolean;
  cdn_base_url?: string;
  cdn_auth_mode?: CdnAuthMode;
  cdn_auth_key?: string;
  clear_cdn_auth_key?: boolean;
  cdn_auth_param?: string;
  cdn_ts_param?: string;
  cdn_url_ttl_sec?: number;
  upload_url_ttl_sec?: number;
  output_archive_enabled?: boolean;
  output_max_archive_mb?: number;
  output_max_archive_files?: number;
  retention_days?: number;
  moderation_enabled?: boolean;
  moderation_biz_type?: string;
  moderation_block_suspect?: boolean;
  moderation_fail_open?: boolean;
  moderation_timeout_sec?: number;
  force?: boolean;
}

export interface StorageSettingsResponse {
  settings: StoragePublicSettings;
  effective_mode: StorageEffectiveMode;
  signing_secret_persistent: boolean;
  usage: Record<string, number>;
}

export interface StorageTestResult {
  ok: boolean;
  bucket_reachable: boolean;
  put_head_delete_ok: boolean;
  edgeone_sample_url?: string;
  latency_ms: number;
  error?: string;
}

export interface ModerationTestResult {
  ok: boolean;
  result: number;
  label?: string;
  score: number;
  latency_ms: number;
  error?: string;
}

export interface StorageMigrationStatus {
  started?: boolean;
  status: "idle" | "running" | "completed" | "failed" | string;
  total: number;
  migrated: number;
  skipped: number;
  failed: number;
  errors?: string[];
}

declare global {
  interface Window {
    __INFOFLOW_CONFIG__?: InfoFlowRuntimeConfig;
  }
}
