import { useCallback, useEffect, useMemo, useRef, useState, type DragEvent } from "react";
import { useInRouterContext, useNavigate } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import {
  Activity,
  Calendar,
  Check,
  ChevronDown,
  ChevronRight,
  Clock,
  Copy,
  Download,
  ExternalLink,
  Eye,
  FileText,
  GitBranch,
  Layers,
  Link2,
  MessageSquare,
  Paperclip,
  Pencil,
  Plus,
  RefreshCw,
  Send,
  Trash2,
  Upload,
  X,
} from "lucide-react";
import { ApiError } from "../../api/client";
import { useAuth } from "../../hooks/useAuth";
import {
  Avatar,
  Badge,
  Button,
  Drawer,
  ImageLightbox,
  Modal,
  Skeleton,
  SkeletonText,
  Spinner,
  cn,
} from "../../components/ui";
import {
  addIssueToCycle,
  addIssueToModule,
  createIssueComment,
  deleteAttachment,
  deleteIssue,
  deleteIssueComment,
  fetchIssueActivities,
  fetchIssueComments,
  fetchIssueDetail,
  fetchProjectCycles,
  fetchProjectDetail,
  fetchProjectModules,
  fetchWorkspaceMembers,
  removeIssueFromCycle,
  removeIssueFromModule,
  signAttachmentUrl,
  updateIssue,
  updateIssueComment,
  uploadIssueAttachment,
} from "./api";
import {
  LabelChip,
  PRIORITY_OPTIONS,
  PriorityIcon,
  STATE_GROUP_DEFAULT_COLORS,
  StateGroupIcon,
  formatDateShort,
  formatFileSize,
  formatRelativeTime,
  getPriorityMeta,
  isDateOverdue,
  isSafeInlineImageType,
  normalizeMembers,
  sortStatesByPosition,
} from "./issueMeta";
import {
  IssueChecklistPanel,
  IssueRelationsPanel,
  IssueWatchButton,
} from "./components";
import { IssueTimeLogsPanel, fetchIssueTimeLogs, formatMinutes, plannerKeys, usePlannerT } from "../planner";
import { IssueCustomFieldsPanel } from "../custom-fields";
import { IssueGitLinksPanel } from "../git-links";
import { IssueEntityLinksPanel } from "../entity-links";
import { CommentReactionsBar } from "../channels";
import { AiAssistActions } from "../ai-assist";
import {
  issueQueryKeys,
  type AttachmentSummary,
  type Cycle,
  type IssueActivityItem,
  type IssueCommentItem,
  type IssuePriority,
  type Label,
  type Module,
  type NormalizedMember,
  type State,
  type UpdateIssuePayload,
} from "./types";

function IssueRelationsRouterSection({
  wsId,
  projId,
  issueId,
  canWrite,
  onSelectIssue,
}: {
  wsId: string;
  projId: string;
  issueId: string;
  canWrite: boolean;
  onSelectIssue?: (issueId: string) => void;
}) {
  const navigate = useNavigate();
  return (
    <IssueRelationsPanel
      workspaceId={wsId}
      projectId={projId}
      issueId={issueId}
      canWrite={canWrite}
      onNavigateIssue={(targetProjId, targetIssueId) => {
        if (targetProjId === projId && onSelectIssue) {
          onSelectIssue(targetIssueId);
        } else {
          navigate(`/w/${wsId}/projects/${targetProjId}/issues?issue=${targetIssueId}`);
        }
      }}
    />
  );
}

export interface IssueDetailDrawerProps {
  wsId: string;
  projId: string;
  issueId: string | null;
  onClose: () => void;
  onSelectIssue?: (issueId: string) => void;
  states?: State[];
  labels?: Label[];
  members?: NormalizedMember[];
  cycles?: Cycle[];
  modules?: Module[];
  canWrite?: boolean;
  canAdmin?: boolean;
  onRequestCreateSubIssue?: (parentId: string, parentIdentifier: string) => void;
}

function parseJsonString(val: unknown): string | null {
  if (val === null || val === undefined) return null;
  if (typeof val === "string") return val;
  if (typeof val === "number" || typeof val === "boolean") return String(val);
  return null;
}

function AttachmentImagePreview({
  wsId,
  attachment,
}: {
  wsId: string;
  attachment: AttachmentSummary;
}) {
  const { t } = useTranslation("issues");
  const [zoomOpen, setZoomOpen] = useState(false);
  const signQuery = useQuery({
    queryKey: ["attachment-sign", wsId, attachment.id],
    queryFn: () => signAttachmentUrl(wsId, attachment.id),
    staleTime: 8 * 60 * 1000,
    retry: 1,
  });

  if (signQuery.isLoading) {
    return (
      <div className="flex h-24 w-full items-center justify-center rounded-md bg-layer-1 border border-subtle">
        <Spinner size="xs" />
      </div>
    );
  }

  if (signQuery.isError || !signQuery.data?.url) {
    return null;
  }

  return (
    <>
      <div className="group/img relative block overflow-hidden rounded-md border border-subtle bg-layer-1">
        <img
          src={signQuery.data.url}
          alt={attachment.filename}
          onClick={() => setZoomOpen(true)}
          className="max-h-40 w-full cursor-zoom-in object-contain bg-canvas transition-transform group-hover/img:scale-[1.01]"
          loading="lazy"
        />
        <a
          href={signQuery.data.url}
          target="_blank"
          rel="noreferrer"
          title={t("drawer.openAttachment", { filename: attachment.filename })}
          aria-label={t("drawer.openAttachment", { filename: attachment.filename })}
          className="absolute right-1.5 top-1.5 inline-flex h-6 w-6 items-center justify-center rounded bg-surface-1/90 border border-subtle text-icon-secondary opacity-0 group-hover/img:opacity-100 transition-opacity"
        >
          <ExternalLink className="h-3 w-3" />
        </a>
      </div>
      {zoomOpen && (
        <ImageLightbox
          src={signQuery.data.url}
          alt={attachment.filename}
          onClose={() => setZoomOpen(false)}
        />
      )}
    </>
  );
}

function ActivityRow({
  activity,
  stateMap,
  memberMap,
}: {
  activity: IssueActivityItem;
  stateMap: Map<string, State>;
  memberMap: Map<string, NormalizedMember>;
}) {
  const { t } = useTranslation(["issues", "common"]);
  const actorName = activity.actor?.name || t("issues:drawer.activity.system");

  const describe = () => {
    const oldStr = parseJsonString(activity.old_value);
    const newStr = parseJsonString(activity.new_value);

    switch (activity.action) {
      case "issue.created":
        return <span>{t("issues:drawer.activity.created")}</span>;
      case "state.changed": {
        const oldState = oldStr ? stateMap.get(oldStr) : undefined;
        const newState = newStr ? stateMap.get(newStr) : undefined;
        return (
          <span>
            {t("issues:drawer.activity.stateChanged", {
              from: oldState?.name || t("issues:drawer.activity.unknown"),
              to: newState?.name || t("issues:drawer.activity.unknown"),
            })}
          </span>
        );
      }
      case "priority.changed": {
        const oldP = t(getPriorityMeta(oldStr).labelKey);
        const newP = t(getPriorityMeta(newStr).labelKey);
        return (
          <span>
            {t("issues:drawer.activity.priorityChanged", { from: oldP, to: newP })}
          </span>
        );
      }
      case "assignee.changed": {
        const oldM = oldStr
          ? memberMap.get(oldStr)?.name || t("issues:drawer.activity.someone")
          : t("issues:drawer.unassigned");
        const newM = newStr
          ? memberMap.get(newStr)?.name || t("issues:drawer.activity.someone")
          : t("issues:drawer.unassigned");
        return (
          <span>
            {t("issues:drawer.activity.assigneeChanged", { from: oldM, to: newM })}
          </span>
        );
      }
      case "due_date.changed":
        return (
          <span>
            {t("issues:drawer.activity.dueDateChanged", {
              from: oldStr ? formatDateShort(oldStr) : t("issues:drawer.activity.none"),
              to: newStr ? formatDateShort(newStr) : t("issues:drawer.activity.none"),
            })}
          </span>
        );
      case "estimate.changed":
        return (
          <span>
            {t("issues:drawer.activity.estimateChanged", {
              from: oldStr ?? t("issues:drawer.activity.none"),
              to: newStr ?? t("issues:drawer.activity.none"),
            })}
          </span>
        );
      case "issue.updated":
        if (activity.field === "title") {
          return (
            <span>
              {t("issues:drawer.activity.renamed", { title: newStr || "" })}
            </span>
          );
        }
        return (
          <span>
            {t("issues:drawer.activity.updatedField", {
              field: activity.field || t("issues:drawer.activity.thisIssue"),
            })}
          </span>
        );
      case "comment.created":
        return <span>{t("issues:drawer.activity.commentCreated")}</span>;
      default:
        return (
          <span>
            {activity.action.replace(/\./g, " ")}
            {activity.field ? ` (${activity.field})` : ""}
          </span>
        );
    }
  };

  return (
    <div className="flex items-start gap-2.5 py-2 text-12 text-secondary">
      {activity.actor ? (
        <Avatar
          name={activity.actor.name}
          color={activity.actor.avatar_color}
          src={activity.actor.avatar_url}
          size="sm"
          className="mt-0.5"
        />
      ) : (
        <span className="mt-0.5 inline-flex h-5 w-5 items-center justify-center rounded-full bg-layer-2 text-icon-tertiary shrink-0">
          <Activity className="h-3 w-3" />
        </span>
      )}
      <div className="min-w-0 flex-1 leading-relaxed">
        <span className="font-medium text-primary">{actorName}</span> {describe()}
      </div>
      <span className="text-11 text-tertiary whitespace-nowrap shrink-0 mt-0.5">
        {formatRelativeTime(activity.created_at)}
      </span>
    </div>
  );
}

