import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { Link2, Plus, Trash2 } from "lucide-react";
import { api } from "../../../api/client";
import type { IssuePriority, StateGroup } from "../../../types/api";
import { Badge, Button, Input, Spinner, cn } from "../../../components/ui";
import { PriorityIcon, StateGroupIcon } from "../issueMeta";

type TFn = (key: string, opts?: Record<string, unknown>) => string;

function useIssueExtT(): TFn {
  const { t } = useTranslation("issueExt");
  return t as unknown as TFn;
}

export type IssueRelationType = "blocks" | "blocked_by" | "relates_to" | "duplicate_of";

export interface RelatedIssueSummary {
  id: string;
  identifier: string;
  title: string;
  priority: IssuePriority;
  project_id: string;
  state?: {
    id: string;
    name: string;
    color: string;
    state_group: StateGroup;
  } | null;
}

export interface IssueRelationItem {
  id: string;
  source_issue_id: string;
  target_issue_id: string;
  relation_type: IssueRelationType;
  direction?: "outgoing" | "incoming";
  issue?: RelatedIssueSummary | null;
  target_issue?: RelatedIssueSummary | null;
  source_issue?: RelatedIssueSummary | null;
  created_at: string;
}

interface RawRelationsResponse {
  data?:
    | IssueRelationItem[]
    | {
        outgoing?: IssueRelationItem[];
        incoming?: IssueRelationItem[];
      };
}

const RELATION_TYPES: IssueRelationType[] = [
  "relates_to",
  "blocks",
  "blocked_by",
  "duplicate_of",
];

const relationsKey = (wsId: string, projId: string, issueId: string) =>
  ["issue-relations", wsId, projId, issueId] as const;

export interface IssueRelationsPanelProps {
  workspaceId: string;
  projectId: string;
  issueId: string;
  canWrite?: boolean;
  onNavigateIssue?: (projectId: string, issueId: string) => void;
  className?: string;
}

