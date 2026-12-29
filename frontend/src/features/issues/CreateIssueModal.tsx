import { useEffect, useMemo, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { GitBranch, Eye, Pencil } from "lucide-react";
import { ApiError } from "../../api/client";
import { Button, Input, Modal, cn } from "../../components/ui";
import { LabelChip, PRIORITY_OPTIONS, sortStatesByPosition } from "./issueMeta";
import type {
  CreateIssuePayload,
  Cycle,
  IssuePriority,
  Label,
  Module,
  NormalizedMember,
  State,
} from "./types";

export interface CreateIssueModalProps {
  open: boolean;
  onClose: () => void;
  states: State[];
  labels: Label[];
  members: NormalizedMember[];
  cycles: Cycle[];
  modules: Module[];
  defaultStateId?: string | null;
  parentId?: string | null;
  parentIdentifier?: string | null;
  onSubmit: (payload: CreateIssuePayload) => Promise<void>;
}

export function CreateIssueModal({
  open,
  onClose,
  states,
  labels,
  members,
  cycles,
  modules,
  defaultStateId,
  parentId,
  parentIdentifier,
  onSubmit,
}: CreateIssueModalProps) {
  const { t } = useTranslation(["issues", "common"]);
  const sortedStates = useMemo(() => sortStatesByPosition(states), [states]);
  const fallbackStateId = useMemo(
    () => sortedStates.find((s) => s.is_default)?.id ?? sortedStates[0]?.id ?? "",
    [sortedStates]
  );

  const [title, setTitle] = useState("");
  const [description, setDescription] = useState("");
  const [descTab, setDescTab] = useState<"edit" | "preview">("edit");
  const [stateId, setStateId] = useState("");
  const [priority, setPriority] = useState<IssuePriority>("none");
  const [assigneeId, setAssigneeId] = useState("");
  const [selectedLabelIds, setSelectedLabelIds] = useState<string[]>([]);
  const [startDate, setStartDate] = useState("");
  const [dueDate, setDueDate] = useState("");
  const [estimate, setEstimate] = useState("");
  const [cycleId, setCycleId] = useState("");
  const [moduleId, setModuleId] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!open) return;
    setTitle("");
    setDescription("");
    setDescTab("edit");
    setStateId(defaultStateId || fallbackStateId);
    setPriority("none");
    setAssigneeId("");
    setSelectedLabelIds([]);
    setStartDate("");
    setDueDate("");
    setEstimate("");
    setCycleId("");
    setModuleId("");
    setError("");
  }, [open, defaultStateId, fallbackStateId]);

  const toggleLabel = (labelId: string) => {
    setSelectedLabelIds((prev) =>
      prev.includes(labelId) ? prev.filter((id) => id !== labelId) : [...prev, labelId]
    );
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    const trimmed = title.trim();
    if (!trimmed) {
      setError(t("issues:createModal.titleRequired"));
      return;
    }

    let parsedEstimate: number | null = null;
    if (estimate.trim() !== "") {
      const n = Number(estimate);
      if (!Number.isInteger(n) || n < 0) {
        setError(t("issues:createModal.estimateInvalid"));
        return;
      }
      parsedEstimate = n;
    }

    if (startDate && dueDate && dueDate < startDate) {
      setError(t("issues:createModal.dateOrderInvalid"));
      return;
    }

    setError("");
    setSubmitting(true);
    try {
      await onSubmit({
        title: trimmed,
        description: description || "",
        state_id: stateId || null,
        priority,
        assignee_id: assigneeId || null,
        parent_id: parentId || null,
        start_date: startDate || null,
        due_date: dueDate || null,
        estimate: parsedEstimate,
        label_ids: selectedLabelIds,
        cycle_id: cycleId || null,
        module_id: moduleId || null,
      });
      onClose();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : t("issues:createModal.createFailed"));
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <Modal
      open={open}
      onClose={onClose}
      title={parentId ? t("issues:createModal.subIssueTitle") : t("issues:createModal.title")}
      description={
        parentId
          ? t("issues:createModal.subIssueDescription", {
              parent: parentIdentifier || t("issues:createModal.parentFallback"),
            })
          : t("issues:createModal.description")
      }
      size="lg"
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={submitting}>
            {t("issues:createModal.cancel")}
          </Button>
          <Button
            type="submit"
            form="create-issue-form"
            variant="primary"
            loading={submitting}
          >
            {parentId ? t("issues:createModal.submitSubIssue") : t("issues:createModal.submit")}
          </Button>
        </>
      }
    >
      <form id="create-issue-form" onSubmit={handleSubmit} className="space-y-4">
        {parentId && (
          <div className="flex items-center gap-2 rounded-md bg-layer-1 border border-subtle px-3 py-2 text-12 text-secondary">
            <GitBranch className="h-3.5 w-3.5 text-icon-tertiary shrink-0" />
            <span>
              {t("issues:createModal.parentLabel")}{" "}
              <span className="font-mono font-medium text-primary">
                {parentIdentifier || parentId}
              </span>
            </span>
          </div>
        )}

        <Input
          id="create-issue-title"
          label={t("issues:createModal.titleLabel")}
          placeholder={t("issues:createModal.titlePlaceholder")}
          value={title}
          onChange={(e) => setTitle(e.target.value)}
          required
          autoFocus
        />

        {/* Markdown Description */}
        <div className="flex flex-col gap-1.5">
          <div className="flex items-center justify-between">
            <label htmlFor="create-issue-desc" className="text-12 font-medium text-secondary">
              {t("issues:createModal.descriptionLabel")}{" "}
              <span className="text-tertiary font-normal">{t("issues:createModal.markdownHint")}</span>
            </label>
            <div className="inline-flex items-center rounded-md border border-subtle bg-layer-1 p-0.5">
              <button
                type="button"
                onClick={() => setDescTab("edit")}
                className={cn(
                  "inline-flex items-center gap-1 rounded px-2 py-0.5 text-11 font-medium transition-colors",
                  descTab === "edit"
                    ? "bg-surface-1 text-primary shadow-raised-100"
                    : "text-tertiary hover:text-primary"
                )}
              >
                <Pencil className="h-3 w-3" /> {t("issues:createModal.editTab")}
              </button>
              <button
                type="button"
                onClick={() => setDescTab("preview")}
                className={cn(
                  "inline-flex items-center gap-1 rounded px-2 py-0.5 text-11 font-medium transition-colors",
                  descTab === "preview"
                    ? "bg-surface-1 text-primary shadow-raised-100"
                    : "text-tertiary hover:text-primary"
                )}
              >
                <Eye className="h-3 w-3" /> {t("issues:createModal.previewTab")}
              </button>
            </div>
          </div>

          {descTab === "edit" ? (
            <textarea
              id="create-issue-desc"
              rows={5}
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t("issues:createModal.descriptionPlaceholder")}
              className="w-full rounded-md bg-surface-1 border border-subtle px-3 py-2 text-13 text-primary placeholder:text-placeholder outline-none resize-y focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
            />
          ) : (
            <div className="min-h-[116px] rounded-md border border-subtle bg-layer-1 px-3 py-2 overflow-y-auto max-h-[240px]">
              {description.trim() ? (
                <div className="if-prose">
                  <ReactMarkdown remarkPlugins={[remarkGfm]}>{description}</ReactMarkdown>
                </div>
              ) : (
                <p className="text-12 text-tertiary italic">{t("issues:createModal.nothingToPreview")}</p>
              )}
            </div>
          )}
        </div>

        {/* Core Metadata Grid */}
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
          <div className="flex flex-col gap-1.5">
            <label htmlFor="create-issue-state" className="text-12 font-medium text-secondary">
              {t("issues:createModal.stateLabel")}
            </label>
            <select
              id="create-issue-state"
              value={stateId}
              onChange={(e) => setStateId(e.target.value)}
              className="h-8 rounded-md bg-surface-1 border border-subtle px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
            >
              {sortedStates.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name}
                </option>
              ))}
            </select>
          </div>

          <div className="flex flex-col gap-1.5">
            <label htmlFor="create-issue-priority" className="text-12 font-medium text-secondary">
              {t("issues:createModal.priorityLabel")}
            </label>
            <select
              id="create-issue-priority"
              value={priority}
              onChange={(e) => setPriority(e.target.value as IssuePriority)}
              className="h-8 rounded-md bg-surface-1 border border-subtle px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
            >
              {PRIORITY_OPTIONS.map((p) => (
                <option key={p.value} value={p.value}>
                  {t(p.labelKey)}
                </option>
              ))}
            </select>
          </div>

          <div className="flex flex-col gap-1.5">
            <label htmlFor="create-issue-assignee" className="text-12 font-medium text-secondary">
              {t("issues:createModal.assigneeLabel")}
            </label>
            <select
              id="create-issue-assignee"
              value={assigneeId}
              onChange={(e) => setAssigneeId(e.target.value)}
              className="h-8 rounded-md bg-surface-1 border border-subtle px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
            >
              <option value="">{t("issues:createModal.unassigned")}</option>
              {members.map((m) => (
                <option key={m.user_id} value={m.user_id}>
                  {m.name}
                </option>
              ))}
            </select>
          </div>
        </div>

        {/* Dates & Estimate */}
        <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
          <Input
            id="create-issue-start"
            type="date"
            label={t("issues:createModal.startDateLabel")}
            value={startDate}
            onChange={(e) => setStartDate(e.target.value)}
          />
          <Input
            id="create-issue-due"
            type="date"
            label={t("issues:createModal.dueDateLabel")}
            value={dueDate}
            onChange={(e) => setDueDate(e.target.value)}
          />
          <Input
            id="create-issue-estimate"
            type="number"
            min={0}
            step={1}
            label={t("issues:createModal.estimateLabel")}
            placeholder={t("issues:createModal.estimatePlaceholder")}
            value={estimate}
            onChange={(e) => setEstimate(e.target.value)}
          />
        </div>

        {/* Optional Cycle / Module */}
        {(cycles.length > 0 || modules.length > 0) && (
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
            {cycles.length > 0 && (
              <div className="flex flex-col gap-1.5">
                <label htmlFor="create-issue-cycle" className="text-12 font-medium text-secondary">
                  {t("issues:createModal.cycleLabel")}{" "}
                  <span className="text-tertiary font-normal">{t("issues:createModal.optional")}</span>
                </label>
                <select
                  id="create-issue-cycle"
                  value={cycleId}
                  onChange={(e) => setCycleId(e.target.value)}
                  className="h-8 rounded-md bg-surface-1 border border-subtle px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
                >
                  <option value="">{t("issues:createModal.noCycle")}</option>
                  {cycles.map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                    </option>
                  ))}
                </select>
              </div>
            )}

            {modules.length > 0 && (
              <div className="flex flex-col gap-1.5">
                <label htmlFor="create-issue-module" className="text-12 font-medium text-secondary">
                  {t("issues:createModal.moduleLabel")}{" "}
                  <span className="text-tertiary font-normal">{t("issues:createModal.optional")}</span>
                </label>
                <select
                  id="create-issue-module"
                  value={moduleId}
                  onChange={(e) => setModuleId(e.target.value)}
                  className="h-8 rounded-md bg-surface-1 border border-subtle px-2.5 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
                >
                  <option value="">{t("issues:createModal.noModule")}</option>
                  {modules.map((m) => (
                    <option key={m.id} value={m.id}>
                      {m.name}
                    </option>
                  ))}
                </select>
              </div>
            )}
          </div>
        )}

        {/* Labels Multi-select */}
        {labels.length > 0 && (
          <div className="flex flex-col gap-1.5">
            <span className="text-12 font-medium text-secondary">{t("issues:createModal.labelsLabel")}</span>
            <div className="flex flex-wrap gap-1.5">
              {labels.map((label) => (
                <LabelChip
                  key={label.id}
                  name={label.name}
                  color={label.color}
                  active={selectedLabelIds.includes(label.id)}
                  onClick={() => toggleLabel(label.id)}
                />
              ))}
            </div>
          </div>
        )}

        {error && (
          <div className="rounded-md bg-danger-subtle border border-danger-subtle px-3 py-2 text-12 text-danger-primary">
            {error}
          </div>
        )}
      </form>
    </Modal>
  );
}
