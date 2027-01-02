export type SystemLogLevel = "debug" | "info" | "warn" | "error" | "security";
export type SystemLogOutcome = "success" | "failure" | "denied";

export interface SystemLogEntry {
  id: string;
  level: SystemLogLevel;
  category: string;
  action: string;
  outcome: SystemLogOutcome;
  message: string;
  actor_user_id?: string | null;
  actor_email?: string;
  actor_name?: string;
  workspace_id?: string | null;
  target_type?: string;
  target_id?: string;
  target_label?: string;
  ip_address?: string;
  user_agent?: string;
  request_id?: string;
  http_method?: string;
  http_path?: string;
  http_status?: number | null;
  details?: Record<string, unknown>;
  created_at: string;
}

export interface CountItem {
  key: string;
  count: number;
}

export interface SystemLogSummary {
  total: number;
  by_level: CountItem[];
  by_category: CountItem[];
  by_outcome: CountItem[];
  window_hours: number;
}

export interface SystemLogFilterParams {
  level?: string;
  category?: string;
  action?: string;
  outcome?: string;
  actor?: string;
  workspace_id?: string;
  target?: string;
  ip?: string;
  request_id?: string;
  q?: string;
  from?: string;
  to?: string;
  sort?: string;
  order?: "asc" | "desc";
  limit?: number;
  offset?: number;
}

export type ReportPeriodType = "daily" | "weekly" | "monthly" | "manual";
export type ReportStatus = "completed" | "failed" | "running";

export interface ReportPayload {
  period_start: string;
  period_end: string;
  http: {
    total_requests: number;
    status_2xx: number;
    status_3xx: number;
    status_4xx: number;
    status_5xx: number;
    error_rate_pct: number;
    auth_errors: number;
    rate_limited: number;
    slow_requests: number;
    slow_threshold_ms: number;
    latency_p50_ms: number;
    latency_p95_ms: number;
    latency_p99_ms: number;
  };
  logs: {
    debug: number;
    info: number;
    warn: number;
    error: number;
    top_errors?: { message: string; count: number }[];
    top_warnings?: { message: string; count: number }[];
  };
  runtime: {
    uptime_seconds: number;
    goroutines: number;
    heap_alloc_mb: number;
    sys_mb: number;
    num_gc: number;
    active_sse: number;
  };
  database: {
    state: string;
    active_node: string;
    failover_count: number;
  };
  redis: {
    mode: string;
    circuit_state: string;
    fallback_hits: number;
  };
  backup: {
    enabled: boolean;
    total_archives: number;
    last_status?: string;
  };
  users?: {
    total: number;
    active: number;
    disabled: number;
    new_in_period: number;
    system_admins: number;
  };
  entities: {
    users: number;
    workspaces: number;
    projects: number;
    issues: number;
    pages: number;
    attachments: number;
    workspaces_new_in_period?: number;
    projects_new_in_period?: number;
    issues_created_in_period?: number;
    issues_completed_in_period?: number;
    issues_open?: number;
    pages_updated_in_period?: number;
    storage_bytes?: number;
  };
  infrastructure?: {
    nodes_total: number;
    nodes_online: number;
    nodes_offline: number;
    nodes_revoked: number;
    compute_nodes_total: number;
    compute_nodes_online: number;
    printers_total: number;
    printers_online: number;
    printers_offline: number;
    printers_printing: number;
    printers_error: number;
    node_task_runs_in_period: number;
    node_task_runs_failed_in_period: number;
    compute_jobs_in_period: number;
    compute_jobs_succeeded_in_period: number;
    compute_jobs_failed_in_period: number;
    alert_events_firing: number;
    alert_events_in_period: number;
  };
  system_logs?: {
    total_in_period: number;
    info: number;
    warn: number;
    error: number;
    security: number;
    failed_auth: number;
    rate_limited: number;
    top_actions?: { action: string; count: number }[];
  };
}

