import { useState, type FormEvent } from "react";
import { useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Check,
  Clock,
  Copy,
  CopyPlus,
  FileText,
  Inbox,
  Plus,
  RotateCcw,
  Trash2,
  X,
} from "lucide-react";
import { api } from "../../api/client";
import { formatRelativeTime } from "../../i18n/format";
import {
  Badge,
  Button,
  EmptyState,
  Input,
  Modal,
  Select,
  SkeletonRow,
  cn,
} from "../../components/ui";
import { PriorityIcon } from "../issues/issueMeta";
import {
  acceptIntakeItem,
  buildPublicFormUrl,
  createIntakeForm,
  createIntakeItem,
  declineIntakeItem,
  deleteIntakeForm,
  deleteIntakeItem,
  duplicateIntakeItem,
  fetchIntakeForms,
  fetchIntakeItems,
  intakeKeys,
  reopenIntakeItem,
  snoozeIntakeItem,
  updateIntakeForm,
  useIntakeT,
} from "./api";
import type { IntakeForm, IntakeItem, IntakePriority, IntakeStatus } from "./types";

const STATUS_TABS: IntakeStatus[] = ["pending", "snoozed", "accepted", "declined", "duplicate"];
const PRIORITIES: IntakePriority[] = ["urgent", "high", "medium", "low", "none"];

const STATUS_BADGE: Record<IntakeStatus, "warning" | "success" | "danger" | "neutral" | "info"> = {
  pending: "warning",
  accepted: "success",
  declined: "danger",
  duplicate: "neutral",
  snoozed: "info",
};

