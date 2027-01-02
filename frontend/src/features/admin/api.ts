import { api, ApiError, buildApiUrl, getBearerToken } from "../../api/client";
import type {
  AdminOverview,
  BackupRecord,
  BackupVerifyResult,
  ClusterStatus,
  ReportListFilter,
  ReportPayload,
  ReportPeriodType,
  ReportScheduleSettings,
  StoredSystemReport,
  SyncReport,
  SystemLogEntry,
  SystemLogFilterParams,
  SystemLogSummary,
} from "./types";

function buildQuery(params: Record<string, string | number | undefined>): string {
  const sp = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) {
    if (v === undefined || v === "") continue;
    sp.set(k, String(v));
  }
  const qs = sp.toString();
  return qs ? `?${qs}` : "";
}

async function downloadAuthenticatedFile(path: string, fallbackFilename: string): Promise<void> {
  const token = getBearerToken();
  const headers: Record<string, string> = {};
  if (token) headers.Authorization = `Bearer ${token}`;
  const res = await fetch(buildApiUrl(path), { credentials: "include", headers });
  if (!res.ok) {
    let message = `Download failed (${res.status})`;
    let code = "HTTP_ERROR";
    try {
      const json = await res.json();
      if (json?.error?.message) message = json.error.message;
      if (json?.error?.code) code = json.error.code;
    } catch {
      // non-JSON error body
    }
    throw new ApiError(res.status, { code, message });
  }
  const cd = res.headers.get("Content-Disposition") ?? "";
  const match = cd.match(/filename="?([^";]+)"?/i);
  const filename = match?.[1] || fallbackFilename;
  const blob = await res.blob();
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export const adminApi = {
  getOverview() {
    return api.getData<AdminOverview>("/api/v1/admin/overview");
  },

  getLiveMetrics() {
    return api.getData<ReportPayload>("/api/v1/admin/metrics/live");
  },

  listLogs(filters: SystemLogFilterParams) {
    return api.getList<SystemLogEntry>(
      `/api/v1/admin/logs${buildQuery({ ...filters })}`
    );
  },

  getLogSummary(hours = 24) {
    return api.getData<SystemLogSummary>(`/api/v1/admin/logs/summary?hours=${hours}`);
  },

  getLog(logId: string) {
    return api.getData<SystemLogEntry>(`/api/v1/admin/logs/${encodeURIComponent(logId)}`);
  },

  exportLogs(filters: SystemLogFilterParams, format: "csv" | "json") {
    const { limit: _limit, offset: _offset, ...exportFilters } = filters;
    return downloadAuthenticatedFile(
      `/api/v1/admin/logs/export${buildQuery({ ...exportFilters, format })}`,
      `system-logs.${format}`
    );
  },

  listReports(filters: ReportListFilter) {
    return api.getList<StoredSystemReport>(
      `/api/v1/admin/reports${buildQuery({ ...filters })}`
    );
  },

  getReport(reportId: string) {
    return api.getData<StoredSystemReport>(
      `/api/v1/admin/reports/${encodeURIComponent(reportId)}`
    );
  },

  generateReport(payload: { period_type?: ReportPeriodType; title?: string }) {
    return api.postData<StoredSystemReport>("/api/v1/admin/reports/generate", payload);
  },

  deleteReport(reportId: string) {
    return api.delete(`/api/v1/admin/reports/${encodeURIComponent(reportId)}`);
  },

  getReportSchedule() {
    return api.getData<ReportScheduleSettings>("/api/v1/admin/reports/schedule");
  },

  updateReportSchedule(patch: Partial<ReportScheduleSettings>) {
    return api.patchData<ReportScheduleSettings>("/api/v1/admin/reports/schedule", patch);
  },

  listBackups() {
    return api.getData<BackupRecord[]>("/api/v1/admin/backups");
  },

  createBackup(payload: { note?: string; include_uploads?: boolean }) {
    return api.postData<BackupRecord>("/api/v1/admin/backups", payload);
  },

  verifyBackup(backupId: string) {
    return api.postData<BackupVerifyResult>(
      `/api/v1/admin/backups/${encodeURIComponent(backupId)}/verify`,
      {}
    );
  },

  downloadBackup(backupId: string, filename: string): Promise<void> {
    return downloadAuthenticatedFile(
      `/api/v1/admin/backups/${encodeURIComponent(backupId)}/download`,
      filename
    );
  },

  deleteBackup(backupId: string) {
    return api.delete(`/api/v1/admin/backups/${encodeURIComponent(backupId)}`);
  },

  getDbStatus() {
    return api.getData<ClusterStatus>("/api/v1/admin/db/status");
  },

  syncStandbyDb() {
    return api.postData<SyncReport>("/api/v1/admin/db/sync", {});
  },

  failoverDb(payload: { target: "primary" | "secondary"; force: boolean }) {
    return api.postData<ClusterStatus>("/api/v1/admin/db/failover", payload);
  },
};