export interface StoredSystemReport {
  id: string;
  title: string;
  period_type: ReportPeriodType;
  period_key?: string;
  trigger_type: "scheduled" | "manual" | "cli";
  status: ReportStatus;
  error_message?: string;
  generated_by?: string | null;
  period_start: string;
  period_end: string;
  summary_markdown: string;
  payload: ReportPayload;
  webhook_status: string;
  webhook_error?: string;
  created_at: string;
}

export interface ReportScheduleSettings {
  enabled: boolean;
  period_type: "daily" | "weekly" | "monthly";
  run_hour_utc: number;
  run_weekday: number;
  run_day_of_month: number;
  retention_days: number;
  last_run_at?: string | null;
  last_period_key?: string;
  last_status?: string;
  last_error?: string;
  updated_at?: string;
}

export interface ReportListFilter {
  period_type?: string;
  status?: string;
  q?: string;
  limit?: number;
  offset?: number;
}

export interface PoolStatsSnapshot {
  acquired_conns: number;
  idle_conns: number;
  total_conns: number;
  max_conns: number;
}

export interface DbNodeStatus {
  role: "primary" | "secondary";
  configured: boolean;
  healthy: boolean;
  in_recovery: boolean;
  latency_ms: number;
  consecutive_failures: number;
  consecutive_successes: number;
  last_error?: string;
  last_checked_at?: string;
  pool_stats: PoolStatsSnapshot;
}

export interface FailoverEvent {
  timestamp: string;
  from: string;
  to: string;
  reason: string;
  automatic: boolean;
}

export interface SyncReport {
  started_at: string;
  completed_at: string;
  source: string;
  target: string;
  tables_synced: number;
  total_rows: number;
  duration_ms: number;
  error?: string;
}

export interface ClusterStatus {
  mode: string;
  state: string;
  active_node: string;
  auto_failback: boolean;
  failover_count: number;
  primary: DbNodeStatus;
  secondary: DbNodeStatus;
  last_sync?: SyncReport | null;
  events: FailoverEvent[];
}

export interface RedisStats {
  mode: string;
  circuit_state: string;
  configured: boolean;
  consecutive_failures: number;
  total_failures: number;
  fallback_hits: number;
  last_error?: string;
  last_transition_at?: string;
  fallback_cache_size: number;
}

export interface MigrationStatusReport {
  current_version: string;
  dirty: boolean;
  applied: { version: string; checksum?: string; applied_at?: string }[];
  pending: { version: string }[];
  checksum_mismatches: { version: string }[];
  history: { version: string; status?: string; applied_at?: string }[];
}

export interface BackupSummary {
  enabled: boolean;
  backup_dir: string;
  total_archives: number;
  total_size_bytes: number;
  external_s3_count?: number;
  external_s3_notice?: string;
  last_backup_at?: string | null;
  last_status?: string;
  last_filename?: string;
  last_error?: string;
  interval?: string;
  jitter?: string;
  retention_count: number;
  retention_days: number;
}

export interface AdminOverview {
  database: ClusterStatus;
  redis: RedisStats;
  migrations: MigrationStatusReport | null;
  backup: BackupSummary;
  runtime: ReportPayload["runtime"];
  http: ReportPayload["http"];
  logs: ReportPayload["logs"];
  entities: ReportPayload["entities"];
}

export interface BackupRecord {
  id: string;
  filename: string;
  trigger_type: string;
  status: string;
  size_bytes: number;
  checksum_sha256: string;
  schema_version: string;
  db_node: string;
  include_uploads: boolean;
  upload_count: number;
  external_s3_count?: number;
  table_counts: Record<string, number>;
  note?: string;
  error_message?: string;
  started_at: string;
  completed_at?: string | null;
  on_disk: boolean;
  storage_backend?: "local" | "s3";
  storage_bucket?: string;
  storage_key?: string;
}

export interface BackupVerifyResult {
  archive_path: string;
  valid: boolean;
  schema_version?: string;
  tables_checked: number;
  uploads_checked: number;
  archive_sha256: string;
  errors?: string[];
}
