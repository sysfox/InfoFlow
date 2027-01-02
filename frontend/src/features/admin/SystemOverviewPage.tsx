import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Activity,
  Archive,
  Database,
  GitBranch,
  HardDrive,
  RefreshCw,
  Server,
  ShieldAlert,
} from "lucide-react";
import { useAuth } from "../../hooks/useAuth";
import { formatDateTime } from "../../i18n/format";
import { Badge, Button, EmptyState, Skeleton } from "../../components/ui";
import { adminApi } from "./api";

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let val = bytes;
  let idx = 0;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx += 1;
  }
  return `${val >= 10 || idx === 0 ? val.toFixed(0) : val.toFixed(1)} ${units[idx]}`;
}

function formatUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return "0s";
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m`;
  return `${Math.floor(seconds)}s`;
}

function StatRow({ label, value }: { label: string; value: string | number }) {
  return (
    <div className="flex items-center justify-between gap-3 py-1.5 text-12 border-b border-subtle/60 last:border-b-0">
      <span className="text-secondary truncate">{label}</span>
      <span className="font-mono font-medium text-primary whitespace-nowrap tabular-nums">
        {value}
      </span>
    </div>
  );
}

export function SystemOverviewPage() {
  const { t } = useTranslation("admin");
  const { user } = useAuth();
  const isSystemAdmin = user?.is_system_admin === true;

  const overviewQuery = useQuery({
    queryKey: ["admin", "overview"],
    queryFn: () => adminApi.getOverview(),
    enabled: isSystemAdmin,
    staleTime: 15_000,
  });

  const liveQuery = useQuery({
    queryKey: ["admin", "metrics", "live"],
    queryFn: () => adminApi.getLiveMetrics(),
    enabled: isSystemAdmin,
    staleTime: 15_000,
  });

  if (!isSystemAdmin) {
    return (
      <div className="flex flex-1 items-center justify-center p-8">
        <EmptyState
          icon={<ShieldAlert className="h-5 w-5" />}
          title={t("accessDeniedTitle")}
        />
      </div>
    );
  }

  const overview = overviewQuery.data;
  const runtime = liveQuery.data?.runtime ?? overview?.runtime;
  const http = liveQuery.data?.http ?? overview?.http;
  const logs = liveQuery.data?.logs ?? overview?.logs;
  const entities = liveQuery.data?.entities ?? overview?.entities;
  const isFetching = overviewQuery.isFetching || liveQuery.isFetching;

  const handleRefresh = () => {
    void overviewQuery.refetch();
    void liveQuery.refetch();
  };

  return (
    <div className="flex flex-1 flex-col min-h-0 overflow-y-auto scrollbar-sm">
      <div className="w-full max-w-6xl mx-auto px-4 sm:px-6 py-5 sm:py-6 space-y-5">
        <div className="flex items-center justify-between gap-3">
          <div className="flex items-center gap-2 min-w-0">
            <Activity className="h-5 w-5 text-icon-secondary shrink-0" />
            <h1 className="text-18 font-semibold text-primary truncate">{t("overview.title")}</h1>
          </div>
          <Button
            variant="secondary"
            size="sm"
            onClick={handleRefresh}
            loading={isFetching}
          >
            <RefreshCw className="h-3.5 w-3.5" />
            <span>{t("common.refresh")}</span>
          </Button>
        </div>

        {(overviewQuery.isError || liveQuery.isError) && (
          <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-4 py-2.5 text-12 text-danger-primary">
            {t("overview.loadError")}
          </div>
        )}

        {overviewQuery.isLoading && !overview ? (
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            <Skeleton className="h-44 rounded-xl" />
            <Skeleton className="h-44 rounded-xl" />
            <Skeleton className="h-44 rounded-xl" />
            <Skeleton className="h-44 rounded-xl" />
          </div>
        ) : overview ? (
          <>
            {/* Top Infrastructure Cards */}
            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              {/* Database */}
              <section className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2">
                <div className="flex items-center justify-between gap-2 pb-1">
                  <div className="flex items-center gap-2">
                    <Database className="h-4 w-4 text-icon-secondary" />
                    <h2 className="text-13 font-semibold text-primary">
                      {t("overview.database.title")}
                    </h2>
                  </div>
                  <Badge
                    variant={overview.database.primary.healthy ? "success" : "danger"}
                    size="sm"
                  >
                    {overview.database.state}
                  </Badge>
                </div>
                <div>
                  <StatRow label={t("overview.database.activeNode")} value={overview.database.active_node} />
                  <StatRow label={t("overview.database.failovers")} value={overview.database.failover_count} />
                  <StatRow
                    label={`${t("overview.database.primary")} (${t("overview.database.pool")})`}
                    value={`${overview.database.primary.healthy ? t("overview.database.healthy") : t("overview.database.unhealthy")} · ${overview.database.primary.pool_stats.acquired_conns}/${overview.database.primary.pool_stats.max_conns}`}
                  />
                  <StatRow
                    label={t("overview.database.secondary")}
                    value={
                      overview.database.secondary.configured
                        ? overview.database.secondary.healthy
                          ? t("overview.database.healthy")
                          : t("overview.database.unhealthy")
                        : t("overview.database.notConfigured")
                    }
                  />
                </div>
              </section>

              {/* Redis */}
              <section className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2">
                <div className="flex items-center justify-between gap-2 pb-1">
                  <div className="flex items-center gap-2">
                    <Server className="h-4 w-4 text-icon-secondary" />
                    <h2 className="text-13 font-semibold text-primary">
                      {t("overview.redis.title")}
                    </h2>
                  </div>
                  <Badge
                    variant={overview.redis.mode === "disabled" ? "neutral" : "info"}
                    size="sm"
                  >
                    {overview.redis.mode}
                  </Badge>
                </div>
                <div>
                  <StatRow label={t("overview.redis.circuit")} value={overview.redis.circuit_state} />
                  <StatRow label={t("overview.redis.fallbackHits")} value={overview.redis.fallback_hits} />
                  <StatRow label={t("overview.redis.failures")} value={overview.redis.total_failures} />
                  <StatRow label={t("overview.redis.cacheSize")} value={overview.redis.fallback_cache_size} />
                </div>
              </section>

              {/* Migrations */}
              <section className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2">
                <div className="flex items-center justify-between gap-2 pb-1">
                  <div className="flex items-center gap-2">
                    <GitBranch className="h-4 w-4 text-icon-secondary" />
                    <h2 className="text-13 font-semibold text-primary">
                      {t("overview.migrations.title")}
                    </h2>
                  </div>
                  {overview.migrations && (
                    <Badge variant={overview.migrations.dirty ? "danger" : "success"} size="sm">
                      {overview.migrations.dirty
                        ? t("overview.migrations.dirty")
                        : t("overview.migrations.clean")}
                    </Badge>
                  )}
                </div>
                {overview.migrations && (
                  <div>
                    <StatRow
                      label={t("overview.migrations.version")}
                      value={overview.migrations.current_version || "—"}
                    />
                    <StatRow
                      label={t("overview.migrations.applied")}
                      value={overview.migrations.applied?.length ?? 0}
                    />
                    <StatRow
                      label={t("overview.migrations.pending")}
                      value={overview.migrations.pending?.length ?? 0}
                    />
                    <StatRow
                      label={t("overview.migrations.mismatches")}
                      value={overview.migrations.checksum_mismatches?.length ?? 0}
                    />
                  </div>
                )}
              </section>

              {/* Backups */}
              <section className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2">
                <div className="flex items-center justify-between gap-2 pb-1">
                  <div className="flex items-center gap-2">
                    <Archive className="h-4 w-4 text-icon-secondary" />
                    <h2 className="text-13 font-semibold text-primary">
                      {t("overview.backup.title")}
                    </h2>
                  </div>
                  <Badge variant={overview.backup.enabled ? "success" : "neutral"} size="sm">
                    {overview.backup.enabled
                      ? t("overview.backup.enabled")
                      : t("overview.backup.disabled")}
                  </Badge>
                </div>
                <div>
                  <StatRow label={t("overview.backup.archives")} value={overview.backup.total_archives} />
                  <StatRow
                    label={t("overview.backup.totalSize")}
                    value={formatBytes(overview.backup.total_size_bytes)}
                  />
                  <StatRow
                    label={t("overview.backup.lastStatus")}
                    value={overview.backup.last_status || "—"}
                  />
                  <StatRow
                    label={t("overview.backup.lastBackup")}
                    value={
                      overview.backup.last_backup_at
                        ? formatDateTime(overview.backup.last_backup_at)
                        : "—"
                    }
                  />
                </div>
              </section>
            </div>

            {/* Live Metrics Cards */}
            <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-4 gap-4">
              {runtime && (
                <section className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-1.5">
                  <h2 className="text-13 font-semibold text-primary pb-1">
                    {t("overview.runtime.title")}
                  </h2>
                  <StatRow label={t("overview.runtime.uptime")} value={formatUptime(runtime.uptime_seconds)} />
                  <StatRow label={t("overview.runtime.goroutines")} value={runtime.goroutines} />
                  <StatRow label={t("overview.runtime.heap")} value={`${runtime.heap_alloc_mb.toFixed(1)} MB`} />
                  <StatRow label={t("overview.runtime.sys")} value={`${runtime.sys_mb.toFixed(1)} MB`} />
                  <StatRow label={t("overview.runtime.gc")} value={runtime.num_gc} />
                  <StatRow label={t("overview.runtime.sse")} value={runtime.active_sse} />
                </section>
              )}

              {http && (
                <section className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-1.5">
                  <h2 className="text-13 font-semibold text-primary pb-1">
                    {t("overview.http.title")}
                  </h2>
                  <StatRow label={t("overview.http.requests")} value={http.total_requests} />
                  <StatRow label={t("overview.http.errorRate")} value={`${http.error_rate_pct.toFixed(2)}%`} />
                  <StatRow label={t("overview.http.rateLimited")} value={http.rate_limited} />
                  <StatRow label={t("overview.http.slow")} value={http.slow_requests} />
                  <StatRow
                    label={`${t("overview.http.p50")} / ${t("overview.http.p95")}`}
                    value={`${http.latency_p50_ms.toFixed(1)} / ${http.latency_p95_ms.toFixed(1)} ms`}
                  />
                  <StatRow label={t("overview.http.p99")} value={`${http.latency_p99_ms.toFixed(1)} ms`} />
                </section>
              )}

              {entities && (
                <section className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-1.5">
                  <div className="flex items-center gap-1.5 pb-1">
                    <HardDrive className="h-3.5 w-3.5 text-icon-secondary" />
                    <h2 className="text-13 font-semibold text-primary">
                      {t("overview.entities.title")}
                    </h2>
                  </div>
                  <StatRow label={t("overview.entities.users")} value={entities.users} />
                  <StatRow label={t("overview.entities.workspaces")} value={entities.workspaces} />
                  <StatRow label={t("overview.entities.projects")} value={entities.projects} />
                  <StatRow label={t("overview.entities.issues")} value={entities.issues} />
                  <StatRow label={t("overview.entities.pages")} value={entities.pages} />
                  <StatRow label={t("overview.entities.attachments")} value={entities.attachments} />
                </section>
              )}

              {logs && (
                <section className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-1.5">
                  <h2 className="text-13 font-semibold text-primary pb-1">
                    {t("overview.logsSummary.title")}
                  </h2>
                  <StatRow label={t("overview.logsSummary.info")} value={logs.info} />
                  <StatRow label={t("overview.logsSummary.warn")} value={logs.warn} />
                  <StatRow label={t("overview.logsSummary.error")} value={logs.error} />
                  <StatRow label={t("overview.logsSummary.debug")} value={logs.debug} />
                </section>
              )}
            </div>
          </>
        ) : null}
      </div>
    </div>
  );
}
