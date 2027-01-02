import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  ArrowLeftRight,
  Database,
  RefreshCw,
  ShieldAlert,
} from "lucide-react";
import { useAuth } from "../../hooks/useAuth";
import { formatDateTime } from "../../i18n/format";
import { ApiError } from "../../api/client";
import {
  Badge,
  Button,
  EmptyState,
  Modal,
  Skeleton,
} from "../../components/ui";
import { adminApi } from "./api";
import type { DbNodeStatus, SyncReport } from "./types";

function NodeCard({
  node,
  label,
  isActive,
}: {
  node: DbNodeStatus;
  label: string;
  isActive: boolean;
}) {
  const { t } = useTranslation("admin");
  return (
    <section className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2.5">
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 min-w-0">
          <Database className="h-4 w-4 text-icon-secondary shrink-0" />
          <h2 className="text-13 font-semibold text-primary truncate">{label}</h2>
          {isActive && (
            <Badge variant="accent" size="sm">
              {t("database.active")}
            </Badge>
          )}
        </div>
        <Badge
          variant={!node.configured ? "neutral" : node.healthy ? "success" : "danger"}
          size="sm"
        >
          {!node.configured
            ? t("overview.database.notConfigured")
            : node.healthy
              ? t("overview.database.healthy")
              : t("overview.database.unhealthy")}
        </Badge>
      </div>

      {node.configured && (
        <div className="text-12 space-y-1.5">
          <div className="flex justify-between gap-2 py-1 border-b border-subtle/60">
            <span className="text-secondary">{t("database.latency")}</span>
            <span className="font-mono tabular-nums text-primary">{node.latency_ms} ms</span>
          </div>
          <div className="flex justify-between gap-2 py-1 border-b border-subtle/60">
            <span className="text-secondary">{t("database.pool")}</span>
            <span className="font-mono tabular-nums text-primary">
              {node.pool_stats.acquired_conns} / {node.pool_stats.idle_conns} / {node.pool_stats.max_conns}
            </span>
          </div>
          <div className="flex justify-between gap-2 py-1">
            <span className="text-secondary">{t("database.recovery")}</span>
            <span className="font-mono text-primary">{node.in_recovery ? "standby" : "read-write"}</span>
          </div>
          {node.last_error && (
            <p className="rounded-md bg-danger-subtle px-2.5 py-1.5 text-11 text-danger-primary break-words">
              {node.last_error}
            </p>
          )}
        </div>
      )}
    </section>
  );
}

