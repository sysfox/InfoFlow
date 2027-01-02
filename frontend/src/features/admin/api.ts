import { api } from "../../api/client";
import type {
  AdminOverview,
  ReportListFilter,
  ReportPayload,
  ReportPeriodType,
  ReportScheduleSettings,
  StoredSystemReport,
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
};
