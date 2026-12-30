import { useState } from "react";
import { useMutation } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Trash2, X } from "lucide-react";
import { api } from "../../../api/client";
import type { Cycle, IssuePriority, Module, State } from "../../../types/api";
import type { NormalizedMember } from "../types";
import { Button, cn } from "../../../components/ui";

type TFn = (key: string, opts?: Record<string, unknown>) => string;

function useIssueExtT(): TFn {
  const { t } = useTranslation("issueExt");
  return t as unknown as TFn;
}

const PRIORITIES: IssuePriority[] = ["urgent", "high", "medium", "low", "none"];

export interface BulkIssueMutationPayload {
  issue_ids: string[];
  state_id?: string;
  priority?: IssuePriority;
  assignee_id?: string | null;
  cycle_id?: string | null;
  module_id?: string | null;
  due_date?: string | null;
  delete?: boolean;
}

export interface BulkIssueMutationResult {
  updated?: number;
  deleted?: number;
  issue_ids?: string[];
}

export interface BulkActionBarProps {
  workspaceId: string;
  projectId: string;
  selectedIssueIds: string[];
  states?: State[];
  members?: NormalizedMember[];
  cycles?: Cycle[];
  modules?: Module[];
  onClearSelection: () => void;
  onSuccess?: (result: BulkIssueMutationResult) => void;
  className?: string;
}

export function BulkActionBar({
  workspaceId,
  projectId,
  selectedIssueIds,
  states = [],
  members = [],
  cycles = [],
  modules = [],
  onClearSelection,
  onSuccess,
  className,
}: BulkActionBarProps) {
  const t = useIssueExtT();
  const { t: tCommon } = useTranslation("common");
  const [confirmingDelete, setConfirmingDelete] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const bulkMutation = useMutation({
    mutationFn: (payload: Omit<BulkIssueMutationPayload, "issue_ids">) =>
      api.postData<BulkIssueMutationResult>(
        `/api/v1/workspaces/${workspaceId}/projects/${projectId}/issues/bulk`,
        {
          issue_ids: selectedIssueIds,
          ...payload,
        }
      ),
    onSuccess: (res) => {
      setErrorMsg(null);
      setConfirmingDelete(false);
      onSuccess?.(res ?? {});
      onClearSelection();
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  if (selectedIssueIds.length === 0) return null;

  return (
    <div
      className={cn(
        "fixed bottom-5 left-1/2 z-40 flex max-w-[calc(100vw-2rem)] -translate-x-1/2 flex-wrap items-center gap-2",
        "rounded-xl border border-subtle bg-surface-1 px-3 py-2 shadow-overlay-200",
        className
      )}
    >
      <span className="px-1 text-12 font-semibold text-primary tabular-nums">
        {t("bulk.selected", { count: selectedIssueIds.length })}
      </span>

      <span className="h-4 w-px bg-subtle" aria-hidden="true" />

      {states.length > 0 && (
        <select
          aria-label={t("bulk.state")}
          defaultValue=""
          disabled={bulkMutation.isPending}
          onChange={(e) => {
            if (!e.target.value) return;
            bulkMutation.mutate({ state_id: e.target.value });
            e.target.value = "";
          }}
          className="h-7 rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
        >
          <option value="">{t("bulk.state")}</option>
          {states.map((s) => (
            <option key={s.id} value={s.id}>
              {s.name}
            </option>
          ))}
        </select>
      )}

      <select
        aria-label={t("bulk.priority")}
        defaultValue=""
        disabled={bulkMutation.isPending}
        onChange={(e) => {
          if (!e.target.value) return;
          bulkMutation.mutate({ priority: e.target.value as IssuePriority });
          e.target.value = "";
        }}
        className="h-7 rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
      >
        <option value="">{t("bulk.priority")}</option>
        {PRIORITIES.map((p) => (
          <option key={p} value={p}>
            {tCommon(`priorities.${p}`)}
          </option>
        ))}
      </select>

      {members.length > 0 && (
        <select
          aria-label={t("bulk.assignee")}
          defaultValue=""
          disabled={bulkMutation.isPending}
          onChange={(e) => {
            const val = e.target.value;
            if (!val) return;
            bulkMutation.mutate({ assignee_id: val === "__none__" ? null : val });
            e.target.value = "";
          }}
          className="h-7 rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
        >
          <option value="">{t("bulk.assignee")}</option>
          <option value="__none__">{t("bulk.unassigned")}</option>
          {members.map((m) => (
            <option key={m.user_id} value={m.user_id}>
              {m.name}
            </option>
          ))}
        </select>
      )}

      {cycles.length > 0 && (
        <select
          aria-label={t("bulk.cycle")}
          defaultValue=""
          disabled={bulkMutation.isPending}
          onChange={(e) => {
            if (!e.target.value) return;
            bulkMutation.mutate({ cycle_id: e.target.value });
            e.target.value = "";
          }}
          className="h-7 rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
        >
          <option value="">{t("bulk.cycle")}</option>
          {cycles.map((c) => (
            <option key={c.id} value={c.id}>
              {c.name}
            </option>
          ))}
        </select>
      )}

      {modules.length > 0 && (
        <select
          aria-label={t("bulk.module")}
          defaultValue=""
          disabled={bulkMutation.isPending}
          onChange={(e) => {
            if (!e.target.value) return;
            bulkMutation.mutate({ module_id: e.target.value });
            e.target.value = "";
          }}
          className="h-7 rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
        >
          <option value="">{t("bulk.module")}</option>
          {modules.map((m) => (
            <option key={m.id} value={m.id}>
              {m.name}
            </option>
          ))}
        </select>
      )}

      <input
        type="date"
        aria-label={t("bulk.dueDate")}
        disabled={bulkMutation.isPending}
        onChange={(e) => {
          if (!e.target.value) return;
          bulkMutation.mutate({ due_date: e.target.value });
          e.target.value = "";
        }}
        className="h-7 rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
      />

      {confirmingDelete ? (
        <Button
          variant="danger"
          size="xs"
          loading={bulkMutation.isPending}
          onClick={() => bulkMutation.mutate({ delete: true })}
        >
          {tCommon("actions.confirm")}
        </Button>
      ) : (
        <Button
          variant="ghost"
          size="xs"
          disabled={bulkMutation.isPending}
          onClick={() => setConfirmingDelete(true)}
          className="text-danger-primary hover:bg-danger-subtle"
        >
          <Trash2 className="h-3.5 w-3.5" />
          <span>{t("bulk.delete")}</span>
        </Button>
      )}

      <Button
        variant="ghost"
        size="icon"
        aria-label={t("bulk.clear")}
        onClick={() => {
          setConfirmingDelete(false);
          onClearSelection();
        }}
      >
        <X className="h-3.5 w-3.5" />
      </Button>

      {errorMsg && (
        <span role="alert" className="w-full text-11 text-danger-primary">
          {errorMsg}
        </span>
      )}
    </div>
  );
}