export function IssueRelationsPanel({
  workspaceId,
  projectId,
  issueId,
  canWrite = true,
  onNavigateIssue,
  className,
}: IssueRelationsPanelProps) {
  const t = useIssueExtT();
  const queryClient = useQueryClient();
  const [relationType, setRelationType] = useState<IssueRelationType>("relates_to");
  const [targetIssueId, setTargetIssueId] = useState("");
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const basePath = `/api/v1/workspaces/${workspaceId}/projects/${projectId}/issues/${issueId}/relations`;

  const relationsQuery = useQuery({
    queryKey: relationsKey(workspaceId, projectId, issueId),
    queryFn: async (): Promise<{ outgoing: IssueRelationItem[]; incoming: IssueRelationItem[] }> => {
      const res = await api.get<RawRelationsResponse>(basePath);
      const payload = res?.data;
      if (Array.isArray(payload)) {
        return {
          outgoing: payload.filter((r) => r.direction !== "incoming" && r.source_issue_id === issueId),
          incoming: payload.filter((r) => r.direction === "incoming" || r.source_issue_id !== issueId),
        };
      }
      return {
        outgoing: payload?.outgoing ?? [],
        incoming: payload?.incoming ?? [],
      };
    },
    enabled: Boolean(workspaceId && projectId && issueId),
  });

  const addMutation = useMutation({
    mutationFn: () =>
      api.postData<IssueRelationItem>(basePath, {
        target_issue_id: targetIssueId.trim(),
        relation_type: relationType,
      }),
    onSuccess: () => {
      setTargetIssueId("");
      setErrorMsg(null);
      void queryClient.invalidateQueries({ queryKey: relationsKey(workspaceId, projectId, issueId) });
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  const deleteMutation = useMutation({
    mutationFn: (relationId: string) => api.delete<void>(`${basePath}/${relationId}`),
    onSuccess: () => {
      setErrorMsg(null);
      void queryClient.invalidateQueries({ queryKey: relationsKey(workspaceId, projectId, issueId) });
    },
    onError: () => setErrorMsg(t("errors.actionFailed")),
  });

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (!targetIssueId.trim()) return;
    addMutation.mutate();
  };

  const outgoing = relationsQuery.data?.outgoing ?? [];
  const incoming = relationsQuery.data?.incoming ?? [];
  const totalCount = outgoing.length + incoming.length;

  const renderRow = (rel: IssueRelationItem, direction: "outgoing" | "incoming") => {
    const linked =
      rel.issue ?? (direction === "outgoing" ? rel.target_issue : rel.source_issue) ?? null;
    const linkedId =
      linked?.id ?? (direction === "outgoing" ? rel.target_issue_id : rel.source_issue_id);
    const linkedProjectId = linked?.project_id ?? projectId;

    return (
      <div
        key={rel.id}
        className="flex items-center justify-between gap-2 rounded-md border border-subtle bg-layer-1 px-2.5 py-1.5"
      >
        <div className="flex min-w-0 items-center gap-2">
          <Badge variant="neutral" size="sm">
            {t(`relations.types.${rel.relation_type}`)}
          </Badge>
          {linked?.state && (
            <StateGroupIcon group={linked.state.state_group} color={linked.state.color} />
          )}
          <button
            type="button"
            disabled={!onNavigateIssue}
            onClick={() => onNavigateIssue?.(linkedProjectId, linkedId)}
            className={cn(
              "flex min-w-0 items-center gap-1.5 text-left text-12",
              onNavigateIssue && "hover:text-accent-primary"
            )}
          >
            {linked?.identifier && (
              <span className="shrink-0 font-mono text-11 text-tertiary">{linked.identifier}</span>
            )}
            <span className="truncate text-primary">{linked?.title ?? linkedId}</span>
          </button>
          {linked && <PriorityIcon priority={linked.priority} className="h-3 w-3" />}
        </div>

        {canWrite && (
          <Button
            variant="ghost"
            size="icon"
            className="h-6 w-6"
            aria-label={t("relations.remove")}
            onClick={() => deleteMutation.mutate(rel.id)}
          >
            <Trash2 className="h-3 w-3 text-tertiary hover:text-danger-primary" />
          </Button>
        )}
      </div>
    );
  };

  return (
    <section className={cn("flex flex-col gap-2.5", className)}>
      <div className="flex items-center gap-2">
        <Link2 className="h-3.5 w-3.5 text-icon-tertiary" />
        <h3 className="text-12 font-semibold text-primary">{t("relations.title")}</h3>
        <span className="text-11 text-tertiary tabular-nums">{totalCount}</span>
      </div>

      {errorMsg && (
        <div
          role="alert"
          className="rounded-md border border-danger-subtle bg-danger-subtle px-2.5 py-1.5 text-11 text-danger-primary"
        >
          {errorMsg}
        </div>
      )}

      {relationsQuery.isLoading ? (
        <div className="py-3">
          <Spinner size="xs" tone="muted" />
        </div>
      ) : relationsQuery.isError ? (
        <div role="alert" className="text-12 text-danger-primary">
          {t("errors.loadFailed")}
        </div>
      ) : totalCount === 0 ? (
        <div className="text-12 text-tertiary">{t("relations.empty")}</div>
      ) : (
        <div className="flex flex-col gap-1.5">
          {outgoing.map((rel) => renderRow(rel, "outgoing"))}
          {incoming.map((rel) => renderRow(rel, "incoming"))}
        </div>
      )}

      {canWrite && (
        <form onSubmit={handleSubmit} className="flex flex-wrap items-center gap-1.5">
          <select
            aria-label={t("relations.title")}
            value={relationType}
            onChange={(e) => setRelationType(e.target.value as IssueRelationType)}
            className="h-8 rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
          >
            {RELATION_TYPES.map((rt) => (
              <option key={rt} value={rt}>
                {t(`relations.types.${rt}`)}
              </option>
            ))}
          </select>
          <div className="min-w-[160px] flex-1">
            <Input
              placeholder={t("relations.targetPlaceholder")}
              value={targetIssueId}
              onChange={(e) => setTargetIssueId(e.target.value)}
            />
          </div>
          <Button
            type="submit"
            variant="secondary"
            size="sm"
            className="h-8 shrink-0"
            disabled={!targetIssueId.trim()}
            loading={addMutation.isPending}
          >
            <Plus className="h-3.5 w-3.5" />
            <span>{t("relations.add")}</span>
          </Button>
        </form>
      )}
    </section>
  );
}
