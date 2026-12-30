import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Check, Copy, Plus, Sparkles } from "lucide-react";
import { Badge, Button, Modal, cn, type BadgeVariant } from "../../components/ui";
import {
  aiAssistKeys,
  draftUpdate,
  extractActions,
  fetchAIStatus,
  summarizePage,
  useAiAssistT,
} from "./api";
import type {
  ActionCandidate,
  DraftUpdateResult,
  ExtractActionsResult,
  SummarizePageResult,
} from "./types";

type KnownPriority = "urgent" | "high" | "medium" | "low" | "none";

function isKnownPriority(value: string): value is KnownPriority {
  return (
    value === "urgent" ||
    value === "high" ||
    value === "medium" ||
    value === "low" ||
    value === "none"
  );
}

function priorityVariant(priority: string): BadgeVariant {
  switch (priority) {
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

function healthVariant(health: DraftUpdateResult["health"]): BadgeVariant {
  switch (health) {
    case "on_track":
      return "success";
    case "at_risk":
      return "warning";
    case "off_track":
      return "danger";
  }
}

export interface AiAssistActionsProps {
  wsId: string;
  mode: "page" | "actions" | "update";
  pageId?: string;
  title?: string;
  content?: string;
  text?: string;
  projectId?: string;
  issueId?: string;
  days?: number;
  kind?: "project_update" | "standup";
  hideWhenDisabled?: boolean;
  onActionSelect?: (item: ActionCandidate) => void;
  onDraftApply?: (draft: DraftUpdateResult) => void;
  className?: string;
}

export function AiAssistActions({
  wsId,
  mode,
  pageId,
  title,
  content,
  text,
  projectId,
  issueId,
  days = 7,
  kind = "project_update",
  hideWhenDisabled = false,
  onActionSelect,
  onDraftApply,
  className,
}: AiAssistActionsProps) {
  const t = useAiAssistT();

  const [modalOpen, setModalOpen] = useState(false);
  const [summary, setSummary] = useState<SummarizePageResult | null>(null);
  const [actions, setActions] = useState<ExtractActionsResult | null>(null);
  const [draft, setDraft] = useState<DraftUpdateResult | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  const statusQuery = useQuery({
    queryKey: aiAssistKeys.status(wsId),
    queryFn: () => fetchAIStatus(wsId),
    enabled: Boolean(wsId),
    staleTime: 60_000,
  });

  const status = statusQuery.data;
  const featureAllowed = Boolean(
    status?.enabled &&
      ((mode === "page" && status.allow_page_assist) ||
        (mode === "actions" && status.allow_issue_assist) ||
        (mode === "update" && status.allow_standup_summary))
  );

  const runMutation = useMutation({
    mutationFn: async () => {
      if (mode === "page") {
        const res = await summarizePage(wsId, { page_id: pageId, title, content });
        return { kind: "page" as const, data: res };
      }
      if (mode === "actions") {
        const res = await extractActions(wsId, {
          text,
          project_id: projectId,
          issue_id: issueId,
        });
        return { kind: "actions" as const, data: res };
      }
      if (!projectId) {
        throw new Error(t("requestError"));
      }
      const res = await draftUpdate(wsId, { project_id: projectId, days, kind });
      return { kind: "update" as const, data: res };
    },
    onSuccess: (result) => {
      setErrorMsg(null);
      setCopied(false);
      if (result.kind === "page") setSummary(result.data);
      if (result.kind === "actions") setActions(result.data);
      if (result.kind === "update") setDraft(result.data);
      setModalOpen(true);
    },
    onError: (err) => {
      setErrorMsg(err instanceof Error ? err.message : t("requestError"));
      setModalOpen(true);
    },
  });

  if (statusQuery.isLoading) {
    return null;
  }

  if (!featureAllowed) {
    if (hideWhenDisabled) return null;
    return (
      <Badge variant="neutral" size="sm" className={className}>
        <Sparkles className="h-3 w-3 opacity-60" />
        {t("unavailable")}
      </Badge>
    );
  }

  const label =
    mode === "page"
      ? t("summarize")
      : mode === "actions"
        ? t("extractActions")
        : kind === "standup"
          ? t("draftStandup")
          : t("draftUpdate");

  const modalTitle =
    mode === "page"
      ? t("summaryTitle")
      : mode === "actions"
        ? t("actionsTitle")
        : label;

  const handleCopy = async (value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      // ignore clipboard errors
    }
  };

  return (
    <div className={cn("inline-flex items-center", className)}>
      <Button
        variant="outline"
        size="sm"
        loading={runMutation.isPending}
        onClick={() => runMutation.mutate()}
      >
        <Sparkles className="h-3.5 w-3.5 text-accent-primary" />
        {label}
      </Button>

      <Modal
        open={modalOpen}
        onClose={() => setModalOpen(false)}
        title={modalTitle}
        size="lg"
        footer={
          <>
            {mode === "page" && summary && (
              <Button
                variant="outline"
                size="sm"
                onClick={() =>
                  void handleCopy(
                    [summary.summary, ...summary.key_points.map((p) => `- ${p}`)]
                      .filter(Boolean)
                      .join("\n")
                  )
                }
              >
                {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
                {copied ? t("copied") : t("copy")}
              </Button>
            )}
            {mode === "update" && draft && (
              <>
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => void handleCopy(`# ${draft.title}\n\n${draft.body}`)}
                >
                  {copied ? (
                    <Check className="h-3.5 w-3.5" />
                  ) : (
                    <Copy className="h-3.5 w-3.5" />
                  )}
                  {copied ? t("copied") : t("copy")}
                </Button>
                {onDraftApply && (
                  <Button
                    variant="primary"
                    size="sm"
                    onClick={() => {
                      onDraftApply(draft);
                      setModalOpen(false);
                    }}
                  >
                    {t("applyDraft")}
                  </Button>
                )}
              </>
            )}
            <Button variant="ghost" size="sm" onClick={() => setModalOpen(false)}>
              {t("close")}
            </Button>
          </>
        }
      >
        {errorMsg ? (
          <p className="text-13 text-danger-primary">{errorMsg}</p>
        ) : mode === "page" && summary ? (
          <div className="flex flex-col gap-3 text-13">
            <p className="whitespace-pre-wrap leading-relaxed text-primary">
              {summary.summary}
            </p>
            {summary.key_points.length > 0 && (
              <div className="flex flex-col gap-1.5">
                <span className="text-12 font-semibold text-secondary">
                  {t("keyPoints")}
                </span>
                <ul className="list-disc space-y-1 pl-5 text-primary">
                  {summary.key_points.map((pt, idx) => (
                    <li key={idx}>{pt}</li>
                  ))}
                </ul>
              </div>
            )}
          </div>
        ) : mode === "actions" && actions ? (
          actions.items.length === 0 ? (
            <p className="text-13 text-tertiary">{t("noActions")}</p>
          ) : (
            <ul className="flex flex-col gap-2">
              {actions.items.map((item, idx) => (
                <li
                  key={idx}
                  className="flex items-start justify-between gap-3 rounded-lg border border-subtle bg-layer-1 p-3"
                >
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2">
                      <span className="text-13 font-medium text-primary">
                        {item.title}
                      </span>
                      <Badge variant={priorityVariant(item.priority)} size="sm">
                        {isKnownPriority(item.priority)
                          ? t(`priorities.${item.priority}`)
                          : item.priority}
                      </Badge>
                    </div>
                    {item.description && (
                      <p className="mt-1 text-12 text-secondary">{item.description}</p>
                    )}
                  </div>
                  {onActionSelect && (
                    <Button
                      variant="secondary"
                      size="xs"
                      onClick={() => onActionSelect(item)}
                      className="shrink-0"
                    >
                      <Plus className="h-3.5 w-3.5" />
                      {t("applyAction")}
                    </Button>
                  )}
                </li>
              ))}
            </ul>
          )
        ) : mode === "update" && draft ? (
          <div className="flex flex-col gap-3">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="text-14 font-semibold text-primary">{draft.title}</h3>
              <Badge variant={healthVariant(draft.health)} size="sm">
                {t(`health.${draft.health}`)}
              </Badge>
            </div>
            <pre className="whitespace-pre-wrap rounded-lg border border-subtle bg-layer-1 p-3 font-sans text-13 leading-relaxed text-primary">
              {draft.body}
            </pre>
          </div>
        ) : null}
      </Modal>
    </div>
  );
}
