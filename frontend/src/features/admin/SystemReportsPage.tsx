import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  BarChart3,
  CalendarClock,
  ChevronLeft,
  ChevronRight,
  Download,
  Play,
  RefreshCw,
  ShieldAlert,
  Trash2,
} from "lucide-react";
import { useAuth } from "../../hooks/useAuth";
import { formatDateTime } from "../../i18n/format";
import { ApiError } from "../../api/client";
import {
  Badge,
  Button,
  ConfirmDeleteModal,
  EmptyState,
  Input,
  Modal,
  Select,
  Skeleton,
  cn,
  type BadgeVariant,
} from "../../components/ui";
import { adminApi } from "./api";
import type {
  ReportPeriodType,
  ReportScheduleSettings,
  StoredSystemReport,
} from "./types";

const PAGE_SIZE = 15;

function statusVariant(status: string): BadgeVariant {
  switch (status) {
    case "completed":
      return "success";
    case "failed":
      return "danger";
    default:
      return "warning";
  }
}

function formatBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  return `${val.toFixed(idx === 0 ? 0 : 1)} ${units[idx]}`;
}

export function SystemReportsPage() {
  const { t } = useTranslation("admin");
  const { user } = useAuth();
  const queryClient = useQueryClient();
  const isSystemAdmin = user?.is_system_admin === true;

  const [periodFilter, setPeriodFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState("");
  const [page, setPage] = useState(0);
  const [selectedId, setSelectedId] = useState<string | null>(null);

  const [generateOpen, setGenerateOpen] = useState(false);
  const [genPeriod, setGenPeriod] = useState<ReportPeriodType>("manual");
  const [genTitle, setGenTitle] = useState("");
  const [genError, setGenError] = useState("");

  const [scheduleOpen, setScheduleOpen] = useState(false);
  const [scheduleForm, setScheduleForm] = useState<ReportScheduleSettings>({
    enabled: true,
    period_type: "daily",
    run_hour_utc: 2,
    run_weekday: 1,
    run_day_of_month: 1,
    retention_days: 90,
  });
  const [scheduleError, setScheduleError] = useState("");

  const [deleteTarget, setDeleteTarget] = useState<StoredSystemReport | null>(null);
  const [showMarkdown, setShowMarkdown] = useState(false);

  const reportsQuery = useQuery({
    queryKey: ["admin-system-reports", periodFilter, statusFilter, page],
    queryFn: () =>
      adminApi.listReports({
        period_type: periodFilter || undefined,
        status: statusFilter || undefined,
        limit: PAGE_SIZE,
        offset: page * PAGE_SIZE,
      }),
    enabled: isSystemAdmin,
  });

  const scheduleQuery = useQuery({
    queryKey: ["admin-report-schedule"],
    queryFn: () => adminApi.getReportSchedule(),
    enabled: isSystemAdmin,
  });

  useEffect(() => {
    if (scheduleQuery.data) {
      setScheduleForm(scheduleQuery.data);
    }
  }, [scheduleQuery.data]);

  const reports = reportsQuery.data?.data ?? [];
  const total = reportsQuery.data?.meta?.total ?? 0;
  const totalPages = Math.max(1, Math.ceil(total / PAGE_SIZE));

  const selectedReport =
    reports.find((r) => r.id === selectedId) ?? (reports.length > 0 ? reports[0] : null);

  useEffect(() => {
    if (!selectedId && reports.length > 0) {
      setSelectedId(reports[0].id);
    }
  }, [reports, selectedId]);

  const generateMutation = useMutation({
    mutationFn: () =>
      adminApi.generateReport({
        period_type: genPeriod,
        title: genTitle.trim() || undefined,
      }),
    onSuccess: (created) => {
      void queryClient.invalidateQueries({ queryKey: ["admin-system-reports"] });
      setGenerateOpen(false);
      setGenTitle("");
      setGenError("");
      setSelectedId(created.id);
      setPage(0);
    },
    onError: (err) => {
      setGenError(err instanceof ApiError ? err.message : t("reports.loadError"));
    },
  });

  const scheduleMutation = useMutation({
    mutationFn: () =>
      adminApi.updateReportSchedule({
        enabled: scheduleForm.enabled,
        period_type: scheduleForm.period_type,
        run_hour_utc: Number(scheduleForm.run_hour_utc),
        run_weekday: Number(scheduleForm.run_weekday),
        run_day_of_month: Number(scheduleForm.run_day_of_month),
        retention_days: Number(scheduleForm.retention_days),
      }),
    onSuccess: (updated) => {
      queryClient.setQueryData(["admin-report-schedule"], updated);
      setScheduleOpen(false);
      setScheduleError("");
    },
    onError: (err) => {
      setScheduleError(err instanceof ApiError ? err.message : t("reports.loadError"));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (id: string) => adminApi.deleteReport(id),
    onSuccess: (_, deletedId) => {
      void queryClient.invalidateQueries({ queryKey: ["admin-system-reports"] });
      if (selectedId === deletedId) setSelectedId(null);
      setDeleteTarget(null);
    },
  });

  const downloadMarkdown = (rep: StoredSystemReport) => {
    const blob = new Blob([rep.summary_markdown || ""], { type: "text/markdown;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = `infoflow-report-${rep.id.slice(0, 8)}.md`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  if (!isSystemAdmin) {
    return (
      <div className="mx-auto max-w-2xl p-8">
        <EmptyState
          icon={<ShieldAlert className="h-5 w-5" />}
          title={t("accessDeniedTitle")}
        />
      </div>
    );
  }

  return (
    <div className="mx-auto w-full max-w-7xl px-4 py-6 sm:px-6 lg:px-8 space-y-5">
      {/* Header */}
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5 min-w-0">
          <BarChart3 className="h-5 w-5 text-accent-primary shrink-0" />
          <h1 className="text-20 font-semibold tracking-tight text-primary truncate">
            {t("reports.title")}
          </h1>
          <Badge variant="neutral" size="md">
            {total}
          </Badge>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button
            variant="secondary"
            size="sm"
            onClick={() => void reportsQuery.refetch()}
            loading={reportsQuery.isFetching}
          >
            <RefreshCw className="h-3.5 w-3.5" />
            <span>{t("common.refresh")}</span>
          </Button>
          <Button
            variant="secondary"
            size="sm"
            onClick={() => {
              setScheduleError("");
              setScheduleOpen(true);
            }}
          >
            <CalendarClock className="h-3.5 w-3.5" />
            <span>{t("reports.schedule")}</span>
          </Button>
          <Button
            variant="primary"
            size="sm"
            onClick={() => {
              setGenError("");
              setGenerateOpen(true);
            }}
          >
            <Play className="h-3.5 w-3.5" />
            <span>{t("reports.generateNow")}</span>
          </Button>
        </div>
      </div>

      {/* Filters */}
      <div className="flex flex-wrap items-center gap-2">
        <Select
          aria-label={t("reports.filters.periodType")}
          value={periodFilter}
          onChange={(e) => {
            setPeriodFilter(e.target.value);
            setPage(0);
          }}
        >
          <option value="">{t("reports.filters.periodType")}: {t("common.all")}</option>
          <option value="daily">{t("reports.periods.daily")}</option>
          <option value="weekly">{t("reports.periods.weekly")}</option>
          <option value="monthly">{t("reports.periods.monthly")}</option>
          <option value="manual">{t("reports.periods.manual")}</option>
        </Select>
        <Select
          aria-label={t("reports.filters.status")}
          value={statusFilter}
          onChange={(e) => {
            setStatusFilter(e.target.value);
            setPage(0);
          }}
        >
          <option value="">{t("reports.filters.status")}: {t("common.all")}</option>
          <option value="completed">{t("reports.statuses.completed")}</option>
          <option value="failed">{t("reports.statuses.failed")}</option>
          <option value="running">{t("reports.statuses.running")}</option>
        </Select>
      </div>

      {/* Split layout: list + detail */}
      <div className="grid grid-cols-1 lg:grid-cols-12 gap-5 items-start">
        {/* Left report list */}
        <div className="lg:col-span-4 rounded-xl border border-subtle bg-surface-1 overflow-hidden">
          {reportsQuery.isLoading ? (
            <div className="p-4 space-y-2.5">
              {Array.from({ length: 5 }).map((_, i) => (
                <Skeleton key={i} className="h-14 w-full" />
              ))}
            </div>
          ) : reportsQuery.isError ? (
            <div className="p-6">
              <EmptyState
                icon={<ShieldAlert className="h-5 w-5" />}
                title={t("reports.loadError")}
              />
            </div>
          ) : reports.length === 0 ? (
            <div className="p-6">
              <EmptyState
                icon={<BarChart3 className="h-5 w-5" />}
                title={t("reports.emptyTitle")}
              />
            </div>
          ) : (
            <>
              <div className="divide-y divide-subtle">
                {reports.map((rep) => {
                  const active = selectedReport?.id === rep.id;
                  const title =
                    rep.title ||
                    `${t(`reports.periods.${rep.period_type || "manual"}`, { defaultValue: rep.period_type })} · ${formatDateTime(rep.created_at)}`;
                  return (
                    <div
                      key={rep.id}
                      onClick={() => setSelectedId(rep.id)}
                      role="button"
                      tabIndex={0}
                      onKeyDown={(e) => {
                        if (e.key === "Enter" || e.key === " ") {
                          e.preventDefault();
                          setSelectedId(rep.id);
                        }
                      }}
                      className={cn(
                        "flex items-start justify-between gap-2 px-3.5 py-3 cursor-pointer transition-colors",
                        active
                          ? "bg-accent-subtle/50 border-l-2 border-l-accent-primary"
                          : "hover:bg-layer-transparent-hover border-l-2 border-l-transparent"
                      )}
                    >
                      <div className="min-w-0 flex-1 space-y-1">
                        <div className="truncate text-13 font-medium text-primary">{title}</div>
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge variant="neutral" size="sm">
                            {t(`reports.periods.${rep.period_type || "manual"}`, {
                              defaultValue: rep.period_type || "manual",
                            })}
                          </Badge>
                          <Badge variant={statusVariant(rep.status)} size="sm">
                            {t(`reports.statuses.${rep.status || "completed"}`, {
                              defaultValue: rep.status || "completed",
                            })}
                          </Badge>
                        </div>
                        <div className="font-code text-11 text-tertiary">
                          {formatDateTime(rep.created_at)}
                        </div>
                      </div>
                      <button
                        type="button"
                        aria-label={t("reports.deleteReport")}
                        onClick={(e) => {
                          e.stopPropagation();
                          setDeleteTarget(rep);
                        }}
                        className="rounded-md p-1.5 text-tertiary hover:text-danger-primary hover:bg-danger-subtle/50 transition-colors shrink-0"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  );
                })}
              </div>

              {total > PAGE_SIZE && (
                <div className="flex items-center justify-between gap-2 border-t border-subtle px-3 py-2 text-11 text-secondary">
                  <span>{t("common.pageOf", { page: page + 1, total: totalPages })}</span>
                  <div className="flex items-center gap-1">
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={page === 0}
                      onClick={() => setPage((p) => Math.max(0, p - 1))}
                    >
                      <ChevronLeft className="h-3.5 w-3.5" />
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      disabled={(page + 1) * PAGE_SIZE >= total}
                      onClick={() => setPage((p) => p + 1)}
                    >
                      <ChevronRight className="h-3.5 w-3.5" />
                    </Button>
                  </div>
                </div>
              )}
            </>
          )}
        </div>

        {/* Right detail panel */}
        <div className="lg:col-span-8 space-y-4">
          {!selectedReport ? (
            <div className="rounded-xl border border-subtle bg-surface-1 p-10">
              <EmptyState
                icon={<BarChart3 className="h-5 w-5" />}
                title={t("reports.selectReport")}
              />
            </div>
          ) : (
            <ReportDetailView
              report={selectedReport}
              showMarkdown={showMarkdown}
              onToggleMarkdown={() => setShowMarkdown((v) => !v)}
              onDownload={() => downloadMarkdown(selectedReport)}
              onDelete={() => setDeleteTarget(selectedReport)}
            />
          )}
        </div>
      </div>

      {/* Generate Report Modal */}
      <Modal
        open={generateOpen}
        onClose={() => setGenerateOpen(false)}
        title={t("reports.generateModal.title")}
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setGenerateOpen(false)}>
              {t("common.cancel")}
            </Button>
            <Button
              variant="primary"
              loading={generateMutation.isPending}
              onClick={() => generateMutation.mutate()}
            >
              {t("reports.generateModal.submit")}
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          <div className="space-y-1.5">
            <label className="text-12 font-medium text-secondary">
              {t("reports.generateModal.periodLabel")}
            </label>
            <Select
              value={genPeriod}
              onChange={(e) => setGenPeriod(e.target.value as ReportPeriodType)}
              className="w-full"
            >
              <option value="manual">{t("reports.periods.manual")}</option>
              <option value="daily">{t("reports.periods.daily")}</option>
              <option value="weekly">{t("reports.periods.weekly")}</option>
              <option value="monthly">{t("reports.periods.monthly")}</option>
            </Select>
          </div>
          <Input
            label={t("reports.generateModal.titleLabel")}
            placeholder={t("reports.generateModal.titlePlaceholder")}
            value={genTitle}
            onChange={(e) => setGenTitle(e.target.value)}
          />
          {genError && <p className="text-12 text-danger-primary">{genError}</p>}
        </div>
      </Modal>

      {/* Schedule Settings Modal */}
      <Modal
        open={scheduleOpen}
        onClose={() => setScheduleOpen(false)}
        title={t("reports.scheduleModal.title")}
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setScheduleOpen(false)}>
              {t("common.cancel")}
            </Button>
            <Button
              variant="primary"
              loading={scheduleMutation.isPending}
              onClick={() => scheduleMutation.mutate()}
            >
              {t("common.save")}
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          <label className="flex items-center justify-between gap-3 cursor-pointer">
            <span className="text-13 font-medium text-primary">
              {t("reports.scheduleModal.enabled")}
            </span>
            <input
              type="checkbox"
              checked={scheduleForm.enabled}
              onChange={(e) =>
                setScheduleForm((prev) => ({ ...prev, enabled: e.target.checked }))
              }
              className="h-4 w-4 accent-[var(--bg-accent-primary)]"
            />
          </label>

          <div className="space-y-1.5">
            <label className="text-12 font-medium text-secondary">
              {t("reports.scheduleModal.periodType")}
            </label>
            <Select
              value={scheduleForm.period_type}
              onChange={(e) =>
                setScheduleForm((prev) => ({
                  ...prev,
                  period_type: e.target.value as "daily" | "weekly" | "monthly",
                }))
              }
              className="w-full"
            >
              <option value="daily">{t("reports.periods.daily")}</option>
              <option value="weekly">{t("reports.periods.weekly")}</option>
              <option value="monthly">{t("reports.periods.monthly")}</option>
            </Select>
          </div>

          <Input
            label={t("reports.scheduleModal.runHourUtc")}
            type="number"
            min={0}
            max={23}
            value={String(scheduleForm.run_hour_utc)}
            onChange={(e) =>
              setScheduleForm((prev) => ({
                ...prev,
                run_hour_utc: Number(e.target.value),
              }))
            }
          />

          {scheduleForm.period_type === "weekly" && (
            <div className="space-y-1.5">
              <label className="text-12 font-medium text-secondary">
                {t("reports.scheduleModal.runWeekday")}
              </label>
              <Select
                value={String(scheduleForm.run_weekday)}
                onChange={(e) =>
                  setScheduleForm((prev) => ({
                    ...prev,
                    run_weekday: Number(e.target.value),
                  }))
                }
                className="w-full"
              >
                {([0, 1, 2, 3, 4, 5, 6] as const).map((d) => (
                  <option key={d} value={String(d)}>
                    {t(`reports.scheduleModal.weekdays.${d}`)}
                  </option>
                ))}
              </Select>
            </div>
          )}

          {scheduleForm.period_type === "monthly" && (
            <Input
              label={t("reports.scheduleModal.runDayOfMonth")}
              type="number"
              min={1}
              max={28}
              value={String(scheduleForm.run_day_of_month)}
              onChange={(e) =>
                setScheduleForm((prev) => ({
                  ...prev,
                  run_day_of_month: Number(e.target.value),
                }))
              }
            />
          )}

          <Input
            label={t("reports.scheduleModal.retentionDays")}
            type="number"
            min={7}
            max={3650}
            value={String(scheduleForm.retention_days)}
            onChange={(e) =>
              setScheduleForm((prev) => ({
                ...prev,
                retention_days: Number(e.target.value),
              }))
            }
          />

          {scheduleForm.last_run_at && (
            <p className="text-11 text-tertiary font-code">
              {t("reports.scheduleModal.lastRun", {
                time: formatDateTime(scheduleForm.last_run_at),
                status: scheduleForm.last_status || "—",
              })}
            </p>
          )}
          {scheduleError && <p className="text-12 text-danger-primary">{scheduleError}</p>}
        </div>
      </Modal>

      {/* Delete Confirmation Modal */}
      <ConfirmDeleteModal
        open={Boolean(deleteTarget)}
        title={t("reports.deleteModal.title")}
        description={t("reports.deleteModal.description", {
          title: deleteTarget?.title || deleteTarget?.id.slice(0, 8) || "",
        })}
        confirmLabel={t("reports.deleteModal.confirm")}
        expectedValue={deleteTarget?.title || deleteTarget?.id.slice(0, 8) || ""}
        resourceName={deleteTarget?.title || deleteTarget?.id.slice(0, 8) || ""}
        loading={deleteMutation.isPending}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
      />
    </div>
  );
}

function ReportDetailView({
  report,
  showMarkdown,
  onToggleMarkdown,
  onDownload,
  onDelete,
}: {
  report: StoredSystemReport;
  showMarkdown: boolean;
  onToggleMarkdown: () => void;
  onDownload: () => void;
  onDelete: () => void;
}) {
  const { t } = useTranslation("admin");
  const p = report.payload;
  const usersTotal = p.users?.total ?? p.entities.users;
  const infra = p.infrastructure;
  const sysLogs = p.system_logs;

  const breakdownRows = [
    {
      label: t("reports.sections.computeJobs"),
      total: infra?.compute_jobs_in_period ?? 0,
      ok: infra?.compute_jobs_succeeded_in_period ?? 0,
      fail: infra?.compute_jobs_failed_in_period ?? 0,
    },
    {
      label: t("reports.sections.nodeTasks"),
      total: infra?.node_task_runs_in_period ?? 0,
      ok: Math.max(0, (infra?.node_task_runs_in_period ?? 0) - (infra?.node_task_runs_failed_in_period ?? 0)),
      fail: infra?.node_task_runs_failed_in_period ?? 0,
    },
    {
      label: t("reports.kpis.nodes"),
      total: infra?.nodes_total ?? 0,
      ok: infra?.nodes_online ?? 0,
      fail: infra?.nodes_offline ?? 0,
    },
    {
      label: t("reports.kpis.printers"),
      total: infra?.printers_total ?? 0,
      ok: infra?.printers_online ?? 0,
      fail: infra?.printers_error ?? 0,
    },
  ];

  const topActions = sysLogs?.top_actions ?? [];
  const maxActionCount = Math.max(1, ...topActions.map((a) => a.count));
  const topErrors = p.logs.top_errors ?? [];

  return (
    <div className="space-y-4">
      {/* Report header card */}
      <div className="rounded-xl border border-subtle bg-surface-1 p-5 flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0 space-y-1.5">
          <h2 className="text-16 font-semibold text-primary break-words">
            {report.title || report.id}
          </h2>
          <div className="flex flex-wrap items-center gap-2 text-11">
            <Badge variant="neutral">
              {t(`reports.periods.${report.period_type || "manual"}`, {
                defaultValue: report.period_type,
              })}
            </Badge>
            <Badge variant={statusVariant(report.status)}>
              {t(`reports.statuses.${report.status || "completed"}`, {
                defaultValue: report.status,
              })}
            </Badge>
            <Badge variant="info">
              {t(`reports.triggers.${report.trigger_type}`, {
                defaultValue: report.trigger_type,
              })}
            </Badge>
            <span className="font-code text-tertiary">
              {formatDateTime(report.period_start)} → {formatDateTime(report.period_end)}
            </span>
          </div>
        </div>
        <div className="flex items-center gap-2 shrink-0">
          <Button variant="secondary" size="sm" onClick={onDownload}>
            <Download className="h-3.5 w-3.5" />
            <span>{t("reports.downloadMd")}</span>
          </Button>
          <Button variant="ghost" size="sm" onClick={onDelete} className="text-danger-primary hover:bg-danger-subtle/50">
            <Trash2 className="h-3.5 w-3.5" />
            <span>{t("reports.deleteReport")}</span>
          </Button>
        </div>
      </div>

      {/* KPI cards grid */}
      <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
        <KpiCard
          label={t("reports.kpis.users")}
          value={usersTotal}
          meta={
            p.users
              ? t("reports.kpis.activeUsers", { active: p.users.active, disabled: p.users.disabled })
              : undefined
          }
          sub={p.users ? t("reports.kpis.newUsers", { count: p.users.new_in_period }) : undefined}
        />
        <KpiCard
          label={t("reports.kpis.issues")}
          value={p.entities.issues}
          meta={t("reports.kpis.issuesMeta", {
            created: p.entities.issues_created_in_period ?? 0,
            completed: p.entities.issues_completed_in_period ?? 0,
          })}
          sub={t("reports.kpis.issuesOpen", { count: p.entities.issues_open ?? 0 })}
        />
        <KpiCard
          label={t("reports.kpis.nodes")}
          value={infra?.nodes_total ?? 0}
          meta={t("reports.kpis.nodesMeta", {
            online: infra?.nodes_online ?? 0,
            offline: infra?.nodes_offline ?? 0,
          })}
          sub={t("reports.kpis.computeMeta", {
            online: infra?.compute_nodes_online ?? 0,
            total: infra?.compute_nodes_total ?? 0,
          })}
        />
        <KpiCard
          label={t("reports.kpis.printers")}
          value={infra?.printers_total ?? 0}
          meta={t("reports.kpis.printersMeta", {
            printing: infra?.printers_printing ?? 0,
            error: infra?.printers_error ?? 0,
          })}
          sub={t("reports.kpis.printersOnline", { online: infra?.printers_online ?? 0 })}
        />
        <KpiCard
          label={t("reports.kpis.systemLogs")}
          value={sysLogs?.total_in_period ?? 0}
          meta={t("reports.kpis.logsMeta", {
            error: sysLogs?.error ?? 0,
            security: sysLogs?.security ?? 0,
          })}
          sub={t("reports.kpis.logsAuth", {
            failed: sysLogs?.failed_auth ?? 0,
            rl: sysLogs?.rate_limited ?? 0,
          })}
        />
        <KpiCard
          label={t("reports.kpis.http")}
          value={p.http.total_requests}
          meta={t("reports.kpis.httpMeta", {
            pct: p.http.error_rate_pct.toFixed(2),
            p95: p.http.latency_p95_ms.toFixed(1),
          })}
          sub={t("reports.kpis.httpTotal", { count: p.http.total_requests })}
        />
        <KpiCard
          label={t("reports.kpis.storage")}
          value={formatBytes(p.entities.storage_bytes ?? 0)}
          meta={t("reports.kpis.storageMeta", {
            attachments: p.entities.attachments,
            pages: p.entities.pages,
          })}
        />
        <KpiCard
          label={t("reports.kpis.alerts")}
          value={infra?.alert_events_firing ?? 0}
          meta={t("reports.kpis.alertsMeta", {
            firing: infra?.alert_events_firing ?? 0,
            period: infra?.alert_events_in_period ?? 0,
          })}
        />
      </div>

      {/* Pure CSS Breakdown bars */}
      <div className="rounded-xl border border-subtle bg-surface-1 p-5 space-y-3">
        <h3 className="text-13 font-semibold text-primary">{t("reports.sections.breakdown")}</h3>
        <div className="space-y-3">
          {breakdownRows.map((row) => {
            const denom = Math.max(1, row.total);
            const okPct = row.total === 0 ? 0 : Math.round((row.ok / denom) * 100);
            const failPct = row.total === 0 ? 0 : Math.round((row.fail / denom) * 100);
            return (
              <div key={row.label} className="space-y-1">
                <div className="flex items-center justify-between text-12">
                  <span className="text-secondary">{row.label}</span>
                  <span className="font-code text-11 text-primary tabular-nums">
                    {row.ok} / {row.total} {row.fail > 0 ? `(${row.fail} err/off)` : ""}
                  </span>
                </div>
                <div className="h-2 w-full rounded-full bg-layer-2 overflow-hidden flex">
                  {okPct > 0 && (
                    <div
                      className="h-full bg-success-primary transition-[width] duration-300"
                      style={{ width: `${okPct}%` }}
                    />
                  )}
                  {failPct > 0 && (
                    <div
                      className="h-full bg-danger-primary transition-[width] duration-300"
                      style={{ width: `${failPct}%` }}
                    />
                  )}
                </div>
              </div>
            );
          })}
        </div>
      </div>

      {/* Runtime & Top Actions/Errors */}
      <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2.5">
          <h3 className="text-13 font-semibold text-primary">{t("reports.sections.topActions")}</h3>
          {topActions.length === 0 ? (
            <p className="text-12 text-tertiary">{t("reports.sections.noTopActions")}</p>
          ) : (
            <div className="space-y-2">
              {topActions.map((item) => (
                <div key={item.action} className="space-y-1">
                  <div className="flex items-center justify-between text-12 gap-2">
                    <span className="font-code text-11 text-secondary truncate">{item.action}</span>
                    <span className="font-code text-11 text-primary tabular-nums shrink-0">{item.count}</span>
                  </div>
                  <div className="h-1.5 rounded-full bg-layer-2 overflow-hidden">
                    <div
                      className="h-full bg-accent-primary"
                      style={{ width: `${Math.round((item.count / maxActionCount) * 100)}%` }}
                    />
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-3">
          <h3 className="text-13 font-semibold text-primary">{t("reports.sections.runtime")}</h3>
          <dl className="flex flex-wrap gap-2 text-12">
            <div className="flex-1 min-w-fit rounded-lg bg-layer-1/60 px-2.5 py-2">
              <dt className="text-11 text-tertiary whitespace-nowrap">{t("reports.sections.database")}</dt>
              <dd className="mt-0.5 font-code text-primary whitespace-nowrap">{p.database.state || "—"}</dd>
            </div>
            <div className="flex-1 min-w-fit rounded-lg bg-layer-1/60 px-2.5 py-2">
              <dt className="text-11 text-tertiary whitespace-nowrap">{t("reports.sections.redis")}</dt>
              <dd className="mt-0.5 font-code text-primary whitespace-nowrap">{p.redis.mode || "—"}</dd>
            </div>
            <div className="flex-1 min-w-fit rounded-lg bg-layer-1/60 px-2.5 py-2">
              <dt className="text-11 text-tertiary whitespace-nowrap">{t("reports.sections.backup")}</dt>
              <dd className="mt-0.5 font-code text-primary whitespace-nowrap">{p.backup.total_archives}</dd>
            </div>
          </dl>

          <div className="space-y-1.5 pt-1 border-t border-subtle">
            <h4 className="text-12 font-medium text-secondary">{t("reports.sections.topErrors")}</h4>
            {topErrors.length === 0 ? (
              <p className="text-12 text-tertiary">{t("reports.sections.noTopErrors")}</p>
            ) : (
              <ul className="space-y-1">
                {topErrors.slice(0, 5).map((e) => (
                  <li key={e.message} className="flex items-center justify-between gap-2 text-12">
                    <span className="font-code text-11 text-danger-primary truncate">{e.message}</span>
                    <span className="font-code text-11 text-secondary tabular-nums shrink-0">{e.count}</span>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </div>
      </div>

      {/* Collapsible Markdown summary */}
      <div className="rounded-xl border border-subtle bg-surface-1 overflow-hidden">
        <button
          type="button"
          onClick={onToggleMarkdown}
          className="flex w-full items-center justify-between px-4 py-3 text-13 font-medium text-primary hover:bg-layer-transparent-hover transition-colors"
        >
          <span>{t("reports.sections.markdown")}</span>
          <span className="text-11 text-tertiary">{showMarkdown ? "−" : "+"}</span>
        </button>
        {showMarkdown && (
          <pre className="border-t border-subtle bg-layer-1 p-4 font-code text-11 text-secondary overflow-auto max-h-96 whitespace-pre-wrap">
            {report.summary_markdown}
          </pre>
        )}
      </div>
    </div>
  );
}

function KpiCard({
  label,
  value,
  meta,
  sub,
}: {
  label: string;
  value: string | number;
  meta?: string;
  sub?: string;
}) {
  return (
    <div className="rounded-xl border border-subtle bg-surface-1 px-4 py-3 space-y-1">
      <div className="text-11 text-tertiary">{label}</div>
      <div className="text-20 font-semibold text-primary tabular-nums">{value}</div>
      {meta && <div className="text-11 text-secondary truncate">{meta}</div>}
      {sub && <div className="text-11 text-tertiary truncate">{sub}</div>}
    </div>
  );
}
