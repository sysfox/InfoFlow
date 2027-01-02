import { useState } from "react";
import { useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Play, Plus, ScrollText, Trash2, Zap } from "lucide-react";
import {
  Badge,
  Button,
  Drawer,
  EmptyState,
  Input,
  Modal,
  Select,
  SkeletonRow,
} from "../../components/ui";
import { api } from "../../api/client";
import { formatRelativeTime } from "../../i18n/format";
import {
  automationKeys,
  createAutomation,
  deleteAutomation,
  fetchAutomationLogs,
  fetchAutomations,
  testAutomation,
  toggleAutomation,
  useAutomationsT,
} from "./api";
import type {
  AutomationActionType,
  AutomationConditionOp,
  AutomationRule,
  AutomationTestResult,
  AutomationTrigger,
} from "./types";

const TRIGGERS: AutomationTrigger[] = [
  "issue.created",
  "issue.updated",
  "issue.state_changed",
  "issue.assigned",
  "issue.commented",
  "intake.created",
  "cycle.completed",
  "schedule",
];

const ACTION_TYPES: AutomationActionType[] = [
  "assign",
  "set_state",
  "set_priority",
  "add_label",
  "notify",
  "webhook",
];

const CONDITION_FIELDS = ["priority", "state_id", "assignee_id", "label_id", "title"] as const;
const PRIORITY_VALUES = ["urgent", "high", "medium", "low", "none"] as const;

const DEFAULT_PARAM_KEY: Record<AutomationActionType, string> = {
  assign: "assignee_id",
  set_state: "state_id",
  set_priority: "priority",
  add_label: "label_id",
  notify: "message",
  webhook: "url",
};

interface DraftCondition {
  field: string;
  op: AutomationConditionOp;
  value: string;
}

interface DraftAction {
  type: AutomationActionType;
  paramKey: string;
  paramValue: string;
}