export function SystemDatabasePage() {
  const { t } = useTranslation("admin");
  const { user } = useAuth();
  const queryClient = useQueryClient();
  const isSystemAdmin = user?.is_system_admin === true;

  const [actionError, setActionError] = useState("");
  const [syncResult, setSyncResult] = useState<SyncReport | null>(null);
  const [failoverOpen, setFailoverOpen] = useState(false);
  const [target, setTarget] = useState<"primary" | "secondary">("secondary");
  const [force, setForce] = useState(false);

  const statusQuery = useQuery({
    queryKey: ["admin", "db", "status"],
    queryFn: () => adminApi.getDbStatus(),
    enabled: isSystemAdmin,
    staleTime: 10_000,
  });

  const syncMutation = useMutation({
    mutationFn: () => adminApi.syncStandbyDb(),
    onSuccess: async (report) => {
      setSyncResult(report);
      setActionError("");
      await queryClient.invalidateQueries({ queryKey: ["admin", "db", "status"] });
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("database.syncError"));
    },
  });

  const failoverMutation = useMutation({
    mutationFn: () => adminApi.failoverDb({ target, force }),
    onSuccess: async () => {
      setFailoverOpen(false);
      setForce(false);
      setActionError("");
      await queryClient.invalidateQueries({ queryKey: ["admin", "db", "status"] });
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("database.failoverError"));
    },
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

  const status = statusQuery.data;
  const lastSync = syncResult ?? status?.last_sync ?? null;
  const events = status?.events ?? [];

  const openFailoverModal = () => {
    if (!status) return;
    setTarget(status.active_node === "primary" ? "secondary" : "primary");
    setForce(false);
    setActionError("");
    setFailoverOpen(true);
  };

  return (
    <div className="flex flex-1 flex-col min-h-0 overflow-y-auto scrollbar-sm">
      <div className="w-full max-w-6xl mx-auto px-4 sm:px-6 py-5 sm:py-6 space-y-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-2 min-w-0">
            <Database className="h-5 w-5 text-icon-secondary shrink-0" />
            <h1 className="text-18 font-semibold text-primary truncate">{t("database.title")}</h1>
            {status && (
              <Badge variant="info" size="sm" className="whitespace-nowrap">
                {status.state}
              </Badge>
            )}
          </div>
          <div className="flex items-center gap-2">
            <Button
              variant="secondary"
              size="sm"
              onClick={() => void statusQuery.refetch()}
              loading={statusQuery.isFetching}
            >
              <RefreshCw className="h-3.5 w-3.5" />
              <span>{t("common.refresh")}</span>
            </Button>
            <Button
              variant="secondary"
              size="sm"
              loading={syncMutation.isPending}
              disabled={!status?.secondary.configured}
              onClick={() => syncMutation.mutate()}
            >
              <RefreshCw className="h-3.5 w-3.5" />
              <span>{t("database.syncNow")}</span>
            </Button>
            <Button
              variant="danger"
              size="sm"
              disabled={!status?.secondary.configured}
              onClick={openFailoverModal}
            >
              <ArrowLeftRight className="h-3.5 w-3.5" />
              <span>{t("database.failover")}</span>
            </Button>
          </div>
        </div>

        {(statusQuery.isError || actionError) && (
          <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-4 py-2.5 text-12 text-danger-primary">
            {actionError || t("database.loadError")}
          </div>
        )}

        {statusQuery.isLoading && !status ? (
          <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
            <Skeleton className="h-44 rounded-xl" />
            <Skeleton className="h-44 rounded-xl" />
          </div>
        ) : status ? (
          <>
            <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
              <NodeCard
                node={status.primary}
                label={t("overview.database.primary")}
                isActive={status.active_node === "primary"}
              />
              <NodeCard
                node={status.secondary}
                label={t("overview.database.secondary")}
                isActive={status.active_node === "secondary"}
              />
            </div>

            {lastSync && (
              <section className="rounded-xl border border-subtle bg-surface-1 p-4 space-y-2">
                <h2 className="text-13 font-semibold text-primary">{t("database.lastSync")}</h2>
                <div className="grid grid-cols-2 sm:grid-cols-4 gap-3 text-12">
                  <div>
                    <p className="text-tertiary">{t("database.route")}</p>
                    <p className="font-mono text-primary">
                      {lastSync.source} → {lastSync.target}
                    </p>
                  </div>
                  <div>
                    <p className="text-tertiary">{t("database.tablesSynced")}</p>
                    <p className="font-mono tabular-nums text-primary">{lastSync.tables_synced}</p>
                  </div>
                  <div>
                    <p className="text-tertiary">{t("database.rowsSynced")}</p>
                    <p className="font-mono tabular-nums text-primary">{lastSync.total_rows}</p>
                  </div>
                  <div>
                    <p className="text-tertiary">{t("database.duration")}</p>
                    <p className="font-mono tabular-nums text-primary">{lastSync.duration_ms} ms</p>
                  </div>
                </div>
                {lastSync.error && (
                  <p className="text-11 text-danger-primary">{lastSync.error}</p>
                )}
              </section>
            )}

            <section className="rounded-xl border border-subtle bg-surface-1 overflow-hidden">
              <div className="px-4 py-3 border-b border-subtle">
                <h2 className="text-13 font-semibold text-primary">{t("database.eventsTitle")}</h2>
              </div>
              {events.length === 0 ? (
                <div className="px-4 py-6 text-12 text-tertiary text-center">
                  {t("database.noEvents")}
                </div>
              ) : (
                <div className="overflow-x-auto">
                  <table className="w-full border-collapse text-left text-12">
                    <thead className="bg-layer-1 border-b border-subtle text-11 text-tertiary">
                      <tr>
                        <th className="px-4 py-2">{t("database.events.time")}</th>
                        <th className="px-3 py-2">{t("database.events.transition")}</th>
                        <th className="px-3 py-2">{t("database.events.mode")}</th>
                        <th className="px-4 py-2">{t("database.events.reason")}</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-subtle">
                      {events.map((ev, idx) => (
                        <tr key={`${ev.timestamp}-${idx}`}>
                          <td className="px-4 py-2.5 whitespace-nowrap text-tertiary tabular-nums">
                            {formatDateTime(ev.timestamp)}
                          </td>
                          <td className="px-3 py-2.5 whitespace-nowrap font-mono text-primary">
                            {ev.from} → {ev.to}
                          </td>
                          <td className="px-3 py-2.5 whitespace-nowrap">
                            <Badge variant={ev.automatic ? "warning" : "info"} size="sm">
                              {ev.automatic ? t("database.events.auto") : t("database.events.manual")}
                            </Badge>
                          </td>
                          <td className="px-4 py-2.5 text-secondary">{ev.reason}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
            </section>
          </>
        ) : null}
      </div>

      {/* Danger Failover Confirm Modal */}
      <Modal
        open={failoverOpen}
        onClose={() => setFailoverOpen(false)}
        title={t("database.failoverModal.title")}
        description={t("database.failoverModal.description")}
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setFailoverOpen(false)}>
              {t("common.cancel")}
            </Button>
            <Button
              variant="danger"
              loading={failoverMutation.isPending}
              onClick={() => failoverMutation.mutate()}
            >
              {t("database.failoverModal.confirm")}
            </Button>
          </>
        }
      >
        <div className="space-y-4">
          <div className="flex flex-col gap-1.5">
            <label htmlFor="failover-target" className="text-12 font-medium text-secondary">
              {t("database.failoverModal.targetLabel")}
            </label>
            <select
              id="failover-target"
              value={target}
              onChange={(e) => setTarget(e.target.value as "primary" | "secondary")}
              className="h-9 rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none focus:border-accent-strong"
            >
              <option value="primary">{t("overview.database.primary")}</option>
              <option value="secondary">{t("overview.database.secondary")}</option>
            </select>
          </div>
          <label className="flex items-center gap-2 text-13 text-primary cursor-pointer select-none">
            <input
              type="checkbox"
              checked={force}
              onChange={(e) => setForce(e.target.checked)}
              className="rounded border-subtle"
            />
            <span>{t("database.failoverModal.forceLabel")}</span>
          </label>
        </div>
      </Modal>
    </div>
  );
}
