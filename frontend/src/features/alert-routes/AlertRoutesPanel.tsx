import { useId, useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { BellRing, Pencil, Plus, Trash2 } from "lucide-react";
import {
  Badge,
  Button,
  ConfirmDeleteModal,
  EmptyState,
  Input,
  Modal,
  SkeletonRow,
  cn,
  type BadgeVariant,
} from "../../components/ui";
import {
  alertRouteKeys,
  createAlertRoute,
  deleteAlertRoute,
  fetchAlertRoutes,
  updateAlertRoute,
  useAlertRoutesT,
} from "./api";
import type {
  AlertPriority,
  AlertRoute,
  AlertSourceType,
  MemberOption,
  NodeOption,
  StateOption,
} from "./types";

const SOURCE_TYPES: AlertSourceType[] = ["node_alert", "printer_fail", "compute_fail", "any"];
const PRIORITIES: AlertPriority[] = ["urgent", "high", "medium", "low", "none"];
type KnownSeverity = "info" | "warning" | "critical";
const SEVERITIES: KnownSeverity[] = ["info", "warning", "critical"];

function isKnownSeverity(value: string): value is KnownSeverity {
  return value === "info" || value === "warning" || value === "critical";
}

function priorityVariant(p: AlertPriority): BadgeVariant {
  switch (p) {
    case "urgent":
      return "danger";
    case "high":
      return "warning";
    case "medium":
      return "info";
    default:
      return "neutral";
  }
}

interface FormState {
  name: string;
  source_type: AlertSourceType;
  severity_filter: string[];
  node_ids: string[];
  default_priority: AlertPriority;
  auto_create_issue: boolean;
  default_state_id: string;
  default_assignee_id: string;
  cooldown_sec: number;
  is_enabled: boolean;
}

const DEFAULT_FORM: FormState = {
  name: "",
  source_type: "node_alert",
  severity_filter: [],
  node_ids: [],
  default_priority: "high",
  auto_create_issue: false,
  default_state_id: "",
  default_assignee_id: "",
  cooldown_sec: 300,
  is_enabled: true,
};

function routeToForm(r: AlertRoute): FormState {
  return {
    name: r.name,
    source_type: r.source_type,
    severity_filter: [...r.severity_filter],
    node_ids: [...r.node_ids],
    default_priority: r.default_priority,
    auto_create_issue: r.auto_create_issue,
    default_state_id: r.default_state_id ?? "",
    default_assignee_id: r.default_assignee_id ?? "",
    cooldown_sec: r.cooldown_sec,
    is_enabled: r.is_enabled,
  };
}

export interface AlertRoutesPanelProps {
  wsId: string;
  projId: string;
  canWrite?: boolean;
  states?: StateOption[];
  members?: MemberOption[];
  nodes?: NodeOption[];
  className?: string;
}

export function AlertRoutesPanel({
  wsId,
  projId,
  canWrite = true,
  states = [],
  members = [],
  nodes = [],
  className,
}: AlertRoutesPanelProps) {
  const t = useAlertRoutesT();
  const { t: tCommon } = useTranslation("common");
  const idPrefix = useId();
  const queryClient = useQueryClient();

  const [modalOpen, setModalOpen] = useState(false);
  const [editing, setEditing] = useState<AlertRoute | null>(null);
  const [form, setForm] = useState<FormState>(DEFAULT_FORM);
  const [formError, setFormError] = useState<string | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<AlertRoute | null>(null);
  const [deleteError, setDeleteError] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const queryKey = alertRouteKeys.list(wsId, projId);

  const routesQuery = useQuery({
    queryKey,
    queryFn: () => fetchAlertRoutes(wsId, projId),
    enabled: Boolean(wsId && projId),
  });

  const saveMutation = useMutation({
    mutationFn: () => {
      const payload = {
        name: form.name.trim(),
        source_type: form.source_type,
        severity_filter: form.severity_filter,
        node_ids: form.node_ids,
        default_priority: form.default_priority,
        auto_create_issue: form.auto_create_issue,
        default_state_id: form.default_state_id || null,
        default_assignee_id: form.default_assignee_id || null,
        cooldown_sec: Math.max(0, Math.min(86400, Number(form.cooldown_sec) || 0)),
        is_enabled: form.is_enabled,
      };
      return editing
        ? updateAlertRoute(wsId, projId, editing.id, payload)
        : createAlertRoute(wsId, projId, payload);
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey });
      setModalOpen(false);
      setEditing(null);
      setFormError(null);
    },
    onError: (err) => {
      setFormError(err instanceof Error ? err.message : t("saveError"));
    },
  });

  const toggleMutation = useMutation({
    mutationFn: (rt: AlertRoute) =>
      updateAlertRoute(wsId, projId, rt.id, { is_enabled: !rt.is_enabled }),
    onSuccess: (updated) => {
      setActionError(null);
      queryClient.setQueryData<AlertRoute[]>(queryKey, (prev) =>
        prev ? prev.map((item) => (item.id === updated.id ? updated : item)) : [updated]
      );
    },
    onError: (err) => {
      setActionError(err instanceof Error ? err.message : t("saveError"));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: (routeId: string) => deleteAlertRoute(wsId, projId, routeId),
    onSuccess: (_res, routeId) => {
      setDeleteTarget(null);
      setDeleteError(null);
      setActionError(null);
      queryClient.setQueryData<AlertRoute[]>(queryKey, (prev) =>
        prev ? prev.filter((item) => item.id !== routeId) : []
      );
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : t("saveError");
      setDeleteError(msg);
    },
  });

  const openCreate = () => {
    setEditing(null);
    setForm(DEFAULT_FORM);
    setFormError(null);
    setActionError(null);
    setModalOpen(true);
  };

  const openEdit = (rt: AlertRoute) => {
    setEditing(rt);
    setForm(routeToForm(rt));
    setFormError(null);
    setActionError(null);
    setModalOpen(true);
  };

  const toggleSeverity = (sev: string) => {
    setForm((prev) => ({
      ...prev,
      severity_filter: prev.severity_filter.includes(sev)
        ? prev.severity_filter.filter((s) => s !== sev)
        : [...prev.severity_filter, sev],
    }));
  };

  const toggleNode = (nodeId: string) => {
    setForm((prev) => ({
      ...prev,
      node_ids: prev.node_ids.includes(nodeId)
        ? prev.node_ids.filter((id) => id !== nodeId)
        : [...prev.node_ids, nodeId],
    }));
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!form.name.trim()) {
      setFormError(t("nameRequired"));
      return;
    }
    setFormError(null);
    saveMutation.mutate();
  };

  const routes = routesQuery.data ?? [];

  return (
    <section className={cn("flex flex-col gap-3", className)}>
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-2 text-14 font-semibold text-primary">
          <BellRing className="h-4 w-4 text-icon-secondary" />
          <span>{t("title")}</span>
        </div>
        {canWrite && routes.length > 0 && (
          <Button variant="primary" size="sm" onClick={openCreate}>
            <Plus className="h-3.5 w-3.5" />
            {t("create")}
          </Button>
        )}
      </div>

      {actionError && (
        <p className="text-12 text-danger-primary">{actionError}</p>
      )}

      {routesQuery.isLoading ? (
        <div className="flex flex-col gap-2">
          <SkeletonRow />
          <SkeletonRow />
        </div>
      ) : routesQuery.isError ? (
        <p className="text-13 text-danger-primary">{t("loadError")}</p>
      ) : routes.length === 0 ? (
        <EmptyState
          icon={<BellRing className="h-5 w-5" />}
          title={t("empty")}
          action={
            canWrite ? (
              <Button variant="primary" size="sm" onClick={openCreate}>
                <Plus className="h-3.5 w-3.5" />
                {t("create")}
              </Button>
            ) : undefined
          }
        />
      ) : (
        <ul className="flex flex-col gap-2">
          {routes.map((rt) => (
            <li
              key={rt.id}
              className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-subtle bg-surface-1 px-3 py-2.5"
            >
              <div className="flex min-w-0 flex-1 flex-col gap-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span
                    className={cn(
                      "text-13 font-medium",
                      rt.is_enabled ? "text-primary" : "text-tertiary"
                    )}
                  >
                    {rt.name}
                  </span>
                  <Badge variant="info" size="sm">
                    {t(`sources.${rt.source_type}`)}
                  </Badge>
                  <Badge variant={priorityVariant(rt.default_priority)} size="sm">
                    {t(`priorities.${rt.default_priority}`)}
                  </Badge>
                  <Badge variant={rt.auto_create_issue ? "accent" : "neutral"} size="sm">
                    {rt.auto_create_issue ? t("modeIssue") : t("modeIntake")}
                  </Badge>
                  {rt.cooldown_sec > 0 && (
                    <span className="text-11 text-tertiary font-mono">
                      {t("cooldownSuffix", { sec: rt.cooldown_sec })}
                    </span>
                  )}
                </div>
                {rt.severity_filter.length > 0 && (
                  <div className="flex flex-wrap items-center gap-1">
                    {rt.severity_filter.map((sev) => (
                      <Badge key={sev} variant="neutral" size="sm">
                        {isKnownSeverity(sev) ? t(`severities.${sev}`) : sev}
                      </Badge>
                    ))}
                  </div>
                )}
              </div>

              {canWrite && (
                <div className="flex items-center gap-1.5 shrink-0">
                  <Button
                    variant={rt.is_enabled ? "secondary" : "outline"}
                    size="xs"
                    disabled={toggleMutation.isPending}
                    onClick={() => toggleMutation.mutate(rt)}
                  >
                    {rt.is_enabled ? t("enabled") : t("disabled")}
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    aria-label={t("edit")}
                    onClick={() => openEdit(rt)}
                  >
                    <Pencil className="h-3.5 w-3.5" />
                  </Button>
                  <Button
                    variant="ghost"
                    size="icon"
                    aria-label={t("delete")}
                    disabled={deleteMutation.isPending}
                    onClick={() => {
                      setDeleteError(null);
                      setDeleteTarget(rt);
                    }}
                    className="text-icon-tertiary hover:text-danger-primary"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </Button>
                </div>
              )}
            </li>
          ))}
        </ul>
      )}

      <Modal
        open={modalOpen}
        onClose={() => setModalOpen(false)}
        title={editing ? t("edit") : t("create")}
        size="md"
        footer={
          <>
            <Button variant="ghost" size="sm" onClick={() => setModalOpen(false)}>
              {t("cancel")}
            </Button>
            <Button
              type="submit"
              form="alert-route-form"
              variant="primary"
              size="sm"
              loading={saveMutation.isPending}
            >
              {t("save")}
            </Button>
          </>
        }
      >
        <form id="alert-route-form" onSubmit={handleSubmit} className="flex flex-col gap-3">
          <Input
            id={`${idPrefix}-name`}
            label={t("name")}
            value={form.name}
            onChange={(e) => setForm((p) => ({ ...p, name: e.target.value }))}
            placeholder={t("namePlaceholder")}
            required
          />

          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <label
              htmlFor={`${idPrefix}-source-type`}
              className="flex flex-col gap-1.5 text-12 font-medium text-secondary"
            >
              {t("sourceType")}
              <select
                id={`${idPrefix}-source-type`}
                aria-label={t("sourceType")}
                value={form.source_type}
                onChange={(e) =>
                  setForm((p) => ({ ...p, source_type: e.target.value as AlertSourceType }))
                }
                className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
              >
                {SOURCE_TYPES.map((st) => (
                  <option key={st} value={st}>
                    {t(`sources.${st}`)}
                  </option>
                ))}
              </select>
            </label>

            <label
              htmlFor={`${idPrefix}-priority`}
              className="flex flex-col gap-1.5 text-12 font-medium text-secondary"
            >
              {t("priority")}
              <select
                id={`${idPrefix}-priority`}
                aria-label={t("priority")}
                value={form.default_priority}
                onChange={(e) =>
                  setForm((p) => ({ ...p, default_priority: e.target.value as AlertPriority }))
                }
                className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
              >
                {PRIORITIES.map((pr) => (
                  <option key={pr} value={pr}>
                    {t(`priorities.${pr}`)}
                  </option>
                ))}
              </select>
            </label>

            <Input
              id={`${idPrefix}-cooldown`}
              label={t("cooldown")}
              type="number"
              min={0}
              max={86400}
              value={form.cooldown_sec}
              onChange={(e) =>
                setForm((p) => ({ ...p, cooldown_sec: Number(e.target.value) }))
              }
            />
          </div>

          <div className="flex flex-col gap-1.5">
            <span className="text-12 font-medium text-secondary">{t("severityFilter")}</span>
            <div className="flex flex-wrap items-center gap-1.5">
              {SEVERITIES.map((sev) => {
                const active = form.severity_filter.includes(sev);
                return (
                  <button
                    key={sev}
                    type="button"
                    aria-pressed={active}
                    onClick={() => toggleSeverity(sev)}
                    className={cn(
                      "rounded-full border px-2.5 py-1 text-12 transition-colors",
                      active
                        ? "border-accent-strong bg-accent-subtle text-accent-primary font-medium"
                        : "border-subtle bg-layer-1 text-secondary hover:bg-layer-2"
                    )}
                  >
                    {t(`severities.${sev}`)}
                  </button>
                );
              })}
              {form.severity_filter.length === 0 && (
                <span className="text-11 text-tertiary">{t("severityAll")}</span>
              )}
            </div>
          </div>

          {(states.length > 0 || members.length > 0) && (
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              {states.length > 0 && (
                <label
                  htmlFor={`${idPrefix}-default-state`}
                  className="flex flex-col gap-1.5 text-12 font-medium text-secondary"
                >
                  {t("defaultState")}
                  <select
                    id={`${idPrefix}-default-state`}
                    aria-label={t("defaultState")}
                    value={form.default_state_id}
                    onChange={(e) =>
                      setForm((p) => ({ ...p, default_state_id: e.target.value }))
                    }
                    className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
                  >
                    <option value="">{t("noneOption")}</option>
                    {states.map((s) => (
                      <option key={s.id} value={s.id}>
                        {s.name}
                      </option>
                    ))}
                  </select>
                </label>
              )}

              {members.length > 0 && (
                <label
                  htmlFor={`${idPrefix}-default-assignee`}
                  className="flex flex-col gap-1.5 text-12 font-medium text-secondary"
                >
                  {t("defaultAssignee")}
                  <select
                    id={`${idPrefix}-default-assignee`}
                    aria-label={t("defaultAssignee")}
                    value={form.default_assignee_id}
                    onChange={(e) =>
                      setForm((p) => ({ ...p, default_assignee_id: e.target.value }))
                    }
                    className="h-8 rounded-md border border-subtle bg-surface-1 px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
                  >
                    <option value="">{t("noneOption")}</option>
                    {members.map((m) => (
                      <option key={m.id} value={m.id}>
                        {m.name}
                      </option>
                    ))}
                  </select>
                </label>
              )}
            </div>
          )}

          {nodes.length > 0 && (
            <div className="flex flex-col gap-1.5">
              <div className="flex items-center justify-between text-12 font-medium text-secondary">
                <span>{t("nodes")}</span>
                {form.node_ids.length === 0 && (
                  <span className="text-11 font-normal text-tertiary">{t("nodesAll")}</span>
                )}
              </div>
              <div className="flex max-h-32 flex-wrap gap-1.5 overflow-y-auto rounded-md border border-subtle bg-layer-1 p-2">
                {nodes.map((n) => {
                  const checked = form.node_ids.includes(n.id);
                  return (
                    <label
                      key={n.id}
                      className={cn(
                        "inline-flex cursor-pointer items-center gap-1.5 rounded-md border px-2 py-1 text-12",
                        checked
                          ? "border-accent-strong bg-accent-subtle text-accent-primary"
                          : "border-subtle bg-surface-1 text-secondary"
                      )}
                    >
                      <input
                        type="checkbox"
                        checked={checked}
                        onChange={() => toggleNode(n.id)}
                        className="h-3.5 w-3.5"
                      />
                      <span>{n.name}</span>
                    </label>
                  );
                })}
              </div>
            </div>
          )}

          <div className="flex flex-wrap items-center gap-4 pt-1">
            <label className="inline-flex cursor-pointer items-center gap-2 text-13 text-primary">
              <input
                type="checkbox"
                checked={form.auto_create_issue}
                onChange={(e) =>
                  setForm((p) => ({ ...p, auto_create_issue: e.target.checked }))
                }
                className="h-4 w-4"
              />
              <span>{t("autoCreateIssue")}</span>
            </label>
            <label className="inline-flex cursor-pointer items-center gap-2 text-13 text-primary">
              <input
                type="checkbox"
                checked={form.is_enabled}
                onChange={(e) => setForm((p) => ({ ...p, is_enabled: e.target.checked }))}
                className="h-4 w-4"
              />
              <span>{t("enabled")}</span>
            </label>
          </div>

          {formError && <p className="text-12 text-danger-primary">{formError}</p>}
        </form>
      </Modal>

      <ConfirmDeleteModal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        onConfirm={() => {
          if (deleteTarget) deleteMutation.mutate(deleteTarget.id);
        }}
        title={t("delete")}
        resourceType={tCommon("confirmDeleteModal.resourceTypes.alertRoute")}
        resourceName={deleteTarget?.name}
        description={deleteTarget?.name ?? ""}
        expectedValue={deleteTarget?.name}
        confirmText={t("delete")}
        loading={deleteMutation.isPending}
        error={deleteError ?? undefined}
      />
    </section>
  );
}
