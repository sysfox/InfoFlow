import { useEffect, useMemo, useRef, useState } from "react";
import { useParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import {
  Archive,
  ChevronLeft,
  Hash,
  ListTodo,
  Lock,
  MessageCircle,
  MessageSquare,
  Paperclip,
  Pin,
  Plus,
  Search,
  Send,
  SmilePlus,
  Trash2,
  X,
} from "lucide-react";
import {
  Avatar,
  Badge,
  Button,
  EmptyState,
  Input,
  Modal,
  SkeletonRow,
  cn,
} from "../../components/ui";
import { useAuth } from "../../hooks/useAuth";
import { formatRelativeTime } from "../../i18n/format";
import {
  channelKeys,
  createChannel,
  createDirectMessage,
  createMessage,
  createTaskFromMessage,
  deleteChannel,
  deleteMessage,
  fetchChannels,
  fetchMessages,
  fetchWorkspace,
  fetchWorkspaceMembers,
  fetchWorkspaceProjects,
  setMessagePin,
  toggleMessageReaction,
  updateChannel,
  updateMessage,
  uploadChannelAttachment,
  useChannelsT,
} from "./api";
import type { ChannelMessage } from "./types";
import { ChannelMarkdown } from "./ChannelMarkdown";

const QUICK_EMOJIS = ["👍", "❤️", "🎉", "👀", "🚀"];

export function ChannelsPage() {
  const { wsId } = useParams<{ wsId: string }>();
  const t = useChannelsT();
  const { t: tCommon } = useTranslation("common");
  const queryClient = useQueryClient();
  const { user } = useAuth();

  const [showArchived, setShowArchived] = useState(false);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [pinnedOnly, setPinnedOnly] = useState(false);
  const [searchQuery, setSearchQuery] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [taskModalOpen, setTaskModalOpen] = useState(false);
  const [taskProjectId, setTaskProjectId] = useState("");
  const [taskTitle, setTaskTitle] = useState("");
  const [taskDescription, setTaskDescription] = useState("");
  const [taskNotice, setTaskNotice] = useState<string | null>(null);
  const [threadParent, setThreadParent] = useState<ChannelMessage | null>(null);
  const [createOpen, setCreateOpen] = useState(false);
  const [dmOpen, setDmOpen] = useState(false);
  const [mobileView, setMobileView] = useState<"list" | "chat">("list");
  const messagesEndRef = useRef<HTMLDivElement | null>(null);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [isPrivate, setIsPrivate] = useState(false);

  const [composer, setComposer] = useState("");
  const [composerCursor, setComposerCursor] = useState(0);
  const [mentionIndex, setMentionIndex] = useState(0);
  const [mentionDismissedAt, setMentionDismissedAt] = useState<number | null>(null);
  const composerRef = useRef<HTMLTextAreaElement | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const [uploadingFile, setUploadingFile] = useState(false);
  const [isDraggingFile, setIsDraggingFile] = useState(false);
  const [replyComposer, setReplyComposer] = useState("");
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editingBody, setEditingBody] = useState("");
  const [emojiMenuId, setEmojiMenuId] = useState<string | null>(null);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);

  const workspaceQuery = useQuery({
    queryKey: ["workspace", wsId],
    queryFn: () => fetchWorkspace(wsId!),
    enabled: Boolean(wsId),
    staleTime: 60_000,
  });
  const wsRole = workspaceQuery.data?.role;
  const isManager = wsRole === "owner" || wsRole === "admin";
  const canWrite = Boolean(wsRole) && wsRole !== "guest";

  const membersQuery = useQuery({
    queryKey: channelKeys.members(wsId ?? ""),
    queryFn: () => fetchWorkspaceMembers(wsId!),
    enabled: Boolean(wsId && canWrite),
    staleTime: 60_000,
  });

  const mentionTrigger = useMemo(() => {
    const before = composer.slice(0, composerCursor);
    const match = /(^|[\s([{"'])@([^\s@]*)$/.exec(before);
    if (!match) return null;
    const start = match.index + (match[1]?.length ?? 0);
    if (mentionDismissedAt === start) return null;
    return { start, end: composerCursor, query: (match[2] ?? "").toLowerCase() };
  }, [composer, composerCursor, mentionDismissedAt]);

  const mentionCandidates = useMemo(() => {
    if (!mentionTrigger) return [];
    const items: Array<{ id: string; handle: string; label: string; sub?: string; color?: string }> = [];
    if (isManager && "all".startsWith(mentionTrigger.query)) {
      items.push({ id: "__all__", handle: "all", label: "@all", sub: t("mentionAll") });
    }
    const q = mentionTrigger.query;
    for (const m of membersQuery.data ?? []) {
      const uid = m.user?.id ?? m.user_id ?? m.id;
      const mName = (m.user?.name ?? m.name ?? "").trim();
      const mEmail = (m.user?.email ?? m.email ?? "").trim();
      if (!uid || !mName) continue;
      const handle = mName.replace(/\s+/g, "");
      if (q && !handle.toLowerCase().includes(q) && !mName.toLowerCase().includes(q) && !mEmail.toLowerCase().includes(q)) {
        continue;
      }
      items.push({
        id: uid,
        handle,
        label: mName,
        sub: mEmail || undefined,
        color: m.user?.avatar_color ?? m.avatar_color,
      });
      if (items.length >= 8) break;
    }
    return items;
  }, [mentionTrigger, membersQuery.data, isManager, t]);

  const applyMention = (handle: string) => {
    if (!mentionTrigger) return;
    const insert = `@${handle} `;
    const next = composer.slice(0, mentionTrigger.start) + insert + composer.slice(mentionTrigger.end);
    const nextCursor = mentionTrigger.start + insert.length;
    setComposer(next);
    setComposerCursor(nextCursor);
    setMentionIndex(0);
    setMentionDismissedAt(null);
    requestAnimationFrame(() => {
      composerRef.current?.focus();
      composerRef.current?.setSelectionRange(nextCursor, nextCursor);
    });
  };

  const channelsQuery = useQuery({
    queryKey: channelKeys.list(wsId ?? "", showArchived),
    queryFn: () => fetchChannels(wsId!, showArchived),
    enabled: Boolean(wsId),
  });

  const channels = channelsQuery.data ?? [];
  const activeChannel = useMemo(
    () => channels.find((c) => c.id === selectedId) ?? channels[0] ?? null,
    [channels, selectedId]
  );

  useEffect(() => {
    const id = window.setTimeout(() => setDebouncedSearch(searchQuery.trim()), 200);
    return () => window.clearTimeout(id);
  }, [searchQuery]);

  const projectsQuery = useQuery({
    queryKey: channelKeys.projects(wsId ?? ""),
    queryFn: () => fetchWorkspaceProjects(wsId!),
    enabled: Boolean(wsId && canWrite && taskModalOpen),
    staleTime: 60_000,
  });

  useEffect(() => {
    if (!taskModalOpen || taskProjectId) return;
    if (activeChannel?.project_id) {
      setTaskProjectId(activeChannel.project_id);
      return;
    }
    const first = projectsQuery.data?.[0]?.id;
    if (first) setTaskProjectId(first);
  }, [taskModalOpen, taskProjectId, activeChannel?.project_id, projectsQuery.data]);

  const messagesQuery = useQuery({
    queryKey: channelKeys.messages(wsId ?? "", activeChannel?.id ?? "", pinnedOnly, debouncedSearch),
    queryFn: () => fetchMessages(wsId!, activeChannel!.id, { pinnedOnly, q: debouncedSearch }),
    enabled: Boolean(wsId && activeChannel),
  });

  const threadQuery = useQuery({
    queryKey: channelKeys.thread(wsId ?? "", activeChannel?.id ?? "", threadParent?.id ?? ""),
    queryFn: () => fetchMessages(wsId!, activeChannel!.id, { parentId: threadParent!.id }),
    enabled: Boolean(wsId && activeChannel && threadParent),
  });

  const newestMessageId = messagesQuery.data?.data?.[0]?.id;
  useEffect(() => {
    const el = messagesEndRef.current?.parentElement;
    if (el) el.scrollTop = el.scrollHeight;
  }, [activeChannel?.id, newestMessageId, messagesQuery.isSuccess, mobileView, Boolean(threadParent)]);

  const invalidateChannels = () => {
    if (wsId) void queryClient.invalidateQueries({ queryKey: channelKeys.all(wsId) });
  };

  const createDmMut = useMutation({
    mutationFn: (targetUserId: string) => createDirectMessage(wsId!, targetUserId),
    onSuccess: (created) => {
      setErrorMsg(null);
      setDmOpen(false);
      setSelectedId(created.id);
      setThreadParent(null);
      setMobileView("chat");
      invalidateChannels();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const teammates = useMemo(() => {
    const out: Array<{ id: string; name: string; email?: string; color?: string }> = [];
    for (const m of membersQuery.data ?? []) {
      const uid = m.user?.id ?? m.user_id ?? m.id;
      const mName = (m.user?.name ?? m.name ?? "").trim();
      if (!uid || !mName || uid === user?.id) continue;
      out.push({
        id: uid,
        name: mName,
        email: (m.user?.email ?? m.email ?? "").trim() || undefined,
        color: m.user?.avatar_color ?? m.avatar_color,
      });
    }
    return out;
  }, [membersQuery.data, user?.id]);

  const groupChannels = useMemo(
    () => channels.filter((c) => !c.slug.startsWith("dm-")),
    [channels]
  );
  const dmChannels = useMemo(
    () => channels.filter((c) => c.slug.startsWith("dm-")),
    [channels]
  );

  const displayChannelName = (ch: { name: string; slug: string }) => {
    if (!ch.slug.startsWith("dm-")) return ch.name;
    for (const tm of teammates) {
      if (ch.slug.includes(tm.id.toLowerCase()) || ch.slug.includes(tm.id.slice(0, 8).toLowerCase())) {
        return tm.name;
      }
    }
    return ch.name;
  };

  const createChannelMut = useMutation({
    mutationFn: () =>
      createChannel(wsId!, {
        name: name.trim(),
        description: description.trim(),
        is_private: isPrivate,
      }),
    onSuccess: (created) => {
      setErrorMsg(null);
      setCreateOpen(false);
      setName("");
      setDescription("");
      setIsPrivate(false);
      setSelectedId(created.id);
      setMobileView("chat");
      invalidateChannels();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const archiveMut = useMutation({
    mutationFn: ({ id, archived }: { id: string; archived: boolean }) =>
      updateChannel(wsId!, id, { is_archived: archived }),
    onSuccess: () => {
      setErrorMsg(null);
      invalidateChannels();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteChannelMut = useMutation({
    mutationFn: (id: string) => deleteChannel(wsId!, id),
    onSuccess: () => {
      setErrorMsg(null);
      setSelectedId(null);
      setMobileView("list");
      invalidateChannels();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const sendMut = useMutation({
    mutationFn: (payload: { parent_id?: string | null; body: string }) =>
      createMessage(wsId!, activeChannel!.id, payload),
    onSuccess: (_, vars) => {
      setErrorMsg(null);
      if (vars.parent_id) {
        setReplyComposer("");
      } else {
        setComposer("");
      }
      invalidateChannels();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const editMut = useMutation({
    mutationFn: ({ id, body }: { id: string; body: string }) =>
      updateMessage(wsId!, activeChannel!.id, id, { body }),
    onSuccess: () => {
      setEditingId(null);
      setEditingBody("");
      invalidateChannels();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const deleteMsgMut = useMutation({
    mutationFn: (id: string) => deleteMessage(wsId!, activeChannel!.id, id),
    onSuccess: (_, id) => {
      if (threadParent?.id === id) setThreadParent(null);
      invalidateChannels();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const pinMut = useMutation({
    mutationFn: ({ id, isPinned }: { id: string; isPinned: boolean }) =>
      setMessagePin(wsId!, activeChannel!.id, id, isPinned),
    onSuccess: () => invalidateChannels(),
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const reactMut = useMutation({
    mutationFn: ({ id, emoji }: { id: string; emoji: string }) =>
      toggleMessageReaction(wsId!, activeChannel!.id, id, emoji),
    onSuccess: () => {
      setErrorMsg(null);
      setEmojiMenuId(null);
      invalidateChannels();
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const createTaskMut = useMutation({
    mutationFn: () =>
      createTaskFromMessage(wsId!, taskProjectId, {
        title: taskTitle.trim(),
        description: taskDescription.trim(),
      }),
    onSuccess: (created) => {
      setErrorMsg(null);
      setTaskModalOpen(false);
      setTaskNotice(
        created.identifier ? `${t("taskCreated")}: ${created.identifier}` : t("taskCreated")
      );
      window.setTimeout(() => setTaskNotice(null), 4000);
    },
    onError: () => setErrorMsg(t("errors.saveFailed")),
  });

  const openTaskFromMessage = (msg: ChannelMessage) => {
    const firstLine = (msg.body.split("\n").find((l) => l.trim().length > 0) ?? msg.body).trim();
    const cleanedTitle = firstLine.replace(/^#+\s*/, "").slice(0, 120);
    setTaskTitle(cleanedTitle);
    setTaskDescription(msg.body);
    setTaskProjectId(activeChannel?.project_id ?? projectsQuery.data?.[0]?.id ?? "");
    setTaskModalOpen(true);
  };

  const handleUploadFiles = async (files: File[]) => {
    if (!wsId || files.length === 0 || uploadingFile) return;
    setUploadingFile(true);
    setErrorMsg(null);
    try {
      const snippets: string[] = [];
      for (const file of files) {
        const uploaded = await uploadChannelAttachment(wsId, file);
        const safeName = uploaded.filename.replace(/[[\]\r\n]/g, "_");
        const isImg = uploaded.contentType.toLowerCase().startsWith("image/");
        snippets.push(isImg ? `![${safeName}](${uploaded.canonicalUrl})` : `[${safeName}](${uploaded.canonicalUrl})`);
      }
      setComposer((cur) => {
        const sep = cur.length > 0 && !cur.endsWith("\n") ? "\n" : "";
        return cur + sep + snippets.join("\n");
      });
      requestAnimationFrame(() => composerRef.current?.focus());
    } catch {
      setErrorMsg(t("uploadFailed"));
    } finally {
      setUploadingFile(false);
    }
  };

  if (!wsId) return null;

  const messages = [...(messagesQuery.data?.data ?? [])].reverse();
  const replies = [...(threadQuery.data?.data ?? [])].reverse();

  const canAdminChannel =
    canWrite && (isManager || (Boolean(user?.id) && activeChannel?.created_by === user?.id));

  const renderMessage = (msg: ChannelMessage, isReply = false) => {
    const isAuthor = Boolean(user?.id) && msg.author_id === user?.id;
    const canEditMsg = canWrite && isAuthor;
    const canDeleteMsg = canWrite && (isAuthor || canAdminChannel);
    const isEditing = editingId === msg.id && canEditMsg;
    return (
      <div
        key={msg.id}
        className={cn(
          "group rounded-lg border border-transparent p-2.5 transition-colors hover:border-subtle hover:bg-layer-1",
          msg.is_pinned && !isReply && "border-warning-primary/30 bg-warning-subtle/40"
        )}
      >
        <div className="flex items-start gap-2.5">
          <Avatar
            name={msg.author?.name ?? "?"}
            color={msg.author?.avatar_color}
            size="sm"
          />
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-13 font-medium text-primary">
                {msg.author?.name ?? "Unknown"}
              </span>
              <span className="text-11 text-tertiary">
                {formatRelativeTime(msg.created_at)}
              </span>
              {msg.edited_at && <span className="text-11 text-tertiary">{t("edited")}</span>}
              {msg.is_pinned && !isReply && (
                <Badge variant="warning" size="sm">
                  <Pin className="mr-1 h-2.5 w-2.5" />
                  {t("pinned")}
                </Badge>
              )}
            </div>

            {isEditing ? (
              <div className="mt-1.5 flex flex-col gap-1.5">
                <textarea
                  value={editingBody}
                  aria-label={t("edit")}
                  onChange={(e) => setEditingBody(e.target.value)}
                  rows={2}
                  className="w-full rounded-md border border-subtle bg-surface-1 px-2.5 py-1.5 text-13 text-primary focus:outline-none focus:ring-1 focus:ring-accent-primary"
                />
                <div className="flex gap-1.5">
                  <Button
                    size="sm"
                    disabled={!editingBody.trim()}
                    loading={editMut.isPending}
                    onClick={() => editMut.mutate({ id: msg.id, body: editingBody.trim() })}
                  >
                    {t("save")}
                  </Button>
                  <Button size="sm" variant="ghost" onClick={() => setEditingId(null)}>
                    {t("cancel")}
                  </Button>
                </div>
              </div>
            ) : (
              <div className="mt-1">
                <ChannelMarkdown body={msg.body} />
              </div>
            )}

            <div className="mt-1.5 flex flex-wrap items-center gap-1.5">
              {(msg.reactions ?? []).map((r) => (
                <button
                  key={r.emoji}
                  type="button"
                  onClick={() => reactMut.mutate({ id: msg.id, emoji: r.emoji })}
                  className={cn(
                    "inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-11",
                    r.reacted_by_me
                      ? "border-accent-primary bg-accent-subtle text-accent-primary"
                      : "border-subtle bg-surface-1 text-secondary hover:bg-layer-2"
                  )}
                >
                  <span>{r.emoji}</span>
                  <span>{r.count}</span>
                </button>
              ))}

              <div className="relative">
                {canWrite && (
                  <button
                    type="button"
                    aria-label={t("addReaction")}
                    onClick={() => setEmojiMenuId((cur) => (cur === msg.id ? null : msg.id))}
                    className="inline-flex h-6 w-6 items-center justify-center rounded-md text-tertiary opacity-0 transition-opacity hover:bg-layer-2 hover:text-primary group-hover:opacity-100"
                  >
                    <SmilePlus className="h-3.5 w-3.5" />
                  </button>
                )}
                {canWrite && emojiMenuId === msg.id && (
                  <div className="absolute left-0 top-full mt-1 z-30 flex items-center gap-0.5 rounded-lg border border-subtle bg-surface-1 p-1 shadow-md">
                    {QUICK_EMOJIS.map((em) => (
                      <button
                        key={em}
                        type="button"
                        aria-label={em}
                        onClick={() => reactMut.mutate({ id: msg.id, emoji: em })}
                        className="rounded px-1.5 py-0.5 text-13 hover:bg-layer-2"
                      >
                        {em}
                      </button>
                    ))}
                  </div>
                )}
              </div>

              {!isReply && (
                <button
                  type="button"
                  onClick={() => setThreadParent(msg)}
                  className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-11 text-tertiary hover:bg-layer-2 hover:text-primary"
                >
                  <MessageSquare className="h-3 w-3" />
                  <span>
                    {msg.reply_count > 0
                      ? t("repliesCount", { count: msg.reply_count })
                      : t("reply")}
                  </span>
                </button>
              )}

              <div className="ml-auto flex items-center gap-0.5 opacity-0 transition-opacity group-hover:opacity-100">
                {canWrite && (
                  <button
                    type="button"
                    aria-label={t("createTask")}
                    title={t("createTask")}
                    onClick={() => openTaskFromMessage(msg)}
                    className="rounded p-1 text-tertiary hover:bg-layer-2 hover:text-primary"
                  >
                    <ListTodo className="h-3.5 w-3.5" />
                  </button>
                )}
                {canWrite && !isReply && (
                  <button
                    type="button"
                    aria-label={msg.is_pinned ? t("unpin") : t("pin")}
                    onClick={() => pinMut.mutate({ id: msg.id, isPinned: !msg.is_pinned })}
                    className="rounded p-1 text-tertiary hover:bg-layer-2 hover:text-primary"
                  >
                    <Pin className="h-3.5 w-3.5" />
                  </button>
                )}
                {canEditMsg && (
                  <button
                    type="button"
                    onClick={() => {
                      setEditingId(msg.id);
                      setEditingBody(msg.body);
                    }}
                    className="rounded px-1.5 py-0.5 text-11 text-tertiary hover:bg-layer-2 hover:text-primary"
                  >
                    {t("edit")}
                  </button>
                )}
                {canDeleteMsg && (
                  <button
                    type="button"
                    aria-label={t("delete")}
                    onClick={() => deleteMsgMut.mutate(msg.id)}
                    className="rounded p-1 text-tertiary hover:bg-danger-subtle hover:text-danger-primary"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>
            </div>
          </div>
        </div>
      </div>
    );
  };

  return (
    <div className="flex h-full w-full overflow-hidden">
      <aside
        className={cn(
          "w-full shrink-0 flex-col border-r border-subtle bg-surface-1 md:flex md:w-60",
          mobileView === "list" ? "flex" : "hidden"
        )}
      >
        <div className="flex items-center justify-between border-b border-subtle px-3 py-2.5">
          <h1 className="text-14 font-semibold text-primary">{t("title")}</h1>
          {canWrite && (
            <div className="flex items-center gap-0.5">
              <Button
                size="sm"
                variant="ghost"
                onClick={() => setDmOpen(true)}
                aria-label={t("newDm")}
                title={t("newDm")}
              >
                <MessageCircle className="h-4 w-4" />
              </Button>
              <Button size="sm" variant="ghost" onClick={() => setCreateOpen(true)} aria-label={t("newChannel")}>
                <Plus className="h-4 w-4" />
              </Button>
            </div>
          )}
        </div>
        <div className="flex-1 overflow-y-auto p-2">
          {channelsQuery.isLoading ? (
            <div className="space-y-1.5">
              <SkeletonRow />
              <SkeletonRow />
            </div>
          ) : channelsQuery.isError ? (
            <div role="alert" className="px-2 py-4 text-center text-12 text-danger-primary">
              <p>{t("errors.loadFailed")}</p>
              <Button
                variant="ghost"
                size="xs"
                className="mt-1"
                onClick={() => void channelsQuery.refetch()}
              >
                {tCommon("actions.retry")}
              </Button>
            </div>
          ) : channels.length === 0 ? (
            <p className="px-2 py-4 text-center text-12 text-tertiary">{t("noChannels")}</p>
          ) : (
            <div className="space-y-3">
              <div className="space-y-0.5">
                {groupChannels.map((ch) => (
                  <button
                    key={ch.id}
                    type="button"
                    onClick={() => {
                      setSelectedId(ch.id);
                      setThreadParent(null);
                      setMobileView("chat");
                    }}
                    className={cn(
                      "flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-13 transition-colors",
                      activeChannel?.id === ch.id
                        ? "bg-accent-subtle font-medium text-accent-primary"
                        : "text-secondary hover:bg-layer-1 hover:text-primary"
                    )}
                  >
                    {ch.is_private ? (
                      <Lock className="h-3.5 w-3.5 shrink-0" />
                    ) : (
                      <Hash className="h-3.5 w-3.5 shrink-0" />
                    )}
                    <span className="truncate">{ch.name}</span>
                    {ch.is_archived && (
                      <Archive className="ml-auto h-3 w-3 shrink-0 text-tertiary" />
                    )}
                  </button>
                ))}
              </div>
              {dmChannels.length > 0 && (
                <div className="space-y-0.5">
                  <p className="px-2 pb-1 text-11 font-medium uppercase tracking-wide text-tertiary">
                    {t("directMessages")}
                  </p>
                  {dmChannels.map((ch) => (
                    <button
                      key={ch.id}
                      type="button"
                      onClick={() => {
                        setSelectedId(ch.id);
                        setThreadParent(null);
                        setMobileView("chat");
                      }}
                      className={cn(
                        "flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-13 transition-colors",
                        activeChannel?.id === ch.id
                          ? "bg-accent-subtle font-medium text-accent-primary"
                          : "text-secondary hover:bg-layer-1 hover:text-primary"
                      )}
                    >
                      <MessageCircle className="h-3.5 w-3.5 shrink-0" />
                      <span className="truncate">{displayChannelName(ch)}</span>
                      {ch.is_archived && (
                        <Archive className="ml-auto h-3 w-3 shrink-0 text-tertiary" />
                      )}
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
        <div className="border-t border-subtle p-2">
          <label className="flex cursor-pointer items-center gap-2 px-1 text-12 text-secondary">
            <input
              type="checkbox"
              checked={showArchived}
              onChange={(e) => setShowArchived(e.target.checked)}
              className="rounded border-subtle"
            />
            {t("showArchived")}
          </label>
        </div>
      </aside>

      <main
        className={cn(
          "min-w-0 flex-1 flex-col bg-canvas md:flex",
          mobileView === "chat" && !threadParent ? "flex" : "hidden"
        )}
      >
        {!activeChannel ? (
          <div className="flex flex-1 items-center justify-center">
            <EmptyState icon={<Hash className="h-6 w-6" />} title={t("selectChannel")} />
          </div>
        ) : (
          <>
            <header className="flex flex-wrap items-center justify-between gap-2 border-b border-subtle bg-surface-1 px-4 py-2.5">
              <div className="flex min-w-0 items-center gap-2">
                <button
                  type="button"
                  aria-label={t("back")}
                  onClick={() => setMobileView("list")}
                  className="rounded p-1 text-tertiary hover:bg-layer-2 hover:text-primary md:hidden"
                >
                  <ChevronLeft className="h-4 w-4" />
                </button>
                {activeChannel.is_private ? (
                  <Lock className="h-4 w-4 shrink-0 text-secondary" />
                ) : (
                  <Hash className="h-4 w-4 shrink-0 text-secondary" />
                )}
                <h2 className="truncate text-14 font-semibold text-primary">
                  {displayChannelName(activeChannel)}
                </h2>
                {activeChannel.description && (
                  <span className="truncate text-12 text-tertiary">
                    {activeChannel.description}
                  </span>
                )}
                {activeChannel.is_archived && (
                  <Badge variant="neutral" size="sm">
                    {t("archived")}
                  </Badge>
                )}
              </div>
              <div className="flex items-center gap-1.5">
                <div className="relative">
                  <Search className="pointer-events-none absolute left-2 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-tertiary" />
                  <input
                    type="search"
                    value={searchQuery}
                    onChange={(e) => setSearchQuery(e.target.value)}
                    placeholder={t("searchPlaceholder")}
                    aria-label={t("searchPlaceholder")}
                    className="h-7 w-36 rounded-md border border-subtle bg-canvas pl-7 pr-6 text-12 text-primary placeholder:text-tertiary focus:outline-none focus:ring-1 focus:ring-accent-primary sm:w-48"
                  />
                  {searchQuery && (
                    <button
                      type="button"
                      aria-label={tCommon("actions.clear")}
                      onClick={() => {
                        setSearchQuery("");
                        setDebouncedSearch("");
                      }}
                      className="absolute right-1.5 top-1/2 -translate-y-1/2 text-tertiary hover:text-primary"
                    >
                      <X className="h-3 w-3" />
                    </button>
                  )}
                </div>
                <Button
                  size="sm"
                  variant={pinnedOnly ? "secondary" : "ghost"}
                  onClick={() => setPinnedOnly((v) => !v)}
                >
                  <Pin className="h-3.5 w-3.5" />
                  <span>{t("pinnedOnly")}</span>
                </Button>
                {canAdminChannel && (
                  <>
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() =>
                        archiveMut.mutate({ id: activeChannel.id, archived: !activeChannel.is_archived })
                      }
                    >
                      <Archive className="h-3.5 w-3.5" />
                      <span>{activeChannel.is_archived ? t("unarchive") : t("archive")}</span>
                    </Button>
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => deleteChannelMut.mutate(activeChannel.id)}
                      aria-label={t("deleteChannel")}
                    >
                      <Trash2 className="h-3.5 w-3.5 text-danger-primary" />
                    </Button>
                  </>
                )}
              </div>
            </header>

            {errorMsg && (
              <div className="mx-4 mt-2 rounded-md border border-danger-primary/30 bg-danger-subtle px-3 py-1.5 text-12 text-danger-primary">
                {errorMsg}
              </div>
            )}
            {taskNotice && (
              <div className="mx-4 mt-2 rounded-md border border-success-primary/30 bg-success-subtle px-3 py-1.5 text-12 text-success-primary">
                {taskNotice}
              </div>
            )}

            <div className="flex-1 space-y-1 overflow-y-auto p-4">
              {messagesQuery.isLoading ? (
                <div className="space-y-2">
                  <SkeletonRow />
                  <SkeletonRow />
                </div>
              ) : messagesQuery.isError ? (
                <EmptyState
                  icon={<MessageSquare className="h-5 w-5" />}
                  title={t("errors.loadFailed")}
                  action={
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={() => void messagesQuery.refetch()}
                    >
                      {tCommon("actions.retry")}
                    </Button>
                  }
                />
              ) : messages.length === 0 ? (
                <EmptyState icon={<MessageSquare className="h-5 w-5" />} title={t("noMessages")} />
              ) : (
                messages.map((m) => renderMessage(m))
              )}
              <div ref={messagesEndRef} />
            </div>

            {canWrite && !activeChannel.is_archived && (
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  if (!composer.trim()) return;
                  sendMut.mutate({ body: composer.trim() });
                }}
                onDragOver={(e) => {
                  if (e.dataTransfer.types.includes("Files")) {
                    e.preventDefault();
                    setIsDraggingFile(true);
                  }
                }}
                onDragLeave={() => setIsDraggingFile(false)}
                onDrop={(e) => {
                  setIsDraggingFile(false);
                  const dropped = Array.from(e.dataTransfer.files ?? []);
                  if (dropped.length > 0) {
                    e.preventDefault();
                    void handleUploadFiles(dropped);
                  }
                }}
                className={cn(
                  "relative border-t border-subtle bg-surface-1 p-3 transition-colors",
                  isDraggingFile && "bg-accent-subtle/40 ring-2 ring-inset ring-accent-primary/40"
                )}
              >
                {mentionTrigger && mentionCandidates.length > 0 && (
                  <div
                    role="listbox"
                    className="absolute bottom-full left-3 right-3 z-30 mb-1 max-h-52 overflow-y-auto rounded-lg border border-subtle bg-surface-1 p-1 shadow-lg"
                  >
                    {mentionCandidates.map((cand, idx) => (
                      <button
                        key={cand.id}
                        type="button"
                        role="option"
                        aria-selected={idx === mentionIndex}
                        onMouseDown={(e) => {
                          e.preventDefault();
                          applyMention(cand.handle);
                        }}
                        className={cn(
                          "flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-12 transition-colors",
                          idx === mentionIndex ? "bg-accent-subtle text-accent-primary" : "text-primary hover:bg-layer-1"
                        )}
                      >
                        {cand.id === "__all__" ? (
                          <span className="inline-flex h-5 w-5 items-center justify-center rounded-full bg-accent-subtle text-11 font-semibold text-accent-primary">
                            @
                          </span>
                        ) : (
                          <Avatar name={cand.label} color={cand.color} size="xs" />
                        )}
                        <span className="font-medium">{cand.label}</span>
                        {cand.sub && <span className="truncate text-11 text-tertiary">{cand.sub}</span>}
                      </button>
                    ))}
                  </div>
                )}
                <div className="flex items-end gap-2">
                  <input
                    ref={fileInputRef}
                    type="file"
                    multiple
                    className="hidden"
                    onChange={(e) => {
                      const picked = Array.from(e.target.files ?? []);
                      e.target.value = "";
                      if (picked.length > 0) void handleUploadFiles(picked);
                    }}
                  />
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={uploadingFile}
                    loading={uploadingFile}
                    aria-label={t("attachFile")}
                    title={t("attachFile")}
                    onClick={() => fileInputRef.current?.click()}
                    className="mb-1 shrink-0"
                  >
                    <Paperclip className="h-4 w-4" />
                  </Button>
                  <textarea
                    ref={composerRef}
                    value={composer}
                    aria-label={t("messagePlaceholder")}
                    onPaste={(e) => {
                      const pasted = Array.from(e.clipboardData?.files ?? []);
                      if (pasted.length > 0) {
                        e.preventDefault();
                        void handleUploadFiles(pasted);
                      }
                    }}
                    onChange={(e) => {
                      setComposer(e.target.value);
                      setComposerCursor(e.target.selectionStart ?? e.target.value.length);
                      setMentionIndex(0);
                      setMentionDismissedAt(null);
                    }}
                    onClick={(e) => setComposerCursor(e.currentTarget.selectionStart ?? composer.length)}
                    onKeyUp={(e) => {
                      if (e.key === "ArrowLeft" || e.key === "ArrowRight") {
                        setComposerCursor(e.currentTarget.selectionStart ?? composer.length);
                      }
                    }}
                    placeholder={t("messagePlaceholder")}
                    rows={2}
                    onKeyDown={(e) => {
                      if (mentionTrigger && mentionCandidates.length > 0) {
                        if (e.key === "ArrowDown") {
                          e.preventDefault();
                          setMentionIndex((i) => (i + 1) % mentionCandidates.length);
                          return;
                        }
                        if (e.key === "ArrowUp") {
                          e.preventDefault();
                          setMentionIndex((i) => (i - 1 + mentionCandidates.length) % mentionCandidates.length);
                          return;
                        }
                        if (e.key === "Enter" || e.key === "Tab") {
                          e.preventDefault();
                          const pick = mentionCandidates[mentionIndex] ?? mentionCandidates[0];
                          if (pick) applyMention(pick.handle);
                          return;
                        }
                        if (e.key === "Escape") {
                          e.preventDefault();
                          setMentionDismissedAt(mentionTrigger.start);
                          return;
                        }
                      }
                      if (e.key === "Enter" && !e.shiftKey) {
                        e.preventDefault();
                        if (composer.trim()) sendMut.mutate({ body: composer.trim() });
                      }
                    }}
                    className="flex-1 resize-none rounded-md border border-subtle bg-canvas px-3 py-2 text-13 text-primary focus:outline-none focus:ring-1 focus:ring-accent-primary"
                  />
                  <Button type="submit" disabled={!composer.trim()} loading={sendMut.isPending}>
                    <Send className="h-3.5 w-3.5" />
                    <span>{t("send")}</span>
                  </Button>
                </div>
              </form>
            )}
          </>
        )}
      </main>

      {threadParent && activeChannel && (
        <aside className="flex w-full shrink-0 flex-col border-l border-subtle bg-surface-1 md:w-80">
          <div className="flex items-center justify-between border-b border-subtle px-3 py-2.5">
            <h3 className="text-13 font-semibold text-primary">{t("thread")}</h3>
            <button
              type="button"
              aria-label={tCommon("actions.close")}
              onClick={() => setThreadParent(null)}
              className="rounded p-1 text-tertiary hover:bg-layer-2 hover:text-primary"
            >
              <X className="h-4 w-4" />
            </button>
          </div>
          <div className="flex-1 space-y-2 overflow-y-auto p-3">
            {renderMessage(threadParent, true)}
            <div className="border-t border-subtle pt-2">
              {threadQuery.isLoading ? (
                <SkeletonRow />
              ) : threadQuery.isError ? (
                <p role="alert" className="py-2 text-center text-12 text-danger-primary">
                  {t("errors.loadFailed")}
                </p>
              ) : (
                replies.map((r) => renderMessage(r, true))
              )}
            </div>
          </div>
          {canWrite && !activeChannel.is_archived && (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                if (!replyComposer.trim()) return;
                sendMut.mutate({ parent_id: threadParent.id, body: replyComposer.trim() });
              }}
              className="border-t border-subtle p-2.5"
            >
              <div className="flex gap-1.5">
                <Input
                  value={replyComposer}
                  aria-label={t("replyPlaceholder")}
                  onChange={(e) => setReplyComposer(e.target.value)}
                  placeholder={t("replyPlaceholder")}
                  className="flex-1"
                />
                <Button type="submit" size="sm" disabled={!replyComposer.trim()} loading={sendMut.isPending}>
                  {t("send")}
                </Button>
              </div>
            </form>
          )}
        </aside>
      )}

      <Modal open={taskModalOpen} onClose={() => setTaskModalOpen(false)} title={t("createTask")}>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!taskProjectId || !taskTitle.trim()) return;
            createTaskMut.mutate();
          }}
          className="space-y-3"
        >
          <div className="space-y-1">
            <label htmlFor="channel-task-project" className="text-12 font-medium text-secondary">
              {t("taskProjectLabel")}
            </label>
            <select
              id="channel-task-project"
              value={taskProjectId}
              onChange={(e) => setTaskProjectId(e.target.value)}
              required
              className="h-9 w-full rounded-md border border-subtle bg-canvas px-2.5 text-13 text-primary focus:outline-none focus:ring-1 focus:ring-accent-primary"
            >
              {(projectsQuery.data ?? []).map((p) => (
                <option key={p.id} value={p.id}>
                  {p.identifier ? `${p.identifier} — ${p.name}` : p.name}
                </option>
              ))}
            </select>
          </div>
          <div className="space-y-1">
            <label htmlFor="channel-task-title" className="text-12 font-medium text-secondary">
              {t("taskTitleLabel")}
            </label>
            <Input
              id="channel-task-title"
              value={taskTitle}
              onChange={(e) => setTaskTitle(e.target.value)}
              required
            />
          </div>
          <div className="space-y-1">
            <label htmlFor="channel-task-desc" className="text-12 font-medium text-secondary">
              {t("taskDescriptionLabel")}
            </label>
            <textarea
              id="channel-task-desc"
              value={taskDescription}
              onChange={(e) => setTaskDescription(e.target.value)}
              rows={4}
              className="w-full rounded-md border border-subtle bg-canvas px-2.5 py-1.5 text-13 text-primary focus:outline-none focus:ring-1 focus:ring-accent-primary"
            />
          </div>
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="ghost" onClick={() => setTaskModalOpen(false)}>
              {t("cancel")}
            </Button>
            <Button
              type="submit"
              disabled={!taskProjectId || !taskTitle.trim()}
              loading={createTaskMut.isPending}
            >
              {t("createTask")}
            </Button>
          </div>
        </form>
      </Modal>
      <Modal open={dmOpen} onClose={() => setDmOpen(false)} title={t("newDm")}>
        <div className="space-y-1.5">
          {teammates.length === 0 ? (
            <p className="py-4 text-center text-13 text-tertiary">{t("noTeammates")}</p>
          ) : (
            teammates.map((tm) => (
              <button
                key={tm.id}
                type="button"
                disabled={createDmMut.isPending}
                onClick={() => createDmMut.mutate(tm.id)}
                className="flex w-full items-center gap-2.5 rounded-md px-2.5 py-2 text-left text-13 text-primary transition-colors hover:bg-layer-1 disabled:opacity-50"
              >
                <Avatar name={tm.name} color={tm.color} size="sm" />
                <div className="min-w-0 flex-1">
                  <div className="truncate font-medium">{tm.name}</div>
                  {tm.email && <div className="truncate text-11 text-tertiary">{tm.email}</div>}
                </div>
              </button>
            ))
          )}
        </div>
      </Modal>
      <Modal open={createOpen} onClose={() => setCreateOpen(false)} title={t("createChannel")}>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            if (!name.trim()) return;
            createChannelMut.mutate();
          }}
          className="space-y-3"
        >
          <div className="space-y-1">
            <label htmlFor="channel-name" className="text-12 font-medium text-secondary">
              {t("nameLabel")}
            </label>
            <Input
              id="channel-name"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={t("namePlaceholder")}
              required
            />
          </div>
          <div className="space-y-1">
            <label htmlFor="channel-description" className="text-12 font-medium text-secondary">
              {t("descriptionLabel")}
            </label>
            <Input
              id="channel-description"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t("descriptionPlaceholder")}
            />
          </div>
          <label className="flex items-center gap-2 text-13 text-secondary">
            <input
              type="checkbox"
              checked={isPrivate}
              onChange={(e) => setIsPrivate(e.target.checked)}
              className="rounded border-subtle"
            />
            {t("privateLabel")}
          </label>
          <div className="flex justify-end gap-2 pt-2">
            <Button type="button" variant="ghost" onClick={() => setCreateOpen(false)}>
              {t("cancel")}
            </Button>
            <Button type="submit" disabled={!name.trim()} loading={createChannelMut.isPending}>
              {t("createChannel")}
            </Button>
          </div>
        </form>
      </Modal>
    </div>
  );
}