export function IssueDetailDrawer({
  wsId,
  projId,
  issueId,
  onClose,
  onSelectIssue,
  states: statesProp,
  labels: labelsProp,
  members: membersProp,
  cycles: cyclesProp,
  modules: modulesProp,
  canWrite: canWriteProp,
  canAdmin: canAdminProp,
  onRequestCreateSubIssue,
}: IssueDetailDrawerProps) {
  const { t } = useTranslation(["issues", "common"]);
  const tPlanner = usePlannerT();
  const inRouter = useInRouterContext();
  const queryClient = useQueryClient();
  const { user } = useAuth();
  const fileInputRef = useRef<HTMLInputElement>(null);

  const [titleDraft, setTitleDraft] = useState("");
  const [editingTitle, setEditingTitle] = useState(false);

  const [editingDesc, setEditingDesc] = useState(false);
  const [descDraft, setDescDraft] = useState("");
  const [descMode, setDescMode] = useState<"edit" | "preview">("edit");

  const [activeTab, setActiveTab] = useState<"comments" | "activity">("comments");
  const [commentDraft, setCommentDraft] = useState("");
  const [commentMode, setCommentMode] = useState<"edit" | "preview">("edit");
  const [editingCommentId, setEditingCommentId] = useState<string | null>(null);
  const [editingCommentBody, setEditingCommentBody] = useState("");

  const [estimateDraft, setEstimateDraft] = useState("");
  const [timeLogsExpanded, setTimeLogsExpanded] = useState(false);
  const [confirmDeleteOpen, setConfirmDeleteOpen] = useState(false);
  const [copiedState, setCopiedState] = useState<"id" | "link" | null>(null);
  const [actionError, setActionError] = useState("");
  const [isDraggingFile, setIsDraggingFile] = useState(false);

  const [displayIssueId, setDisplayIssueId] = useState<string | null>(issueId);
  useEffect(() => {
    if (issueId) setDisplayIssueId(issueId);
  }, [issueId]);

  const activeIssueId = issueId ?? displayIssueId;

  // Fallback queries when drawer is opened standalone without parent-supplied metadata
  const projectQuery = useQuery({
    queryKey: issueQueryKeys.project(wsId, projId),
    queryFn: () => fetchProjectDetail(wsId, projId),
    enabled: Boolean(activeIssueId && (!statesProp || !labelsProp || canWriteProp === undefined)),
  });

  const membersQuery = useQuery({
    queryKey: issueQueryKeys.workspaceMembers(wsId),
    queryFn: () => fetchWorkspaceMembers(wsId),
    enabled: Boolean(activeIssueId && !membersProp),
  });

  const cyclesQuery = useQuery({
    queryKey: issueQueryKeys.cycles(wsId, projId),
    queryFn: () => fetchProjectCycles(wsId, projId),
    enabled: Boolean(activeIssueId && !cyclesProp),
  });

  const modulesQuery = useQuery({
    queryKey: issueQueryKeys.modules(wsId, projId),
    queryFn: () => fetchProjectModules(wsId, projId),
    enabled: Boolean(activeIssueId && !modulesProp),
  });

  const states = useMemo(
    () => sortStatesByPosition(statesProp ?? projectQuery.data?.states ?? []),
    [statesProp, projectQuery.data?.states]
  );
  const labels = labelsProp ?? projectQuery.data?.labels ?? [];
  const members = useMemo(
    () => membersProp ?? normalizeMembers(membersQuery.data ?? []),
    [membersProp, membersQuery.data]
  );
  const cycles = cyclesProp ?? cyclesQuery.data ?? [];
  const modules = modulesProp ?? modulesQuery.data ?? [];
  const canWrite = canWriteProp ?? projectQuery.data?.access?.can_write ?? false;
  const canAdmin = canAdminProp ?? projectQuery.data?.access?.can_admin ?? false;

  const stateMap = useMemo(() => new Map(states.map((s) => [s.id, s])), [states]);
  const memberMap = useMemo(() => new Map(members.map((m) => [m.user_id, m])), [members]);

  // Issue detail query
  const issueQuery = useQuery({
    queryKey: issueQueryKeys.issueDetail(wsId, activeIssueId ?? ""),
    queryFn: () => fetchIssueDetail(wsId, projId, activeIssueId!),
    enabled: Boolean(activeIssueId && wsId && projId),
  });

  const commentsQuery = useQuery({
    queryKey: issueQueryKeys.issueComments(wsId, activeIssueId ?? ""),
    queryFn: () => fetchIssueComments(wsId, projId, activeIssueId!),
    enabled: Boolean(activeIssueId && wsId && projId),
  });

  const activitiesQuery = useQuery({
    queryKey: issueQueryKeys.issueActivities(wsId, activeIssueId ?? ""),
    queryFn: () => fetchIssueActivities(wsId, projId, activeIssueId!),
    enabled: Boolean(activeIssueId && wsId && projId),
  });

  const timeLogsSummaryQuery = useQuery({
    queryKey: plannerKeys.timeLogs(wsId, projId, activeIssueId ?? ""),
    queryFn: () => fetchIssueTimeLogs(wsId, projId, activeIssueId!),
    enabled: Boolean(activeIssueId && wsId && projId),
  });
  const totalLoggedMinutes = timeLogsSummaryQuery.data?.total_minutes ?? 0;

  const issue = issueQuery.data;
  const comments: IssueCommentItem[] = commentsQuery.data?.data ?? [];
  const activities: IssueActivityItem[] = activitiesQuery.data?.data ?? [];

  // Reset local editor state whenever switching issue
  useEffect(() => {
    setEditingTitle(false);
    setEditingDesc(false);
    setDescMode("edit");
    setCommentDraft("");
    setCommentMode("edit");
    setEditingCommentId(null);
    setEditingCommentBody("");
    setConfirmDeleteOpen(false);
    setTimeLogsExpanded(false);
    setActionError("");
    setCopiedState(null);
  }, [issueId]);

  useEffect(() => {
    if (!issue) return;
    setTitleDraft(issue.title);
    setDescDraft(issue.description ?? "");
    setEstimateDraft(
      issue.estimate !== null && issue.estimate !== undefined ? String(issue.estimate) : ""
    );
  }, [issue?.id, issue?.title, issue?.description, issue?.estimate]);

  // Keep inline edit Escape handling local so it cancels editing instead of closing Drawer
  const handleDrawerRequestClose = useCallback(() => {
    if (confirmDeleteOpen) return;
    if (editingTitle) {
      setEditingTitle(false);
      if (issue) setTitleDraft(issue.title);
      return;
    }
    if (editingDesc) {
      setEditingDesc(false);
      if (issue) setDescDraft(issue.description ?? "");
      return;
    }
    onClose();
  }, [confirmDeleteOpen, editingTitle, editingDesc, issue, onClose]);

  const invalidateIssueCaches = useCallback(() => {
    if (!issueId) return;
    void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issueDetail(wsId, issueId) });
    void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issueActivities(wsId, issueId) });
    void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issuesRoot(wsId, projId) });
  }, [queryClient, wsId, projId, issueId]);

  const updateMutation = useMutation({
    mutationFn: (payload: UpdateIssuePayload) => updateIssue(wsId, projId, issueId!, payload),
    onSuccess: () => {
      setActionError("");
      invalidateIssueCaches();
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("issues:drawer.errors.updateFailed"));
    },
  });

  const deleteMutation = useMutation({
    mutationFn: () => deleteIssue(wsId, projId, issueId!),
    onSuccess: () => {
      setConfirmDeleteOpen(false);
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issuesRoot(wsId, projId) });
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.project(wsId, projId) });
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.cycles(wsId, projId) });
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.modules(wsId, projId) });
      onClose();
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("issues:drawer.errors.deleteFailed"));
    },
  });

  const addCommentMutation = useMutation({
    mutationFn: (body: string) => createIssueComment(wsId, projId, issueId!, body),
    onSuccess: () => {
      setCommentDraft("");
      setCommentMode("edit");
      setActionError("");
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issueComments(wsId, issueId!) });
      void queryClient.invalidateQueries({
        queryKey: issueQueryKeys.issueActivities(wsId, issueId!),
      });
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issuesRoot(wsId, projId) });
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("issues:drawer.errors.commentCreateFailed"));
    },
  });

  const editCommentMutation = useMutation({
    mutationFn: ({ commentId, body }: { commentId: string; body: string }) =>
      updateIssueComment(wsId, projId, issueId!, commentId, body),
    onSuccess: () => {
      setEditingCommentId(null);
      setEditingCommentBody("");
      setActionError("");
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issueComments(wsId, issueId!) });
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("issues:drawer.errors.commentUpdateFailed"));
    },
  });

  const deleteCommentMutation = useMutation({
    mutationFn: (commentId: string) => deleteIssueComment(wsId, projId, issueId!, commentId),
    onSuccess: () => {
      setActionError("");
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issueComments(wsId, issueId!) });
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issuesRoot(wsId, projId) });
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("issues:drawer.errors.commentDeleteFailed"));
    },
  });

  const uploadMutation = useMutation({
    mutationFn: (file: File) => uploadIssueAttachment(wsId, projId, issueId!, file),
    onSuccess: () => {
      setActionError("");
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issueDetail(wsId, issueId!) });
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("issues:drawer.errors.uploadFailed"));
    },
  });

  const deleteAttachmentMutation = useMutation({
    mutationFn: (attachmentId: string) => deleteAttachment(wsId, attachmentId),
    onSuccess: () => {
      setActionError("");
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.issueDetail(wsId, issueId!) });
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("issues:drawer.errors.attachmentDeleteFailed"));
    },
  });

  const toggleCycleMutation = useMutation({
    mutationFn: ({ cycleId, linked }: { cycleId: string; linked: boolean }) =>
      linked
        ? removeIssueFromCycle(wsId, projId, cycleId, issueId!)
        : addIssueToCycle(wsId, projId, cycleId, issueId!),
    onSuccess: () => {
      setActionError("");
      invalidateIssueCaches();
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.cycles(wsId, projId) });
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("issues:drawer.errors.cycleLinkFailed"));
    },
  });

  const toggleModuleMutation = useMutation({
    mutationFn: ({ moduleId, linked }: { moduleId: string; linked: boolean }) =>
      linked
        ? removeIssueFromModule(wsId, projId, moduleId, issueId!)
        : addIssueToModule(wsId, projId, moduleId, issueId!),
    onSuccess: () => {
      setActionError("");
      invalidateIssueCaches();
      void queryClient.invalidateQueries({ queryKey: issueQueryKeys.modules(wsId, projId) });
    },
    onError: (err) => {
      setActionError(err instanceof ApiError ? err.message : t("issues:drawer.errors.moduleLinkFailed"));
    },
  });

  const isOpen = Boolean(issueId);

  const commitTitle = () => {
    setEditingTitle(false);
    if (!issue) return;
    const trimmed = titleDraft.trim();
    if (!trimmed) {
      setTitleDraft(issue.title);
      return;
    }
    if (trimmed !== issue.title) {
      updateMutation.mutate({ title: trimmed });
    }
  };

  const commitDescription = () => {
    if (!issue) return;
    setEditingDesc(false);
    if (descDraft !== (issue.description ?? "")) {
      updateMutation.mutate({ description: descDraft });
    }
  };

  const commitEstimate = () => {
    if (!issue) return;
    const trimmed = estimateDraft.trim();
    if (trimmed === "") {
      if (issue.estimate !== null && issue.estimate !== undefined) {
        updateMutation.mutate({ estimate: null });
      }
      return;
    }
    const num = Number(trimmed);
    if (!Number.isInteger(num) || num < 0) {
      setActionError(t("issues:drawer.errors.estimateInvalid"));
      setEstimateDraft(
        issue.estimate !== null && issue.estimate !== undefined ? String(issue.estimate) : ""
      );
      return;
    }
    if (num !== issue.estimate) {
      updateMutation.mutate({ estimate: num });
    }
  };

  const handleToggleLabel = (labelId: string) => {
    if (!issue || !canWrite) return;
    const current = (issue.labels ?? []).map((l) => l.id);
    const next = current.includes(labelId)
      ? current.filter((id) => id !== labelId)
      : [...current, labelId];
    updateMutation.mutate({ label_ids: next });
  };

  const handleCopy = async (kind: "id" | "link") => {
    if (!issue) return;
    try {
      const value =
        kind === "id"
          ? issue.identifier
          : `${window.location.origin}${window.location.pathname}?issue=${encodeURIComponent(issue.id)}`;
      await navigator.clipboard.writeText(value);
      setCopiedState(kind);
      setTimeout(() => setCopiedState(null), 1500);
    } catch {
      // ignore clipboard errors
    }
  };

  const handleDownloadAttachment = async (attachment: AttachmentSummary) => {
    try {
      const signed = await signAttachmentUrl(wsId, attachment.id);
      const a = document.createElement("a");
      a.href = signed.url;
      a.target = "_blank";
      a.rel = "noreferrer";
      a.download = attachment.filename;
      document.body.appendChild(a);
      a.click();
      a.remove();
    } catch (err) {
      setActionError(err instanceof ApiError ? err.message : t("issues:drawer.errors.downloadLinkFailed"));
    }
  };

  const handleFilesSelected = (files: FileList | null) => {
    if (!files || !canWrite) return;
    for (const file of Array.from(files)) {
      uploadMutation.mutate(file);
    }
  };

  const handleDrop = (e: DragEvent<HTMLDivElement>) => {
    e.preventDefault();
    setIsDraggingFile(false);
    if (!canWrite) return;
    handleFilesSelected(e.dataTransfer.files);
  };

  const currentState = issue ? stateMap.get(issue.state_id) : undefined;
  const stateGroup = currentState?.state_group ?? issue?.state?.state_group;
  const stateColor =
    currentState?.color ??
    issue?.state?.color ??
    STATE_GROUP_DEFAULT_COLORS[stateGroup ?? "unstarted"] ??
    "#64748b";
  const overdue = issue ? isDateOverdue(issue.due_date, stateGroup) : false;
  const linkedLabelIds = new Set((issue?.labels ?? []).map((l) => l.id));
  const linkedCycleIds = new Set(issue?.cycle_ids ?? []);
  const linkedModuleIds = new Set(issue?.module_ids ?? []);
  const subIssues = issue?.sub_issues ?? [];
  const attachments = issue?.attachments ?? [];
  const completedSubIssues = subIssues.filter((s) => s.state?.state_group === "completed").length;

  return (
    <>
      <Drawer
        open={isOpen}
        onClose={handleDrawerRequestClose}
        side="right"
        size="full"
        mobilePlacement="side"
        swipeToClose
        ariaLabel={issue ? `${issue.identifier} ${issue.title}` : t("issues:drawer.dialogAriaFallback")}
        className="sm:max-w-[920px]"
        bodyClassName="flex flex-col lg:flex-row lg:overflow-hidden"
        header={
          <header
            data-drawer-handle
            className="flex items-center justify-between gap-2 sm:gap-3 border-b border-subtle bg-layer-1 px-3 sm:px-4 pt-[max(0.625rem,env(safe-area-inset-top))] pb-2.5 shrink-0"
          >
            <div className="flex items-center gap-2 min-w-0">
              {issue?.parent_id && onSelectIssue && (
                <button
                  type="button"
                  onClick={() => onSelectIssue(issue.parent_id!)}
                  className="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-11 font-medium text-tertiary hover:text-primary hover:bg-layer-2 transition-colors shrink-0"
                  title={t("issues:drawer.openParent")}
                >
                  <GitBranch className="h-3 w-3" />
                  {t("issues:drawer.parentButton")}
                </button>
              )}
              {issue ? (
                <button
                  type="button"
                  onClick={() => void handleCopy("id")}
                  className="inline-flex items-center gap-1.5 rounded-md bg-layer-2 border border-subtle px-2 h-7 sm:h-6 font-mono text-12 font-semibold text-primary hover:bg-layer-2-hover transition-colors"
                  title={t("issues:drawer.copyIdentifier")}
                >
                  <StateGroupIcon group={stateGroup} color={stateColor} className="h-3.5 w-3.5" />
                  <span>{issue.identifier}</span>
                  {copiedState === "id" ? (
                    <Check className="h-3 w-3 text-success-primary" />
                  ) : (
                    <Copy className="h-3 w-3 text-icon-tertiary" />
                  )}
                </button>
              ) : (
                <Skeleton rounded="md" className="h-6 w-20" />
              )}
              {!canWrite && issue && (
                <Badge variant="neutral" size="sm">
                  {t("issues:drawer.readOnly")}
                </Badge>
              )}
              {updateMutation.isPending && (
                <span className="inline-flex items-center gap-1 text-11 text-tertiary">
                  <Spinner size="xs" /> {t("issues:drawer.saving")}
                </span>
              )}
            </div>

            <div className="flex items-center gap-1 shrink-0">
              {issue && (
                <IssueWatchButton
                  workspaceId={wsId}
                  projectId={projId}
                  issueId={issue.id}
                />
              )}
              {issue && (
                <Button
                  variant="ghost"
                  size="icon"
                  onClick={() => void handleCopy("link")}
                  title={copiedState === "link" ? t("issues:drawer.copiedLink") : t("issues:drawer.copyDeepLink")}
                  aria-label={t("issues:drawer.copyDeepLink")}
                >
                  {copiedState === "link" ? (
                    <Check className="h-4 w-4 text-success-primary" />
                  ) : (
                    <Link2 className="h-4 w-4" />
                  )}
                </Button>
              )}
              {canWrite && issue && (
                <Button
                  variant="ghost"
                  size="icon"
                  onClick={() => setConfirmDeleteOpen(true)}
                  title={t("issues:drawer.deleteIssue")}
                  aria-label={t("issues:drawer.deleteIssue")}
                  className="hover:text-danger-primary hover:bg-danger-subtle"
                >
                  <Trash2 className="h-4 w-4" />
                </Button>
              )}
              <Button
                variant="ghost"
                size="icon"
                onClick={onClose}
                title={t("issues:drawer.closeEsc")}
                aria-label={t("issues:drawer.closeDrawer")}
              >
                <X className="h-4 w-4" />
              </Button>
            </div>
          </header>
        }
      >
        {/* Action Error Banner */}
        {actionError && (
          <div className="flex items-center justify-between gap-2 bg-danger-subtle border-b border-danger-subtle px-4 py-2 text-12 text-danger-primary shrink-0">
            <span>{actionError}</span>
            <button
              type="button"
              onClick={() => setActionError("")}
              className="p-0.5 hover:opacity-75"
              aria-label={t("issues:drawer.dismissError")}
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        {/* Body */}
        {issueQuery.isLoading ? (
          <div className="flex flex-1 flex-col lg:flex-row min-h-0">
            <div className="lg:flex-1 px-4 py-5 sm:px-5 space-y-6">
              <Skeleton rounded="md" className="h-7 w-3/4" />
              <div className="space-y-2.5">
                <Skeleton rounded="sm" className="h-3.5 w-20" />
                <SkeletonText lines={4} />
              </div>
              <div className="space-y-2.5 border-t border-subtle pt-5">
                <Skeleton rounded="sm" className="h-3.5 w-24" />
                <Skeleton rounded="md" className="h-10 w-full" />
              </div>
            </div>
            <div className="w-full lg:w-[276px] lg:min-w-[276px] border-t lg:border-t-0 lg:border-l border-subtle bg-layer-1/60 p-4 space-y-4">
              <Skeleton rounded="sm" className="h-3 w-16" />
              {Array.from({ length: 6 }).map((_, i) => (
                <div key={i} className="grid grid-cols-[88px_1fr] items-center gap-2">
                  <Skeleton rounded="sm" className="h-3.5 w-14" />
                  <Skeleton rounded="md" className="h-8 w-full" />
                </div>
              ))}
            </div>
          </div>
        ) : issueQuery.isError || !issue ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-3 p-8 text-center">
            <p className="text-14 font-medium text-primary">{t("issues:drawer.loadErrorTitle")}</p>
            <p className="text-12 text-secondary">
              {issueQuery.error instanceof ApiError
                ? issueQuery.error.message
                : t("issues:drawer.loadErrorFallback")}
            </p>
            <Button variant="secondary" size="sm" onClick={onClose}>
              {t("issues:drawer.close")}
            </Button>
          </div>
        ) : (
          <div className="flex flex-1 flex-col lg:flex-row min-h-0">
            {/* Left Main Content Pane */}
            <div className="lg:flex-1 lg:overflow-y-auto scrollbar-sm px-4 py-4 sm:px-5 sm:py-5 space-y-5 sm:space-y-6 min-w-0 shrink-0 lg:shrink">
              {/* Title */}
              <div>
                {canWrite && editingTitle ? (
                  <input
                    type="text"
                    value={titleDraft}
                    onChange={(e) => setTitleDraft(e.target.value)}
                    onBlur={commitTitle}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") {
                        e.preventDefault();
                        commitTitle();
                      } else if (e.key === "Escape") {
                        setTitleDraft(issue.title);
                        setEditingTitle(false);
                      }
                    }}
                    autoFocus
                    className="w-full rounded-md bg-canvas border border-accent-strong px-2.5 py-1.5 text-20 font-semibold text-primary outline-none ring-2 ring-accent-subtle"
                  />
                ) : (
                  <h2
                    onClick={() => {
                      if (canWrite) setEditingTitle(true);
                    }}
                    className={cn(
                      "text-20 font-semibold text-primary leading-snug break-words rounded-md px-1 -mx-1 py-0.5 transition-colors",
                      canWrite && "hover:bg-layer-1 cursor-text"
                    )}
                    title={canWrite ? t("issues:drawer.clickToEditTitle") : undefined}
                  >
                    {issue.title}
                  </h2>
                )}
              </div>

              {/* Description (Markdown Edit / Preview) */}
              <section className="space-y-2">
                <div className="flex items-center justify-between gap-2">
                  <h3 className="text-12 font-semibold uppercase tracking-wide text-tertiary">
                    {t("issues:drawer.descriptionHeading")}
                  </h3>
                  {canWrite && !editingDesc && (
                    <Button
                      variant="ghost"
                      size="xs"
                      onClick={() => {
                        setDescDraft(issue.description ?? "");
                        setDescMode("edit");
                        setEditingDesc(true);
                      }}
                    >
                      <Pencil className="h-3 w-3" /> {t("issues:drawer.edit")}
                    </Button>
                  )}
                  {canWrite && editingDesc && (
                    <div className="inline-flex items-center rounded-md border border-subtle bg-layer-1 p-0.5">
                      <button
                        type="button"
                        onClick={() => setDescMode("edit")}
                        className={cn(
                          "inline-flex items-center gap-1 rounded px-2 py-0.5 text-11 font-medium transition-colors",
                          descMode === "edit"
                            ? "bg-surface-1 text-primary shadow-raised-100"
                            : "text-tertiary hover:text-primary"
                        )}
                      >
                        <Pencil className="h-3 w-3" /> {t("issues:drawer.edit")}
                      </button>
                      <button
                        type="button"
                        onClick={() => setDescMode("preview")}
                        className={cn(
                          "inline-flex items-center gap-1 rounded px-2 py-0.5 text-11 font-medium transition-colors",
                          descMode === "preview"
                            ? "bg-surface-1 text-primary shadow-raised-100"
                            : "text-tertiary hover:text-primary"
                        )}
                      >
                        <Eye className="h-3 w-3" /> {t("issues:drawer.preview")}
                      </button>
                    </div>
                  )}
                </div>

                {editingDesc && canWrite ? (
                  <div className="space-y-2">
                    {descMode === "edit" ? (
                      <textarea
                        rows={7}
                        value={descDraft}
                        onChange={(e) => setDescDraft(e.target.value)}
                        onKeyDown={(e) => {
                          if ((e.metaKey || e.ctrlKey) && e.key === "Enter" && !e.nativeEvent.isComposing) {
                            e.preventDefault();
                            commitDescription();
                          }
                        }}
                        placeholder={t("issues:drawer.descriptionPlaceholder")}
                        autoFocus
                        className="w-full rounded-lg bg-canvas border border-subtle px-3 py-2.5 text-13 text-primary placeholder:text-placeholder outline-none resize-y focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
                      />
                    ) : (
                      <div className="min-h-[140px] rounded-lg border border-subtle bg-layer-1 px-4 py-3">
                        {descDraft.trim() ? (
                          <div className="if-prose">
                            <ReactMarkdown remarkPlugins={[remarkGfm]}>{descDraft}</ReactMarkdown>
                          </div>
                        ) : (
                          <p className="text-12 text-tertiary italic">{t("issues:drawer.nothingToPreview")}</p>
                        )}
                      </div>
                    )}
                    <div className="flex items-center justify-end gap-1.5">
                        <Button
                          variant="ghost"
                          size="xs"
                          onClick={() => {
                            setDescDraft(issue.description ?? "");
                            setEditingDesc(false);
                          }}
                        >
                          {t("issues:drawer.cancel")}
                        </Button>
                        <Button
                          variant="primary"
                          size="xs"
                          loading={updateMutation.isPending}
                          onClick={commitDescription}
                        >
                          {t("issues:drawer.save")}
                        </Button>
                    </div>
                  </div>
                ) : (
                  <div
                    onClick={() => {
                      if (canWrite) {
                        setDescDraft(issue.description ?? "");
                        setDescMode("edit");
                        setEditingDesc(true);
                      }
                    }}
                    className={cn(
                      "rounded-lg border border-transparent px-2 -mx-2 py-1.5 transition-colors",
                      canWrite && "hover:bg-layer-1 hover:border-subtle cursor-text"
                    )}
                  >
                    {issue.description?.trim() ? (
                      <div className="if-prose">
                        <ReactMarkdown remarkPlugins={[remarkGfm]}>
                          {issue.description}
                        </ReactMarkdown>
                      </div>
                    ) : (
                      <p className="text-13 text-placeholder italic">
                        {canWrite ? t("issues:drawer.clickToAddDescription") : t("issues:drawer.noDescription")}
                      </p>
                    )}
                  </div>
                )}
              </section>

              {/* Sub-issues Summary */}
              <section className="space-y-2 border-t border-subtle pt-5">
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <GitBranch className="h-3.5 w-3.5 text-icon-tertiary" />
                    <h3 className="text-12 font-semibold uppercase tracking-wide text-tertiary">
                      {t("issues:drawer.subIssuesHeading")}
                    </h3>
                    <span className="rounded-full bg-layer-2 border border-subtle px-1.5 h-5 inline-flex items-center text-11 font-medium text-secondary tabular-nums">
                      {subIssues.length > 0
                        ? `${completedSubIssues}/${subIssues.length}`
                        : "0"}
                    </span>
                  </div>
                  {canWrite && onRequestCreateSubIssue && (
                    <Button
                      variant="ghost"
                      size="xs"
                      onClick={() => onRequestCreateSubIssue(issue.id, issue.identifier)}
                    >
                      <Plus className="h-3 w-3" /> {t("issues:drawer.addSubIssue")}
                    </Button>
                  )}
                </div>

                {subIssues.length > 0 ? (
                  <div className="rounded-lg border border-subtle divide-y divide-subtle/70 bg-layer-1/50 overflow-hidden">
                    {subIssues.map((sub) => (
                      <button
                        key={sub.id}
                        type="button"
                        onClick={() => onSelectIssue?.(sub.id)}
                        className="flex w-full items-center gap-2.5 px-3 py-2 text-left hover:bg-layer-1 transition-colors"
                      >
                        <StateGroupIcon
                          group={sub.state?.state_group}
                          color={sub.state?.color}
                        />
                        <span className="font-mono text-11 text-tertiary shrink-0">
                          {sub.identifier}
                        </span>
                        <span className="text-13 text-primary truncate flex-1">{sub.title}</span>
                        <PriorityIcon priority={sub.priority} />
                        {sub.assignee && (
                          <Avatar
                            name={sub.assignee.name}
                            color={sub.assignee.avatar_color}
                            src={sub.assignee.avatar_url}
                            size="xs"
                          />
                        )}
                      </button>
                    ))}
                  </div>
                ) : (
                  <p className="text-12 text-tertiary">{t("issues:drawer.noSubIssues")}</p>
                )}
              </section>

              {/* Checklist Section */}
              <div className="border-t border-subtle pt-5">
                <IssueChecklistPanel
                  workspaceId={wsId}
                  projectId={projId}
                  issueId={issue.id}
                  canWrite={canWrite}
                />
              </div>

              {/* Relations Section */}
              <div className="border-t border-subtle pt-5">
                {inRouter ? (
                  <IssueRelationsRouterSection
                    wsId={wsId}
                    projId={projId}
                    issueId={issue.id}
                    canWrite={canWrite}
                    onSelectIssue={onSelectIssue}
                  />
                ) : (
                  <IssueRelationsPanel
                    workspaceId={wsId}
                    projectId={projId}
                    issueId={issue.id}
                    canWrite={canWrite}
                    onNavigateIssue={(targetProjId, targetIssueId) => {
                      if (targetProjId === projId && onSelectIssue) {
                        onSelectIssue(targetIssueId);
                      }
                    }}
                  />
                )}
              </div>

              {/* Attachments Section (above secondary metadata so mockups stay visible) */}
              <section
                className="space-y-2.5 border-t border-subtle pt-5"
                onDragOver={(e) => {
                  if (!canWrite) return;
                  e.preventDefault();
                  setIsDraggingFile(true);
                }}
                onDragLeave={() => setIsDraggingFile(false)}
                onDrop={handleDrop}
              >
                <div className="flex items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <Paperclip className="h-3.5 w-3.5 text-icon-tertiary" />
                    <h3 className="text-12 font-semibold uppercase tracking-wide text-tertiary">
                      {t("issues:drawer.attachmentsHeading")}
                    </h3>
                    <span className="rounded-full bg-layer-2 border border-subtle px-1.5 h-5 inline-flex items-center text-11 font-medium text-secondary tabular-nums">
                      {attachments.length}
                    </span>
                  </div>
                  {canWrite && (
                    <>
                      <input
                        ref={fileInputRef}
                        type="file"
                        multiple
                        className="hidden"
                        onChange={(e) => {
                          handleFilesSelected(e.target.files);
                          e.target.value = "";
                        }}
                      />
                      <Button
                        variant="ghost"
                        size="xs"
                        loading={uploadMutation.isPending}
                        onClick={() => fileInputRef.current?.click()}
                      >
                        <Upload className="h-3 w-3" /> {t("issues:drawer.upload")}
                      </Button>
                    </>
                  )}
                </div>

                {isDraggingFile && canWrite && (
                  <div className="rounded-lg border-2 border-dashed border-accent-strong bg-accent-subtle/40 px-4 py-6 text-center text-12 font-medium text-accent-primary">
                    {t("issues:drawer.dropFilesHere")}
                  </div>
                )}

                {attachments.length > 0 ? (
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-2.5">
                    {attachments.map((att) => {
                      const isImage = isSafeInlineImageType(att.content_type);
                      return (
                        <div
                          key={att.id}
                          className="rounded-lg border border-subtle bg-layer-1 p-2.5 space-y-2"
                        >
                          {isImage && (
                            <AttachmentImagePreview wsId={wsId} attachment={att} />
                          )}
                          <div className="flex items-center gap-2 min-w-0">
                            <FileText className="h-4 w-4 text-icon-tertiary shrink-0" />
                            <div className="min-w-0 flex-1">
                              <p
                                className="text-12 font-medium text-primary truncate"
                                title={att.filename}
                              >
                                {att.filename}
                              </p>
                              <p className="text-10 text-tertiary">
                                {formatFileSize(att.size_bytes)} ·{" "}
                                {formatRelativeTime(att.created_at)}
                              </p>
                            </div>
                            <div className="flex items-center gap-0.5 shrink-0">
                              <button
                                type="button"
                                onClick={() => void handleDownloadAttachment(att)}
                                className="rounded p-1 text-icon-tertiary hover:text-icon-primary hover:bg-layer-2 transition-colors"
                                title={t("issues:drawer.download")}
                                aria-label={t("issues:drawer.downloadAria", { filename: att.filename })}
                              >
                                <Download className="h-3.5 w-3.5" />
                              </button>
                              {canWrite && (
                                <button
                                  type="button"
                                  onClick={() => deleteAttachmentMutation.mutate(att.id)}
                                  disabled={deleteAttachmentMutation.isPending}
                                  className="rounded p-1 text-icon-tertiary hover:text-danger-primary hover:bg-danger-subtle transition-colors"
                                  title={t("issues:drawer.deleteAttachment")}
                                  aria-label={t("issues:drawer.deleteAria", { filename: att.filename })}
                                >
                                  <Trash2 className="h-3.5 w-3.5" />
                                </button>
                              )}
                            </div>
                          </div>
                        </div>
                      );
                    })}
                  </div>
                ) : (
                  <p className="text-12 text-tertiary">
                    {canWrite
                      ? t("issues:drawer.noAttachmentsEditable")
                      : t("issues:drawer.noAttachmentsReadonly")}
                  </p>
                )}
              </section>

              {/* Custom Fields Section */}
              <div className="border-t border-subtle pt-5">
                <IssueCustomFieldsPanel
                  workspaceId={wsId}
                  projectId={projId}
                  issueId={issue.id}
                  readOnly={!canWrite}
                />
              </div>

              {/* Time Logs Section (collapsed by default to keep comments/attachments visible) */}
              <div className="border-t border-subtle pt-5">
                <button
                  type="button"
                  onClick={() => setTimeLogsExpanded((prev) => !prev)}
                  aria-expanded={timeLogsExpanded}
                  className="flex w-full items-center justify-between gap-2 text-left rounded-md py-1 hover:bg-layer-1 transition-colors px-1 -mx-1"
                >
                  <span className="inline-flex items-center gap-1.5 text-12 font-semibold uppercase tracking-wide text-tertiary">
                    {timeLogsExpanded ? (
                      <ChevronDown className="h-3.5 w-3.5 text-icon-tertiary" />
                    ) : (
                      <ChevronRight className="h-3.5 w-3.5 text-icon-tertiary" />
                    )}
                    <Clock className="h-3.5 w-3.5 text-icon-tertiary" />
                    <span>{tPlanner("timeLogs.title")}</span>
                  </span>
                  {totalLoggedMinutes > 0 && (
                    <span className="rounded-full bg-layer-2 border border-subtle px-1.5 h-5 inline-flex items-center text-11 font-medium text-secondary tabular-nums">
                      {tPlanner("timeLogs.total", { value: formatMinutes(totalLoggedMinutes, tPlanner) })}
                    </span>
                  )}
                </button>
                {timeLogsExpanded && (
                  <div className="mt-3">
                    <IssueTimeLogsPanel
                      workspaceId={wsId}
                      projectId={projId}
                      issueId={issue.id}
                      canWrite={canWrite}
                    />
                  </div>
                )}
              </div>

              {/* Linked Infrastructure Entities Section */}
              <div className="border-t border-subtle pt-5">
                <IssueEntityLinksPanel
                  wsId={wsId}
                  projId={projId}
                  issueId={issue.id}
                  canWrite={canWrite}
                />
              </div>

              {/* Git Links Section */}
              <div className="border-t border-subtle pt-5">
                <IssueGitLinksPanel
                  workspaceId={wsId}
                  projectId={projId}
                  issueId={issue.id}
                  readOnly={!canWrite}
                />
              </div>

              {/* Optional AI Actions */}
              <div className="flex items-center justify-end">
                <AiAssistActions
                  wsId={wsId}
                  mode="actions"
                  projectId={projId}
                  issueId={issue.id}
                  text={issue.description ?? ""}
                  hideWhenDisabled
                />
              </div>

              {/* Comments & Activity Tabs */}
              <section className="space-y-4 border-t border-subtle pt-5">
                <div className="flex items-center gap-4 border-b border-subtle">
                  <button
                    type="button"
                    onClick={() => setActiveTab("comments")}
                    className={cn(
                      "inline-flex items-center gap-1.5 border-b-2 pb-2 text-12 font-semibold transition-colors -mb-px",
                      activeTab === "comments"
                        ? "border-accent-primary text-primary"
                        : "border-transparent text-tertiary hover:text-primary"
                    )}
                  >
                    <MessageSquare className="h-3.5 w-3.5" />
                    {t("issues:drawer.commentsTab")}
                    <span className="rounded-full bg-layer-2 px-1.5 text-10 text-secondary tabular-nums">
                      {comments.length}
                    </span>
                  </button>
                  <button
                    type="button"
                    onClick={() => setActiveTab("activity")}
                    className={cn(
                      "inline-flex items-center gap-1.5 border-b-2 pb-2 text-12 font-semibold transition-colors -mb-px",
                      activeTab === "activity"
                        ? "border-accent-primary text-primary"
                        : "border-transparent text-tertiary hover:text-primary"
                    )}
                  >
                    <Activity className="h-3.5 w-3.5" />
                    {t("issues:drawer.activityTab")}
                    <span className="rounded-full bg-layer-2 px-1.5 text-10 text-secondary tabular-nums">
                      {activities.length}
                    </span>
                  </button>
                </div>

                {activeTab === "comments" ? (
                  <div key="comments" className="if-tab-enter space-y-4">
                    {commentsQuery.isLoading ? (
                      <div className="py-4 flex justify-center">
                        <Spinner size="sm" />
                      </div>
                    ) : comments.length === 0 ? (
                      <p className="text-12 text-tertiary">{t("issues:drawer.noComments")}</p>
                    ) : (
                      <div className="space-y-3">
                        {comments.map((comment) => {
                          const canModify =
                            user?.id === comment.author_id || canAdmin;
                          const isEditing = editingCommentId === comment.id;

                          return (
                            <div
                              key={comment.id}
                              className="rounded-lg border border-subtle bg-layer-1/60 p-3 space-y-2"
                            >
                              <div className="flex items-center justify-between gap-2">
                                <div className="flex items-center gap-2 min-w-0">
                                  <Avatar
                                    name={comment.author?.name || t("issues:drawer.userFallback")}
                                    color={comment.author?.avatar_color}
                                    src={comment.author?.avatar_url}
                                    size="sm"
                                  />
                                  <span className="text-12 font-semibold text-primary truncate">
                                    {comment.author?.name || t("common:labels.unknown")}
                                  </span>
                                  <span className="text-11 text-tertiary whitespace-nowrap">
                                    {formatRelativeTime(comment.created_at)}
                                  </span>
                                </div>
                                {canModify && !isEditing && (
                                  <div className="flex items-center gap-1 shrink-0">
                                    <button
                                      type="button"
                                      onClick={() => {
                                        setEditingCommentId(comment.id);
                                        setEditingCommentBody(comment.body);
                                      }}
                                      className="rounded p-1 text-icon-tertiary hover:text-icon-primary hover:bg-layer-2"
                                      title={t("issues:drawer.editComment")}
                                      aria-label={t("issues:drawer.editComment")}
                                    >
                                      <Pencil className="h-3 w-3" />
                                    </button>
                                    <button
                                      type="button"
                                      onClick={() => deleteCommentMutation.mutate(comment.id)}
                                      className="rounded p-1 text-icon-tertiary hover:text-danger-primary hover:bg-danger-subtle"
                                      title={t("issues:drawer.deleteComment")}
                                      aria-label={t("issues:drawer.deleteComment")}
                                    >
                                      <Trash2 className="h-3 w-3" />
                                    </button>
                                  </div>
                                )}
                              </div>

                              {isEditing ? (
                                <div className="space-y-2">
                                  <textarea
                                    rows={3}
                                    value={editingCommentBody}
                                    onChange={(e) => setEditingCommentBody(e.target.value)}
                                    onKeyDown={(e) => {
                                      if (
                                        (e.metaKey || e.ctrlKey) &&
                                        e.key === "Enter" &&
                                        !e.nativeEvent.isComposing
                                      ) {
                                        e.preventDefault();
                                        const trimmed = editingCommentBody.trim();
                                        if (trimmed && !editCommentMutation.isPending) {
                                          editCommentMutation.mutate({
                                            commentId: comment.id,
                                            body: trimmed,
                                          });
                                        }
                                      }
                                    }}
                                    autoFocus
                                    className="w-full rounded-md bg-surface-1 border border-subtle px-2.5 py-2 text-13 text-primary outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
                                  />
                                  <div className="flex justify-end gap-1.5">
                                    <Button
                                      variant="ghost"
                                      size="xs"
                                      onClick={() => {
                                        setEditingCommentId(null);
                                        setEditingCommentBody("");
                                      }}
                                    >
                                      {t("issues:drawer.cancel")}
                                    </Button>
                                    <Button
                                      variant="primary"
                                      size="xs"
                                      loading={editCommentMutation.isPending}
                                      disabled={!editingCommentBody.trim()}
                                      onClick={() =>
                                        editCommentMutation.mutate({
                                          commentId: comment.id,
                                          body: editingCommentBody.trim(),
                                        })
                                      }
                                    >
                                      {t("issues:drawer.save")}
                                    </Button>
                                  </div>
                                </div>
                              ) : (
                                <div className="if-prose pl-7">
                                  <ReactMarkdown remarkPlugins={[remarkGfm]}>
                                    {comment.body}
                                  </ReactMarkdown>
                                </div>
                              )}
                              <div className="mt-2 pl-7">
                                <CommentReactionsBar
                                  workspaceId={wsId}
                                  projectId={projId}
                                  issueId={issue.id}
                                  commentId={comment.id}
                                  readOnly={!canWrite}
                                />
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    )}

                    {/* New Comment Composer */}
                    {canWrite && (
                      <div className="rounded-lg border border-subtle bg-canvas p-2.5 space-y-2">
                        <div className="flex items-center justify-between">
                          <span className="text-11 font-medium text-tertiary">
                            {t("issues:drawer.addCommentLabel")}
                          </span>
                          <div className="inline-flex items-center rounded border border-subtle bg-layer-1 p-0.5">
                            <button
                              type="button"
                              onClick={() => setCommentMode("edit")}
                              className={cn(
                                "rounded px-1.5 py-0.5 text-10 font-medium",
                                commentMode === "edit"
                                  ? "bg-surface-1 text-primary shadow-raised-100"
                                  : "text-tertiary hover:text-primary"
                              )}
                            >
                              {t("issues:drawer.write")}
                            </button>
                            <button
                              type="button"
                              onClick={() => setCommentMode("preview")}
                              className={cn(
                                "rounded px-1.5 py-0.5 text-10 font-medium",
                                commentMode === "preview"
                                  ? "bg-surface-1 text-primary shadow-raised-100"
                                  : "text-tertiary hover:text-primary"
                              )}
                            >
                              {t("issues:drawer.preview")}
                            </button>
                          </div>
                        </div>

                        {commentMode === "edit" ? (
                          <textarea
                            rows={3}
                            value={commentDraft}
                            onChange={(e) => setCommentDraft(e.target.value)}
                            onKeyDown={(e) => {
                              if (
                                (e.metaKey || e.ctrlKey) &&
                                e.key === "Enter" &&
                                !e.nativeEvent.isComposing
                              ) {
                                e.preventDefault();
                                if (commentDraft.trim() && !addCommentMutation.isPending) {
                                  addCommentMutation.mutate(commentDraft.trim());
                                }
                              }
                            }}
                            placeholder={t("issues:drawer.commentPlaceholder")}
                            className="w-full rounded-md bg-surface-1 border border-subtle px-2.5 py-2 text-13 text-primary placeholder:text-placeholder outline-none resize-y focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle"
                          />
                        ) : (
                          <div className="min-h-[76px] rounded-md border border-subtle bg-surface-1 px-3 py-2">
                            {commentDraft.trim() ? (
                              <div className="if-prose">
                                <ReactMarkdown remarkPlugins={[remarkGfm]}>
                                  {commentDraft}
                                </ReactMarkdown>
                              </div>
                            ) : (
                              <p className="text-12 text-tertiary italic">{t("issues:drawer.nothingToPreview")}</p>
                            )}
                          </div>
                        )}

                        <div className="flex justify-end">
                          <Button
                            variant="primary"
                            size="sm"
                            loading={addCommentMutation.isPending}
                            disabled={!commentDraft.trim()}
                            onClick={() => addCommentMutation.mutate(commentDraft.trim())}
                          >
                            <Send className="h-3.5 w-3.5" /> {t("issues:drawer.commentSubmit")}
                          </Button>
                        </div>
                      </div>
                    )}
                  </div>
                ) : (
                  <div key="activity" className="if-tab-enter">
                    {activitiesQuery.isLoading ? (
                      <div className="py-4 flex justify-center">
                        <Spinner size="sm" />
                      </div>
                    ) : activities.length === 0 ? (
                      <p className="text-12 text-tertiary">{t("issues:drawer.noActivity")}</p>
                    ) : (
                      <div className="divide-y divide-subtle/60">
                        {activities.map((act) => (
                          <ActivityRow
                            key={act.id}
                            activity={act}
                            stateMap={stateMap}
                            memberMap={memberMap}
                          />
                        ))}
                      </div>
                    )}
                  </div>
                )}
              </section>
            </div>

            {/* Right Properties Sidebar */}
            <aside className="w-full lg:w-[276px] lg:min-w-[276px] border-t lg:border-t-0 lg:border-l border-subtle bg-layer-1/60 lg:overflow-y-auto scrollbar-sm p-4 pb-[max(1.5rem,env(safe-area-inset-bottom))] lg:pb-4 space-y-4 shrink-0">
              <h3 className="text-11 font-semibold uppercase tracking-wide text-tertiary">
                {t("issues:drawer.propertiesHeading")}
              </h3>

              {/* State */}
              <div className="grid grid-cols-[88px_1fr] items-center gap-2">
                <span className="text-12 text-secondary">{t("issues:drawer.stateLabel")}</span>
                {canWrite ? (
                  <div className="relative flex h-8 items-center gap-1.5 rounded-md border border-subtle bg-surface-1 px-2 transition-colors hover:bg-layer-1 focus-within:border-accent-strong focus-within:ring-2 focus-within:ring-accent-subtle">
                    <span className="shrink-0 flex items-center">
                      <StateGroupIcon group={stateGroup} color={stateColor} />
                    </span>
                    <span className="min-w-0 flex-1 truncate text-12 font-medium text-primary">
                      {currentState?.name ?? issue.state?.name ?? "—"}
                    </span>
                    <ChevronDown
                      className="h-3.5 w-3.5 shrink-0 text-icon-tertiary"
                      aria-hidden="true"
                    />
                    <select
                      aria-label={t("issues:drawer.stateAria")}
                      value={issue.state_id}
                      onChange={(e) => updateMutation.mutate({ state_id: e.target.value })}
                      className="absolute inset-0 h-full w-full cursor-pointer appearance-none bg-surface-1 text-primary opacity-0"
                    >
                      {states.map((s) => (
                        <option key={s.id} value={s.id}>
                          {s.name}
                        </option>
                      ))}
                    </select>
                  </div>
                ) : (
                  <div className="flex items-center gap-1.5 text-12 font-medium text-primary">
                    <StateGroupIcon group={stateGroup} color={stateColor} />
                    <span className="truncate">{currentState?.name ?? issue.state?.name ?? "—"}</span>
                  </div>
                )}
              </div>

              {/* Priority */}
              <div className="grid grid-cols-[88px_1fr] items-center gap-2">
                <span className="text-12 text-secondary">{t("issues:drawer.priorityLabel")}</span>
                {canWrite ? (
                  <div className="relative flex h-8 items-center gap-1.5 rounded-md border border-subtle bg-surface-1 px-2 transition-colors hover:bg-layer-1 focus-within:border-accent-strong focus-within:ring-2 focus-within:ring-accent-subtle">
                    <span className="shrink-0 flex items-center">
                      <PriorityIcon priority={issue.priority} />
                    </span>
                    <span className="min-w-0 flex-1 truncate text-12 font-medium text-primary">
                      {t(getPriorityMeta(issue.priority).labelKey)}
                    </span>
                    <ChevronDown
                      className="h-3.5 w-3.5 shrink-0 text-icon-tertiary"
                      aria-hidden="true"
                    />
                    <select
                      aria-label={t("issues:drawer.priorityAria")}
                      value={issue.priority}
                      onChange={(e) =>
                        updateMutation.mutate({ priority: e.target.value as IssuePriority })
                      }
                      className="absolute inset-0 h-full w-full cursor-pointer appearance-none bg-surface-1 text-primary opacity-0"
                    >
                      {PRIORITY_OPTIONS.map((p) => (
                        <option key={p.value} value={p.value}>
                          {t(p.labelKey)}
                        </option>
                      ))}
                    </select>
                  </div>
                ) : (
                  <div className="flex items-center gap-1.5 text-12 font-medium text-primary">
                    <PriorityIcon priority={issue.priority} />
                    <span>{t(getPriorityMeta(issue.priority).labelKey)}</span>
                  </div>
                )}
              </div>

              {/* Assignee */}
              <div className="grid grid-cols-[88px_1fr] items-center gap-2">
                <span className="text-12 text-secondary">{t("issues:drawer.assigneeLabel")}</span>
                {canWrite ? (
                  <div className="relative flex h-8 items-center gap-1.5 rounded-md border border-subtle bg-surface-1 px-2 transition-colors hover:bg-layer-1 focus-within:border-accent-strong focus-within:ring-2 focus-within:ring-accent-subtle">
                    {issue.assignee ? (
                      <span className="shrink-0 flex items-center">
                        <Avatar
                          name={issue.assignee.name}
                          color={issue.assignee.avatar_color}
                          src={issue.assignee.avatar_url}
                          size="xs"
                        />
                      </span>
                    ) : null}
                    <span className="min-w-0 flex-1 truncate text-12 font-medium text-primary">
                      {issue.assignee?.name ??
                        members.find((m) => m.user_id === issue.assignee_id)?.name ??
                        t("issues:drawer.unassigned")}
                    </span>
                    <ChevronDown
                      className="h-3.5 w-3.5 shrink-0 text-icon-tertiary"
                      aria-hidden="true"
                    />
                    <select
                      aria-label={t("issues:drawer.assigneeAria")}
                      value={issue.assignee_id ?? ""}
                      onChange={(e) =>
                        updateMutation.mutate({ assignee_id: e.target.value || null })
                      }
                      className="absolute inset-0 h-full w-full cursor-pointer appearance-none bg-surface-1 text-primary opacity-0"
                    >
                      <option value="">{t("issues:drawer.unassigned")}</option>
                      {members.map((m) => (
                        <option key={m.user_id} value={m.user_id}>
                          {m.name}
                        </option>
                      ))}
                    </select>
                  </div>
                ) : issue.assignee ? (
                  <div className="flex items-center gap-1.5 text-12 font-medium text-primary min-w-0">
                    <Avatar
                      name={issue.assignee.name}
                      color={issue.assignee.avatar_color}
                      src={issue.assignee.avatar_url}
                      size="xs"
                    />
                    <span className="truncate">{issue.assignee.name}</span>
                  </div>
                ) : (
                  <span className="text-12 text-tertiary">{t("issues:drawer.unassigned")}</span>
                )}
              </div>

              {/* Start Date */}
              <div className="grid grid-cols-[88px_1fr] items-center gap-2">
                <span className="text-12 text-secondary">{t("issues:drawer.startDateLabel")}</span>
                {canWrite ? (
                  <input
                    type="date"
                    aria-label={t("issues:drawer.startDateLabel")}
                    value={issue.start_date ?? ""}
                    onChange={(e) =>
                      updateMutation.mutate({ start_date: e.target.value || null })
                    }
                    className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary outline-none focus:border-accent-strong"
                  />
                ) : (
                  <span className="text-12 text-primary">
                    {issue.start_date ? formatDateShort(issue.start_date) : "—"}
                  </span>
                )}
              </div>

              {/* Due Date */}
              <div className="grid grid-cols-[88px_1fr] items-center gap-2">
                <span className="text-12 text-secondary">{t("issues:drawer.dueDateLabel")}</span>
                {canWrite ? (
                  <input
                    type="date"
                    aria-label={t("issues:drawer.dueDateLabel")}
                    value={issue.due_date ?? ""}
                    onChange={(e) =>
                      updateMutation.mutate({ due_date: e.target.value || null })
                    }
                    className={cn(
                      "h-8 w-full rounded-md border bg-surface-1 px-2 text-12 outline-none focus:border-accent-strong",
                      overdue
                        ? "border-danger-strong text-danger-primary"
                        : "border-subtle text-primary"
                    )}
                  />
                ) : (
                  <span
                    className={cn(
                      "inline-flex items-center gap-1 text-12",
                      overdue ? "text-danger-primary font-medium" : "text-primary"
                    )}
                  >
                    {issue.due_date ? (
                      <>
                        <Calendar className="h-3 w-3" />
                        {formatDateShort(issue.due_date)}
                      </>
                    ) : (
                      "—"
                    )}
                  </span>
                )}
              </div>

              {/* Estimate */}
              <div className="grid grid-cols-[88px_1fr] items-center gap-2">
                <span className="text-12 text-secondary">{t("issues:drawer.estimateLabel")}</span>
                {canWrite ? (
                  <input
                    type="number"
                    min={0}
                    step={1}
                    aria-label={t("issues:drawer.estimateLabel")}
                    placeholder={t("issues:drawer.estimatePlaceholder")}
                    value={estimateDraft}
                    onChange={(e) => setEstimateDraft(e.target.value)}
                    onBlur={commitEstimate}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") {
                        e.currentTarget.blur();
                      }
                    }}
                    className="h-8 w-full rounded-md border border-subtle bg-surface-1 px-2 text-12 text-primary placeholder:text-placeholder outline-none focus:border-accent-strong tabular-nums"
                  />
                ) : (
                  <span className="text-12 text-primary tabular-nums">
                    {issue.estimate !== null && issue.estimate !== undefined ? issue.estimate : "—"}
                  </span>
                )}
              </div>

              {/* Labels */}
              <div className="space-y-2 border-t border-subtle pt-3">
                <span className="text-12 font-medium text-secondary block">{t("issues:drawer.labelsLabel")}</span>
                {labels.length === 0 ? (
                  <span className="text-11 text-tertiary">{t("issues:drawer.noLabels")}</span>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {labels.map((label) => {
                      const active = linkedLabelIds.has(label.id);
                      if (!canWrite && !active) return null;
                      return (
                        <LabelChip
                          key={label.id}
                          name={label.name}
                          color={label.color}
                          active={active}
                          onClick={canWrite ? () => handleToggleLabel(label.id) : undefined}
                        />
                      );
                    })}
                    {!canWrite && linkedLabelIds.size === 0 && (
                      <span className="text-11 text-tertiary">{t("issues:drawer.none")}</span>
                    )}
                  </div>
                )}
              </div>

              {/* Cycles */}
              <div className="space-y-2 border-t border-subtle pt-3">
                <span className="inline-flex items-center gap-1.5 text-12 font-medium text-secondary">
                  <RefreshCw className="h-3 w-3 text-icon-tertiary" /> {t("issues:drawer.cyclesLabel")}
                </span>
                {cycles.length === 0 ? (
                  <span className="text-11 text-tertiary block">{t("issues:drawer.noCycles")}</span>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {cycles.map((cycle) => {
                      const linked = linkedCycleIds.has(cycle.id);
                      if (!canWrite && !linked) return null;
                      const cls = cn(
                        "inline-flex items-center gap-1 rounded-full border px-2 h-5 text-11 font-medium transition-colors max-w-full",
                        linked
                          ? "bg-accent-subtle text-accent-primary border-accent-strong"
                          : "bg-surface-1 text-secondary border-subtle",
                        canWrite && "hover:bg-layer-2 cursor-pointer"
                      );
                      return canWrite ? (
                        <button
                          key={cycle.id}
                          type="button"
                          disabled={toggleCycleMutation.isPending}
                          onClick={() =>
                            toggleCycleMutation.mutate({ cycleId: cycle.id, linked })
                          }
                          className={cls}
                        >
                          <span className="truncate">{cycle.name}</span>
                        </button>
                      ) : (
                        <span key={cycle.id} className={cls}>
                          <span className="truncate">{cycle.name}</span>
                        </span>
                      );
                    })}
                    {!canWrite && linkedCycleIds.size === 0 && (
                      <span className="text-11 text-tertiary">{t("issues:drawer.none")}</span>
                    )}
                  </div>
                )}
              </div>

              {/* Modules */}
              <div className="space-y-2 border-t border-subtle pt-3">
                <span className="inline-flex items-center gap-1.5 text-12 font-medium text-secondary">
                  <Layers className="h-3 w-3 text-icon-tertiary" /> {t("issues:drawer.modulesLabel")}
                </span>
                {modules.length === 0 ? (
                  <span className="text-11 text-tertiary block">{t("issues:drawer.noModules")}</span>
                ) : (
                  <div className="flex flex-wrap gap-1.5">
                    {modules.map((mod) => {
                      const linked = linkedModuleIds.has(mod.id);
                      if (!canWrite && !linked) return null;
                      const cls = cn(
                        "inline-flex items-center gap-1 rounded-full border px-2 h-5 text-11 font-medium transition-colors max-w-full",
                        linked
                          ? "bg-accent-subtle text-accent-primary border-accent-strong"
                          : "bg-surface-1 text-secondary border-subtle",
                        canWrite && "hover:bg-layer-2 cursor-pointer"
                      );
                      return canWrite ? (
                        <button
                          key={mod.id}
                          type="button"
                          disabled={toggleModuleMutation.isPending}
                          onClick={() =>
                            toggleModuleMutation.mutate({ moduleId: mod.id, linked })
                          }
                          className={cls}
                        >
                          <span className="truncate">{mod.name}</span>
                        </button>
                      ) : (
                        <span key={mod.id} className={cls}>
                          <span className="truncate">{mod.name}</span>
                        </span>
                      );
                    })}
                    {!canWrite && linkedModuleIds.size === 0 && (
                      <span className="text-11 text-tertiary">{t("issues:drawer.none")}</span>
                    )}
                  </div>
                )}
              </div>

              {/* Footer timestamps */}
              <div className="border-t border-subtle pt-3 space-y-1 text-11 text-tertiary">
                <div className="flex items-center justify-between gap-2">
                  <span>{t("issues:drawer.reporter")}</span>
                  <span className="text-secondary truncate">
                    {memberMap.get(issue.reporter_id)?.name ?? t("common:labels.unknown")}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span>{t("issues:drawer.created")}</span>
                  <span>{formatRelativeTime(issue.created_at)}</span>
                </div>
                <div className="flex items-center justify-between gap-2">
                  <span>{t("issues:drawer.updated")}</span>
                  <span>{formatRelativeTime(issue.updated_at)}</span>
                </div>
              </div>
            </aside>
          </div>
        )}
      </Drawer>

      {/* Delete Confirmation Modal */}
      <Modal
        open={confirmDeleteOpen}
        onClose={() => setConfirmDeleteOpen(false)}
        title={t("issues:drawer.deleteModalTitle")}
        description={
          issue
            ? t("issues:drawer.deleteModalDescription", {
                identifier: issue.identifier,
                title: issue.title,
              })
            : t("issues:drawer.deleteModalDescriptionFallback")
        }
        size="sm"
        footer={
          <>
            <Button
              variant="ghost"
              onClick={() => setConfirmDeleteOpen(false)}
              disabled={deleteMutation.isPending}
            >
              {t("issues:drawer.cancel")}
            </Button>
            <Button
              variant="danger"
              loading={deleteMutation.isPending}
              onClick={() => deleteMutation.mutate()}
            >
              {t("issues:drawer.deleteIssue")}
            </Button>
          </>
        }
      >
        <p className="text-13 text-secondary">
          {t("issues:drawer.deleteModalBody")}
        </p>
      </Modal>
    </>
  );
}