export function AutomationsPage() {
  const { wsId } = useParams<{ wsId: string }>();
  const t = useAutomationsT();
  const { t: tCommon } = useTranslation("common");
  const queryClient = useQueryClient();

  const [createOpen, setCreateOpen] = useState(false);
  const [logsRule, setLogsRule] = useState<AutomationRule | null>(null);
  const [testResult, setTestResult] = useState<AutomationTestResult | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [trigger, setTrigger] = useState<AutomationTrigger>("issue.created");
  const [conditions, setConditions] = useState<DraftCondition[]>([]);
  const [actions, setActions] = useState<DraftAction[]>([
    { type: "set_priority", paramKey: "priority", paramValue: "high" },
  ]);

  const workspaceQuery = useQuery({
    queryKey: ["workspace", wsId],
    queryFn: () => api.getData<{ role?: string }>(`/api/v1/workspaces/${encodeURIComponent(wsId!)}`),
    enabled: Boolean(wsId),
    staleTime: 60_000,
  });
  const isGuest = workspaceQuery.data?.role === "guest";

  const rulesQuery = useQuery({
    queryKey: automationKeys.list(wsId ?? ""),
    queryFn: () => fetchAutomations(wsId!),
    enabled: Boolean(wsId) && !isGuest,
  });

  const logsQuery = useQuery({
    queryKey: automationKeys.logs(wsId ?? "", logsRule?.id ?? ""),
    queryFn: () => fetchAutomationLogs(wsId!, logsRule!.id),
    enabled: Boolean(wsId && logsRule),
  });

  const invalidate = () => {
    if (wsId) void queryClient.invalidateQueries({ queryKey: automationKeys.all(wsId) });
  };

  if (isGuest) {
    return (
      <div className="p-5 lg:p-6 max-w-7xl mx-auto">
        <EmptyState
          icon={<Zap className="h-5 w-5" />}
          title={tCommon("guestRestricted")}
        />
      </div>
    );
  }

  const createMut = useMutation({
    mutationFn: () =>
      createAutomation(wsId!, {
        name: name.trim(),
        description: description.trim(),
        trigger_event: trigger,
        conditions: conditions
          .filter((c) => c.field.trim())
          .map((c) => ({
            field: c.field.trim(),
            op: c.op,
            value:
              c.op === "in"
                ? c.value
                    .split(",")
                    .map((s) => s.trim())
                    .filter(Boolean)
                : c.value.trim(),
          })),
        actions: actions.map((a) => ({
          type: a.type,
          params: a.paramKey.trim() ? { [a.paramKey.trim()]: a.paramValue.trim() } : {},
        })),
      }),
    onSuccess: () => {
      setErrorMsg(null);
      setCreateOpen(false);
      setName("");
      setDescription("");
      setConditions([]);
      setActions([{ type: "set_priority", paramKey: "priority", paramValue: "high" }]);
      invalidate();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const toggleMut = useMutation({
    mutationFn: (rule: AutomationRule) => toggleAutomation(wsId!, rule.id, !rule.is_enabled),
    onSuccess: () => invalidate(),
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteMut = useMutation({
    mutationFn: (id: string) => deleteAutomation(wsId!, id),
    onSuccess: () => invalidate(),
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const testMut = useMutation({
    mutationFn: (rule: AutomationRule) => testAutomation(wsId!, rule.id, {}),
    onSuccess: (res) => setTestResult(res),
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  if (!wsId) return null;

  const rules = rulesQuery.data ?? [];
  const logs = logsQuery.data?.data ?? [];

  return (
    <div className="mx-auto flex h-full w-full max-w-5xl flex-col gap-4 p-4 sm:p-6">
      <div className="flex items-center justify-between gap-3">
        <div className="flex items-center gap-2">
          <Zap className="h-5 w-5 text-icon-secondary" />
          <h1 className="text-18 font-semibold text-primary">{t("title")}</h1>
        </div>
        <Button size="sm" onClick={() => setCreateOpen(true)}>
          <Plus className="h-3.5 w-3.5" />
          <span>{t("newRule")}</span>
        </Button>
      </div>

      {errorMsg && (
        <div className="rounded-md border border-danger-primary/30 bg-danger-subtle px-3 py-1.5 text-12 text-danger-primary">
          {errorMsg}
        </div>
      )}

      {rulesQuery.isLoading ? (
        <div className="space-y-2">
          <SkeletonRow />
          <SkeletonRow />
        </div>
      ) : rulesQuery.isError ? (
        <EmptyState
          icon={<Zap className="h-6 w-6" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void rulesQuery.refetch()}>
              {tCommon("actions.retry")}
            </Button>
          }
        />
      ) : rules.length === 0 ? (
        <EmptyState icon={<Zap className="h-6 w-6" />} title={t("empty")} />
      ) : (
        <div className="divide-y divide-subtle rounded-lg border border-subtle bg-surface-1">
          {rules.map((rule) => (
            <div
              key={rule.id}
              className="flex flex-wrap items-center justify-between gap-3 px-4 py-3"
            >
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-14 font-medium text-primary">{rule.name}</span>
                  <Badge variant="accent" size="sm">
                    {t(`triggers.${rule.trigger_event}`)}
                  </Badge>
                  <Badge variant={rule.is_enabled ? "success" : "neutral"} size="sm">
                    {rule.is_enabled ? t("enabled") : t("disabled")}
                  </Badge>
                </div>
                <div className="mt-1 flex items-center gap-3 text-11 text-tertiary">
                  <span>{t("runsCount", { count: rule.run_count })}</span>
                  {rule.last_run_at && <span>{formatRelativeTime(rule.last_run_at)}</span>}
                </div>
              </div>
              <div className="flex items-center gap-1.5">
                <Button size="sm" variant="ghost" onClick={() => testMut.mutate(rule)}>
                  <Play className="h-3.5 w-3.5" />
                  <span>{t("testRun")}</span>
                </Button>
                <Button size="sm" variant="ghost" onClick={() => setLogsRule(rule)}>
                  <ScrollText className="h-3.5 w-3.5" />
                  <span>{t("logs")}</span>
                </Button>
                <Button size="sm" variant="secondary" onClick={() => toggleMut.mutate(rule)}>
                  {rule.is_enabled ? t("disable") : t("enable")}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  aria-label={t("delete")}
                  onClick={() => deleteMut.mutate(rule.id)}
                >
                  <Trash2 className="h-3.5 w-3.5 text-danger-primary" />
                </Button>
              </div>
            </div>
          ))}
        </div>
      )}

      <Modal open={createOpen} onClose={() => setCreateOpen(false)} title={t("createRule")}>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!name.trim() || actions.length === 0) return;
            createMut.mutate();
          }}
          className="space-y-3"
        >
          <div className="space-y-1">
            <label htmlFor="automation-name" className="text-12 font-medium text-secondary">
              {t("nameLabel")}
            </label>
            <Input
              id="automation-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={t("namePlaceholder")}
              required
            />
          </div>
          <div className="space-y-1">
            <label htmlFor="automation-description" className="text-12 font-medium text-secondary">
              {t("descriptionLabel")}
            </label>
            <Input
              id="automation-description"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <label htmlFor="automation-trigger" className="text-12 font-medium text-secondary">
              {t("triggerLabel")}
            </label>
            <Select
              id="automation-trigger"
              value={trigger}
              onChange={(e) => setTrigger(e.target.value as AutomationTrigger)}
              className="h-8 w-full bg-canvas text-13"
            >
              {TRIGGERS.map((tr) => (
                <option key={tr} value={tr}>
                  {t(`triggers.${tr}`)}
                </option>
              ))}
            </Select>
          </div>

          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <label className="text-12 font-medium text-secondary">{t("conditionsLabel")}</label>
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={() =>
                  setConditions((prev) => [...prev, { field: "priority", op: "eq", value: "" }])
                }
              >
                <Plus className="h-3 w-3" />
                <span>{t("addCondition")}</span>
              </Button>
            </div>
            {conditions.map((c, idx) => (
              <div key={idx} className="flex items-center gap-1.5">
                <Select
                  value={c.field}
                  aria-label={t("fieldPlaceholder")}
                  onChange={(e) =>
                    setConditions((prev) =>
                      prev.map((row, i) =>
                        i === idx
                          ? { ...row, field: e.target.value, value: e.target.value === "priority" && row.op !== "in" ? "high" : row.value }
                          : row
                      )
                    )
                  }
                  className="h-8 w-32 shrink-0 bg-canvas"
                >
                  {CONDITION_FIELDS.map((f) => (
                    <option key={f} value={f}>
                      {f}
                    </option>
                  ))}
                  {!(CONDITION_FIELDS as readonly string[]).includes(c.field) && c.field && (
                    <option value={c.field}>{c.field}</option>
                  )}
                </Select>
                <Select
                  value={c.op}
                  aria-label={t("conditionOpLabel")}
                  onChange={(e) =>
                    setConditions((prev) =>
                      prev.map((row, i) =>
                        i === idx ? { ...row, op: e.target.value as AutomationConditionOp } : row
                      )
                    )
                  }
                  className="h-8 shrink-0 bg-canvas"
                >
                  <option value="eq">{t("conditionOps.eq")}</option>
                  <option value="neq">{t("conditionOps.neq")}</option>
                  <option value="in">{t("conditionOps.in")}</option>
                </Select>
                {c.field === "priority" && c.op !== "in" ? (
                  <Select
                    value={c.value || "high"}
                    aria-label={t("valuePlaceholder")}
                    onChange={(e) =>
                      setConditions((prev) =>
                        prev.map((row, i) => (i === idx ? { ...row, value: e.target.value } : row))
                      )
                    }
                    className="h-8 flex-1 bg-canvas"
                  >
                    {PRIORITY_VALUES.map((p) => (
                      <option key={p} value={p}>
                        {tCommon(`priorities.${p}`, { defaultValue: p })}
                      </option>
                    ))}
                  </Select>
                ) : (
                  <Input
                    value={c.value}
                    aria-label={t("valuePlaceholder")}
                    onChange={(e) =>
                      setConditions((prev) =>
                        prev.map((row, i) => (i === idx ? { ...row, value: e.target.value } : row))
                      )
                    }
                    placeholder={t("valuePlaceholder")}
                    className="flex-1"
                  />
                )}
                <button
                  type="button"
                  aria-label={t("delete")}
                  onClick={() => setConditions((prev) => prev.filter((_, i) => i !== idx))}
                  className="rounded p-1 text-tertiary hover:text-danger-primary"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            ))}
          </div>

          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <label className="text-12 font-medium text-secondary">{t("actionsLabel")}</label>
              <Button
                type="button"
                size="sm"
                variant="ghost"
                onClick={() =>
                  setActions((prev) => [
                    ...prev,
                    { type: "notify", paramKey: "message", paramValue: "" },
                  ])
                }
              >
                <Plus className="h-3 w-3" />
                <span>{t("addAction")}</span>
              </Button>
            </div>
            {actions.map((a, idx) => (
              <div key={idx} className="flex items-center gap-1.5">
                <Select
                  value={a.type}
                  aria-label={t("actionTypeLabel")}
                  onChange={(e) => {
                    const nextType = e.target.value as AutomationActionType;
                    setActions((prev) =>
                      prev.map((row, i) =>
                        i === idx
                          ? {
                              type: nextType,
                              paramKey: DEFAULT_PARAM_KEY[nextType],
                              paramValue: nextType === "set_priority" ? "high" : "",
                            }
                          : row
                      )
                    );
                  }}
                  className="h-8 shrink-0 bg-canvas"
                >
                  {ACTION_TYPES.map((at) => (
                    <option key={at} value={at}>
                      {t(`actionTypes.${at}`)}
                    </option>
                  ))}
                </Select>
                {a.type === "set_priority" ? (
                  <Select
                    value={a.paramValue || "high"}
                    aria-label={t("paramValuePlaceholder")}
                    onChange={(e) =>
                      setActions((prev) =>
                        prev.map((row, i) =>
                          i === idx ? { ...row, paramKey: "priority", paramValue: e.target.value } : row
                        )
                      )
                    }
                    className="h-8 flex-1 bg-canvas"
                  >
                    {PRIORITY_VALUES.map((p) => (
                      <option key={p} value={p}>
                        {tCommon(`priorities.${p}`, { defaultValue: p })}
                      </option>
                    ))}
                  </Select>
                ) : (
                  <>
                    <Input
                      value={a.paramKey}
                      aria-label={t("paramKeyPlaceholder")}
                      onChange={(e) =>
                        setActions((prev) =>
                          prev.map((row, i) => (i === idx ? { ...row, paramKey: e.target.value } : row))
                        )
                      }
                      placeholder={t("paramKeyPlaceholder")}
                      className="w-28"
                    />
                    <Input
                      value={a.paramValue}
                      aria-label={t("paramValuePlaceholder")}
                      onChange={(e) =>
                        setActions((prev) =>
                          prev.map((row, i) =>
                            i === idx ? { ...row, paramValue: e.target.value } : row
                          )
                        )
                      }
                      placeholder={t("paramValuePlaceholder")}
                      className="flex-1"
                    />
                  </>
                )}
                <button
                  type="button"
                  aria-label={t("delete")}
                  onClick={() => setActions((prev) => prev.filter((_, i) => i !== idx))}
                  className="rounded p-1 text-tertiary hover:text-danger-primary"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            ))}
          </div>

          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="ghost" onClick={() => setCreateOpen(false)}>
              {t("cancel")}
            </Button>
            <Button type="submit" disabled={!name.trim() || actions.length === 0} loading={createMut.isPending}>
              {t("createRule")}
            </Button>
          </div>
        </form>
      </Modal>

      <Modal open={Boolean(testResult)} onClose={() => setTestResult(null)} title={t("testResult")}>
        {testResult && (
          <div className="space-y-3 text-13">
            <Badge variant={testResult.matched ? "success" : "neutral"}>
              {testResult.matched ? t("matched") : t("notMatched")}
            </Badge>
            <pre className="max-h-64 overflow-auto rounded-md bg-layer-1 p-2.5 text-11 text-secondary">
              {JSON.stringify(testResult, null, 2)}
            </pre>
            <div className="flex justify-end">
              <Button size="sm" onClick={() => setTestResult(null)}>
                {t("close")}
              </Button>
            </div>
          </div>
        )}
      </Modal>

      <Drawer
        open={Boolean(logsRule)}
        onClose={() => setLogsRule(null)}
        title={logsRule ? `${logsRule.name} — ${t("logs")}` : t("logs")}
        size="lg"
      >
        <div className="space-y-2 p-4">
          {logsQuery.isLoading ? (
            <SkeletonRow />
          ) : logsQuery.isError ? (
            <EmptyState
              icon={<ScrollText className="h-5 w-5" />}
              title={t("errors.loadFailed")}
              action={
                <Button variant="secondary" size="sm" onClick={() => void logsQuery.refetch()}>
                  {tCommon("actions.retry")}
                </Button>
              }
            />
          ) : logs.length === 0 ? (
            <EmptyState icon={<ScrollText className="h-5 w-5" />} title={t("noLogs")} />
          ) : (
            logs.map((log) => (
              <div key={log.id} className="rounded-md border border-subtle bg-surface-1 p-2.5">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <Badge
                      variant={
                        log.status === "succeeded"
                          ? "success"
                          : log.status === "failed"
                            ? "danger"
                            : "neutral"
                      }
                      size="sm"
                    >
                      {t(`logStatuses.${log.status}`)}
                    </Badge>
                    <span className="text-11 text-tertiary">{log.duration_ms}ms</span>
                  </div>
                  <span className="text-11 text-tertiary">
                    {formatRelativeTime(log.executed_at)}
                  </span>
                </div>
                {log.summary && <p className="mt-1 text-12 text-secondary">{log.summary}</p>}
                {log.error_message && (
                  <p className="mt-1 text-12 text-danger-primary">{log.error_message}</p>
                )}
              </div>
            ))
          )}
        </div>
      </Drawer>
    </div>
  );
}