export function IntakePage() {
  const { wsId, projId } = useParams<{ wsId: string; projId: string }>();
  const queryClient = useQueryClient();
  const t = useIntakeT();
  const { t: tCommon } = useTranslation("common");

  const [status, setStatus] = useState<IntakeStatus>("pending");
  const [createOpen, setCreateOpen] = useState(false);
  const [formsOpen, setFormsOpen] = useState(false);
  const [dupTarget, setDupTarget] = useState<IntakeItem | null>(null);
  const [dupIssueId, setDupIssueId] = useState("");
  const [snoozeTarget, setSnoozeTarget] = useState<IntakeItem | null>(null);
  const [snoozeDate, setSnoozeDate] = useState("");
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [priority, setPriority] = useState<IntakePriority>("medium");

  const [formName, setFormName] = useState("");
  const [formDesc, setFormDesc] = useState("");
  const [formPriority, setFormPriority] = useState<IntakePriority>("medium");
  const [createdTokenUrl, setCreatedTokenUrl] = useState<string | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);

  const projectQuery = useQuery({
    queryKey: ["project", wsId, projId],
    queryFn: () =>
      api.getData<{ access?: { can_write?: boolean } }>(
        `/api/v1/workspaces/${wsId}/projects/${projId}`
      ),
    enabled: Boolean(wsId && projId),
    staleTime: 30_000,
  });
  const canWrite = projectQuery.data?.access?.can_write ?? false;

  const listQuery = useQuery({
    queryKey: intakeKeys.list(wsId ?? "", projId ?? "", status),
    queryFn: () => fetchIntakeItems(wsId!, projId!, status),
    enabled: Boolean(wsId && projId),
  });

  const formsQuery = useQuery({
    queryKey: intakeKeys.forms(wsId ?? "", projId ?? ""),
    queryFn: () => fetchIntakeForms(wsId!, projId!),
    enabled: Boolean(wsId && projId && formsOpen),
  });

  const invalidateItems = () => {
    if (!wsId || !projId) return;
    void queryClient.invalidateQueries({ queryKey: intakeKeys.all(wsId, projId) });
  };

  const createMutation = useMutation({
    mutationFn: () =>
      createIntakeItem(wsId!, projId!, {
        title: title.trim(),
        description: description.trim(),
        priority,
        source: "manual",
      }),
    onSuccess: () => {
      setTitle("");
      setDescription("");
      setPriority("medium");
      setCreateOpen(false);
      setErrorMsg(null);
      setStatus("pending");
      invalidateItems();
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  const actionMutation = useMutation({
    mutationFn: async (
      action:
        | { type: "accept"; id: string }
        | { type: "decline"; id: string }
        | { type: "reopen"; id: string }
        | { type: "delete"; id: string }
        | { type: "duplicate"; id: string; issueId: string }
        | { type: "snooze"; id: string; until: string }
    ) => {
      switch (action.type) {
        case "accept":
          return acceptIntakeItem(wsId!, projId!, action.id);
        case "decline":
          return declineIntakeItem(wsId!, projId!, action.id);
        case "reopen":
          return reopenIntakeItem(wsId!, projId!, action.id);
        case "delete":
          return deleteIntakeItem(wsId!, projId!, action.id);
        case "duplicate":
          return duplicateIntakeItem(wsId!, projId!, action.id, action.issueId);
        case "snooze":
          return snoozeIntakeItem(wsId!, projId!, action.id, action.until);
      }
    },
    onSuccess: () => {
      setErrorMsg(null);
      setDupTarget(null);
      setDupIssueId("");
      setSnoozeTarget(null);
      setSnoozeDate("");
      invalidateItems();
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  const createFormMutation = useMutation({
    mutationFn: () =>
      createIntakeForm(wsId!, projId!, {
        name: formName.trim(),
        description: formDesc.trim(),
        default_priority: formPriority,
        is_enabled: true,
      }),
    onSuccess: (created) => {
      setFormName("");
      setFormDesc("");
      setCreatedTokenUrl(buildPublicFormUrl(created));
      void queryClient.invalidateQueries({ queryKey: intakeKeys.forms(wsId!, projId!) });
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  const toggleFormMutation = useMutation({
    mutationFn: (form: IntakeForm) =>
      updateIntakeForm(wsId!, projId!, form.id, { is_enabled: !form.is_enabled }),
    onSuccess: () => {
      setErrorMsg(null);
      void queryClient.invalidateQueries({ queryKey: intakeKeys.forms(wsId!, projId!) });
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  const deleteFormMutation = useMutation({
    mutationFn: (formId: string) => deleteIntakeForm(wsId!, projId!, formId),
    onSuccess: () => {
      setErrorMsg(null);
      void queryClient.invalidateQueries({ queryKey: intakeKeys.forms(wsId!, projId!) });
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  const handleCopy = async (key: string, text: string) => {
    try {
      await navigator.clipboard.writeText(text);
      setCopiedId(key);
      window.setTimeout(() => setCopiedId((prev) => (prev === key ? null : prev)), 1500);
    } catch {
      // ignore clipboard errors
    }
  };

  const handleCreateSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!title.trim()) {
      setErrorMsg(t("errors.requiredTitle"));
      return;
    }
    createMutation.mutate();
  };

  if (!wsId || !projId) return null;

  const items = listQuery.data ?? [];
  const showEmptyCreateCta =
    !listQuery.isLoading && !listQuery.isError && items.length === 0 && status === "pending";

  return (
    <div className="mx-auto flex h-full w-full max-w-6xl flex-col gap-4 p-4 sm:p-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-2.5">
          <Inbox className="h-5 w-5 text-icon-secondary" />
          <h1 className="text-18 font-semibold text-primary">{t("title")}</h1>
        </div>
        {canWrite && (
          <div className="flex items-center gap-2">
            <Button variant="secondary" size="sm" onClick={() => setFormsOpen(true)}>
              <FileText className="h-3.5 w-3.5" />
              <span>{t("manageForms")}</span>
            </Button>
            {!showEmptyCreateCta && (
              <Button variant="primary" size="sm" onClick={() => setCreateOpen(true)}>
                <Plus className="h-3.5 w-3.5" />
                <span>{t("newIntake")}</span>
              </Button>
            )}
          </div>
        )}
      </div>

      <div className="flex flex-wrap items-center gap-1 border-b border-subtle pb-2.5" role="tablist">
        {STATUS_TABS.map((key) => {
          const active = status === key;
          return (
            <button
              key={key}
              type="button"
              role="tab"
              aria-selected={active}
              onClick={() => setStatus(key)}
              className={cn(
                "rounded-md px-2.5 py-1 text-12 font-medium transition-colors",
                active
                  ? "bg-accent-subtle text-accent-primary"
                  : "text-secondary hover:text-primary hover:bg-layer-transparent-hover"
              )}
            >
              {t(`statuses.${key}`)}
            </button>
          );
        })}
      </div>

      {errorMsg && (
        <div className="rounded-lg border border-danger-subtle bg-danger-subtle px-3 py-2 text-12 text-danger-primary">
          {errorMsg}
        </div>
      )}

      {listQuery.isLoading ? (
        <div className="rounded-xl border border-subtle bg-surface-1 divide-y divide-subtle">
          <SkeletonRow />
          <SkeletonRow />
          <SkeletonRow />
        </div>
      ) : listQuery.isError ? (
        <EmptyState
          icon={<Inbox className="h-5 w-5" />}
          title={t("errors.loadFailed")}
          action={
            <Button variant="secondary" size="sm" onClick={() => void listQuery.refetch()}>
              {tCommon("actions.retry")}
            </Button>
          }
        />
      ) : items.length === 0 ? (
        <EmptyState
          icon={<Inbox className="h-5 w-5" />}
          title={t("empty")}
          action={
            canWrite && status === "pending" ? (
              <Button variant="primary" size="sm" onClick={() => setCreateOpen(true)}>
                <Plus className="h-3.5 w-3.5" />
                <span>{t("newIntake")}</span>
              </Button>
            ) : undefined
          }
        />
      ) : (
        <div className="rounded-xl border border-subtle bg-surface-1 divide-y divide-subtle">
          {items.map((item) => (
            <div
              key={item.id}
              className="flex flex-col gap-2 px-4 py-3 sm:flex-row sm:items-start sm:justify-between"
            >
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
                  <PriorityIcon priority={item.priority} />
                  <span className="text-13 font-medium text-primary">{item.title}</span>
                  <div className="flex shrink-0 flex-wrap items-center gap-2">
                    <Badge variant={STATUS_BADGE[item.status]} size="sm">
                      {t(`statuses.${item.status}`)}
                    </Badge>
                    <Badge variant="neutral" size="sm">
                      {t(`sources.${item.source}`)}
                    </Badge>
                  </div>
                </div>
                {item.description && (
                  <p className="mt-1 text-12 text-secondary line-clamp-2">{item.description}</p>
                )}
                <div className="mt-1.5 flex flex-wrap items-center gap-3 text-11 text-tertiary">
                  {item.reporter_name && <span>{item.reporter_name}</span>}
                  {item.reporter_email && <span>{item.reporter_email}</span>}
                  <span className="tabular-nums">{formatRelativeTime(item.created_at)}</span>
                </div>
              </div>

              <div className="flex shrink-0 flex-wrap items-center gap-1">
                {item.status === "pending" || item.status === "snoozed" ? (
                  <>
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={() => actionMutation.mutate({ type: "accept", id: item.id })}
                    >
                      <Check className="h-3.5 w-3.5 text-success-primary" />
                      <span>{t("actions.accept")}</span>
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => {
                        setDupTarget(item);
                        setDupIssueId("");
                      }}
                    >
                      <CopyPlus className="h-3.5 w-3.5" />
                      <span>{t("actions.duplicate")}</span>
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => {
                        setSnoozeTarget(item);
                        setSnoozeDate("");
                      }}
                    >
                      <Clock className="h-3.5 w-3.5" />
                      <span>{t("actions.snooze")}</span>
                    </Button>
                    <Button
                      variant="ghost"
                      size="sm"
                      onClick={() => actionMutation.mutate({ type: "decline", id: item.id })}
                    >
                      <X className="h-3.5 w-3.5 text-danger-primary" />
                      <span>{t("actions.decline")}</span>
                    </Button>
                  </>
                ) : (
                  <Button
                    variant="secondary"
                    size="sm"
                    onClick={() => actionMutation.mutate({ type: "reopen", id: item.id })}
                  >
                    <RotateCcw className="h-3.5 w-3.5" />
                    <span>{t("actions.reopen")}</span>
                  </Button>
                )}
                <Button
                  variant="ghost"
                  size="icon"
                  aria-label={tCommon("actions.delete")}
                  onClick={() => actionMutation.mutate({ type: "delete", id: item.id })}
                >
                  <Trash2 className="h-3.5 w-3.5 text-danger-primary" />
                </Button>
              </div>
            </div>
          ))}
        </div>
      )}

      <Modal
        open={createOpen}
        onClose={() => setCreateOpen(false)}
        title={t("newIntake")}
        size="md"
      >
        <form onSubmit={handleCreateSubmit} className="flex flex-col gap-3">
          <Input
            id="intake-title"
            label={t("fields.title")}
            placeholder={t("fields.titlePlaceholder")}
            value={title}
            onChange={(e) => setTitle(e.target.value)}
            required
          />
          <div className="flex flex-col gap-1.5">
            <label htmlFor="intake-description" className="text-12 font-medium text-secondary">
              {t("fields.description")}
            </label>
            <textarea
              id="intake-description"
              rows={4}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t("fields.descriptionPlaceholder")}
              className="w-full rounded-md border border-subtle bg-surface-1 px-3 py-2 text-13 text-primary placeholder:text-placeholder outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
            />
          </div>
          <div className="flex flex-col gap-1.5">
            <label htmlFor="intake-priority" className="text-12 font-medium text-secondary">
              {t("fields.priority")}
            </label>
            <Select
              id="intake-priority"
              value={priority}
              onChange={(e) => setPriority(e.target.value as IntakePriority)}
              className="h-8 w-full text-13"
            >
              {PRIORITIES.map((p) => (
                <option key={p} value={p}>
                  {tCommon(`priorities.${p}`)}
                </option>
              ))}
            </Select>
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button variant="ghost" size="sm" onClick={() => setCreateOpen(false)}>
              {tCommon("actions.cancel")}
            </Button>
            <Button type="submit" variant="primary" size="sm" loading={createMutation.isPending}>
              {tCommon("actions.create")}
            </Button>
          </div>
        </form>
      </Modal>

      <Modal
        open={Boolean(dupTarget)}
        onClose={() => setDupTarget(null)}
        title={t("actions.duplicate")}
        size="sm"
      >
        <div className="flex flex-col gap-3">
          <Input
            id="intake-duplicate-id"
            label={t("fields.duplicateIssueId")}
            value={dupIssueId}
            onChange={(e) => setDupIssueId(e.target.value)}
            placeholder={t("fields.duplicateIssueIdPlaceholder")}
          />
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => setDupTarget(null)}>
              {tCommon("actions.cancel")}
            </Button>
            <Button
              variant="primary"
              size="sm"
              disabled={!dupIssueId.trim()}
              loading={actionMutation.isPending}
              onClick={() =>
                dupTarget &&
                actionMutation.mutate({
                  type: "duplicate",
                  id: dupTarget.id,
                  issueId: dupIssueId.trim(),
                })
              }
            >
              {tCommon("actions.confirm")}
            </Button>
          </div>
        </div>
      </Modal>

      <Modal
        open={Boolean(snoozeTarget)}
        onClose={() => setSnoozeTarget(null)}
        title={t("actions.snooze")}
        size="sm"
      >
        <div className="flex flex-col gap-3">
          <Input
            id="intake-snooze-until"
            type="datetime-local"
            label={t("fields.snoozeUntil")}
            value={snoozeDate}
            onChange={(e) => setSnoozeDate(e.target.value)}
          />
          <div className="flex justify-end gap-2">
            <Button variant="ghost" size="sm" onClick={() => setSnoozeTarget(null)}>
              {tCommon("actions.cancel")}
            </Button>
            <Button
              variant="primary"
              size="sm"
              disabled={!snoozeDate}
              loading={actionMutation.isPending}
              onClick={() =>
                snoozeTarget &&
                actionMutation.mutate({
                  type: "snooze",
                  id: snoozeTarget.id,
                  until: new Date(snoozeDate).toISOString(),
                })
              }
            >
              {tCommon("actions.confirm")}
            </Button>
          </div>
        </div>
      </Modal>

      <Modal
        open={formsOpen}
        onClose={() => {
          setFormsOpen(false);
          setCreatedTokenUrl(null);
        }}
        title={t("forms.title")}
        size="lg"
      >
        <div className="flex flex-col gap-4">
          <form
            onSubmit={(e) => {
              e.preventDefault();
              if (!formName.trim()) return;
              createFormMutation.mutate();
            }}
            className="flex flex-col gap-2.5 rounded-lg border border-subtle bg-layer-1 p-3"
          >
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
              <Input
                aria-label={t("forms.name")}
                placeholder={t("forms.namePlaceholder")}
                value={formName}
                onChange={(e) => setFormName(e.target.value)}
                required
              />
              <Input
                aria-label={t("forms.description")}
                placeholder={t("forms.description")}
                value={formDesc}
                onChange={(e) => setFormDesc(e.target.value)}
              />
              <div className="flex items-center gap-2 min-w-0">
                <Select
                  aria-label={t("fields.priority")}
                  value={formPriority}
                  onChange={(e) => setFormPriority(e.target.value as IntakePriority)}
                  className="h-8 flex-1"
                >
                  {PRIORITIES.map((p) => (
                    <option key={p} value={p}>
                      {tCommon(`priorities.${p}`)}
                    </option>
                  ))}
                </Select>
                <Button
                  type="submit"
                  variant="primary"
                  size="sm"
                  className="h-8 shrink-0 whitespace-nowrap"
                  loading={createFormMutation.isPending}
                >
                  {t("forms.create")}
                </Button>
              </div>
            </div>
          </form>

          {createdTokenUrl && (
            <div className="flex items-center justify-between gap-2 rounded-lg border border-accent-subtle bg-accent-subtle/40 px-3 py-2 text-12">
              <span className="truncate font-mono text-primary">{createdTokenUrl}</span>
              <Button
                variant="secondary"
                size="xs"
                onClick={() => void handleCopy("created", createdTokenUrl)}
              >
                <Copy className="h-3 w-3" />
                <span>{copiedId === "created" ? tCommon("actions.copied") : t("actions.copyLink")}</span>
              </Button>
            </div>
          )}

          {formsQuery.isError ? (
            <div role="alert" className="py-4 text-center text-12 text-danger-primary">
              {t("errors.loadFailed")}
            </div>
          ) : (formsQuery.data ?? []).length === 0 ? (
            <div className="py-6 text-center text-12 text-tertiary">{t("forms.empty")}</div>
          ) : (
            <div className="divide-y divide-subtle rounded-lg border border-subtle">
              {(formsQuery.data ?? []).map((form) => {
                const url = buildPublicFormUrl(form);
                return (
                  <div key={form.id} className="flex items-center justify-between gap-3 px-3 py-2.5">
                    <div className="min-w-0">
                      <div className="flex items-center gap-2">
                        <span className="text-13 font-medium text-primary truncate">{form.name}</span>
                        <Badge variant={form.is_enabled ? "success" : "neutral"} size="sm">
                          {form.is_enabled ? t("forms.enabled") : t("forms.disabled")}
                        </Badge>
                      </div>
                      {form.description && (
                        <p className="text-11 text-tertiary truncate">{form.description}</p>
                      )}
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      {url && (
                        <Button
                          variant="ghost"
                          size="xs"
                          onClick={() => void handleCopy(form.id, url)}
                        >
                          <Copy className="h-3 w-3" />
                          <span>
                            {copiedId === form.id ? tCommon("actions.copied") : t("actions.copyLink")}
                          </span>
                        </Button>
                      )}
                      <Button
                        variant="secondary"
                        size="xs"
                        onClick={() => toggleFormMutation.mutate(form)}
                      >
                        {form.is_enabled ? t("forms.disable") : t("forms.enable")}
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        aria-label={tCommon("actions.delete")}
                        onClick={() => deleteFormMutation.mutate(form.id)}
                      >
                        <Trash2 className="h-3.5 w-3.5 text-danger-primary" />
                      </Button>
                    </div>
                  </div>
                );
              })}
            </div>
          )}
        </div>
      </Modal>
    </div>
  );
}
