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
