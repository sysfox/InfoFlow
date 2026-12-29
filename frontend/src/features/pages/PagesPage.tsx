import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type FormEvent,
  type ImgHTMLAttributes,
} from "react";
import { useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import {
  AlertCircle,
  Check,
  ChevronDown,
  ChevronRight,
  Columns2,
  Eye,
  FilePlus2,
  FileText,
  ImagePlus,
  Lock,
  PanelLeft,
  Pencil,
  Plus,
  Save,
  Search,
  Trash2,
  Unlock,
  X,
} from "lucide-react";
import { api, ApiError, buildApiUrl, getApiBaseUrl } from "../../api/client";
import type { Attachment, Page, Project, SignedAttachmentURL, Workspace } from "../../types/api";
import { Badge, Button, EmptyState, Input, Modal, Spinner, cn } from "../../components/ui";

const ATTACHMENT_IMG_PATH_RE = /^\/api\/v1\/workspaces\/([^/?#]+)\/attachments\/([^/?#]+)$/;

function parseAttachmentImageSrc(src?: string): { wsId: string; attachmentId: string } | null {
  if (!src) return null;
  const trimmed = src.trim();
  if (!trimmed) return null;

  const origin = typeof window !== "undefined" ? window.location.origin : "http://localhost";
  const allowedOrigins = new Set<string>([origin]);
  const apiBase = getApiBaseUrl();
  let apiBasePath = "";
  if (apiBase) {
    try {
      const baseUrl = new URL(apiBase, origin);
      allowedOrigins.add(baseUrl.origin);
      apiBasePath = baseUrl.pathname.replace(/\/+$/, "");
    } catch {
      // ignore invalid base
    }
  }

  try {
    const parsed = new URL(trimmed, origin);
    if (!allowedOrigins.has(parsed.origin)) {
      return null;
    }
    let pathname = parsed.pathname;
    if (apiBasePath && pathname.startsWith(`${apiBasePath}/`)) {
      pathname = pathname.slice(apiBasePath.length);
    }
    const match = ATTACHMENT_IMG_PATH_RE.exec(pathname);
    if (!match) return null;
    return {
      wsId: decodeURIComponent(match[1]),
      attachmentId: decodeURIComponent(match[2]),
    };
  } catch {
    return null;
  }
}

function PageMarkdownImage({ src, alt, ...props }: ImgHTMLAttributes<HTMLImageElement>) {
  const attRef = useMemo(() => parseAttachmentImageSrc(src), [src]);
  const retriedRef = useRef(false);

  const signQuery = useQuery({
    queryKey: ["attachment-sign", attRef?.wsId, attRef?.attachmentId],
    queryFn: async () => {
      const signed = await api.postData<SignedAttachmentURL>(
        `/api/v1/workspaces/${encodeURIComponent(attRef!.wsId)}/attachments/${encodeURIComponent(attRef!.attachmentId)}/sign`
      );
      const resolved = /^https?:\/\//i.test(signed.url) ? signed.url : buildApiUrl(signed.url);
      return { ...signed, url: resolved };
    },
    enabled: Boolean(attRef),
    staleTime: 8 * 60 * 1000,
    retry: 1,
  });

  useEffect(() => {
    retriedRef.current = false;
  }, [src]);

  if (attRef) {
    if (signQuery.isLoading) {
      return (
        <span className="inline-flex items-center gap-2 rounded-lg border border-subtle bg-layer-1 px-3 py-2 my-2 text-12 text-tertiary">
          <Spinner size="xs" />
          <span>加载图片中...</span>
        </span>
      );
    }
    if (signQuery.isError || !signQuery.data?.url) {
      return (
        <span className="inline-flex items-center gap-1.5 rounded-lg border border-subtle bg-layer-1 px-3 py-2 my-2 text-12 text-tertiary">
          <AlertCircle className="h-3.5 w-3.5 shrink-0" />
          <span>{alt || "图片无法加载"}</span>
        </span>
      );
    }
    return (
      <img
        {...props}
        src={signQuery.data.url}
        alt={alt || ""}
        loading="lazy"
        onError={() => {
          if (!retriedRef.current) {
            retriedRef.current = true;
            void signQuery.refetch();
          }
        }}
        className="max-w-full rounded-lg border border-subtle my-2"
      />
    );
  }

  return (
    <img
      {...props}
      src={src}
      alt={alt || ""}
      loading="lazy"
      className="max-w-full rounded-lg border border-subtle my-2"
    />
  );
}

const MARKDOWN_COMPONENTS: Components = {
  img: ({ src, alt, ...props }) => <PageMarkdownImage {...props} src={src} alt={alt} />,
  a: ({ href, children, ...props }) => (
    <a {...props} href={href} target="_blank" rel="noopener noreferrer">
      {children}
    </a>
  ),
};

interface PageBaseline {
  id: string;
  title: string;
  content: string;
}

interface PageWithAuthor extends Page {
  author?: {
    id: string;
    name: string;
    avatar_color: string;
  } | null;
}

interface ProjectDetailResponse extends Project {
  access?: {
    workspace_role: string;
    project_role: string;
    is_private: boolean;
    can_read: boolean;
    can_write: boolean;
    can_admin: boolean;
    can_delete_project: boolean;
  };
}

interface PageNode {
  page: PageWithAuthor;
  children: PageNode[];
}

type EditorMode = "edit" | "split" | "preview";
type SaveStatus = "saved" | "dirty" | "saving" | "error";

function buildPageTree(pages: PageWithAuthor[]): PageNode[] {
  const byId = new Map<string, PageNode>();
  for (const page of pages) {
    byId.set(page.id, { page, children: [] });
  }

  const roots: PageNode[] = [];
  for (const page of pages) {
    const node = byId.get(page.id)!;
    if (page.parent_id && page.parent_id !== page.id && byId.has(page.parent_id)) {
      byId.get(page.parent_id)!.children.push(node);
    } else {
      roots.push(node);
    }
  }

  const sortNodes = (nodes: PageNode[]) => {
    nodes.sort((a, b) => a.page.title.localeCompare(b.page.title, "zh-CN"));
    for (const n of nodes) sortNodes(n.children);
  };
  sortNodes(roots);
  return roots;
}

function getAncestorIds(pages: PageWithAuthor[], targetId: string): string[] {
  const byId = new Map(pages.map((p) => [p.id, p]));
  const ancestors: string[] = [];
  const visited = new Set<string>([targetId]);
  let cur = byId.get(targetId);
  while (cur?.parent_id) {
    if (visited.has(cur.parent_id)) break;
    visited.add(cur.parent_id);
    ancestors.push(cur.parent_id);
    cur = byId.get(cur.parent_id);
  }
  return ancestors;
}

function formatUpdatedAt(iso: string): string {
  try {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return "";
    return d.toLocaleString("zh-CN", {
      month: "2-digit",
      day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
    });
  } catch {
    return "";
  }
}

export function PagesPage() {
  const { wsId, projId } = useParams<{ wsId: string; projId?: string }>();
  const [searchParams, setSearchParams] = useSearchParams();
  const queryClient = useQueryClient();

  const isProjectMode = Boolean(projId);
  const scopeKey = projId ?? "workspace";
  const pageParam = searchParams.get("page");

  const [selectedPageId, setSelectedPageId] = useState<string | null>(pageParam);
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [treeSearch, setTreeSearch] = useState("");
  const [sidebarOpen, setSidebarOpen] = useState(true);

  const [draftTitle, setDraftTitle] = useState("");
  const [draftContent, setDraftContent] = useState("");
  const [mode, setMode] = useState<EditorMode>("split");
  const [saveStatus, setSaveStatus] = useState<SaveStatus>("saved");
  const [saveError, setSaveError] = useState("");
  const [uploading, setUploading] = useState(false);

  const [createModalOpen, setCreateModalOpen] = useState(false);
  const [createParentId, setCreateParentId] = useState<string | null>(null);
  const [newPageTitle, setNewPageTitle] = useState("");
  const [createError, setCreateError] = useState("");

  const [deleteTarget, setDeleteTarget] = useState<PageWithAuthor | null>(null);

  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const [baseline, setBaseline] = useState<PageBaseline | null>(null);
  const baselineRef = useRef<PageBaseline | null>(null);
  baselineRef.current = baseline;
  const draftTitleRef = useRef(draftTitle);
  draftTitleRef.current = draftTitle;
  const draftContentRef = useRef(draftContent);
  draftContentRef.current = draftContent;

  // Reset local editor selection when switching between workspace/project scopes
  const prevScopeRef = useRef(`${wsId}:${scopeKey}`);
  useEffect(() => {
    const nextScope = `${wsId}:${scopeKey}`;
    if (prevScopeRef.current !== nextScope) {
      prevScopeRef.current = nextScope;
      baselineRef.current = null;
      setBaseline(null);
      setSelectedPageId(pageParam);
      setDraftTitle("");
      setDraftContent("");
      setSaveStatus("saved");
      setSaveError("");
      setTreeSearch("");
    }
  }, [wsId, scopeKey, pageParam]);

  // Permissions
  const workspaceQuery = useQuery({
    queryKey: ["workspace", wsId],
    queryFn: () => api.getData<Workspace>(`/api/v1/workspaces/${wsId}`),
    enabled: Boolean(wsId && !isProjectMode),
    staleTime: 60_000,
  });

  const projectQuery = useQuery({
    queryKey: ["project", wsId, projId],
    queryFn: () =>
      api.getData<ProjectDetailResponse>(`/api/v1/workspaces/${wsId}/projects/${projId}`),
    enabled: Boolean(wsId && isProjectMode),
    staleTime: 30_000,
  });

  const canWrite = isProjectMode
    ? (projectQuery.data?.access?.can_write ?? false)
    : Boolean(workspaceQuery.data && workspaceQuery.data.role !== "guest");

  const canAdmin = isProjectMode
    ? (projectQuery.data?.access?.can_admin ?? false)
    : workspaceQuery.data?.role === "owner" || workspaceQuery.data?.role === "admin";

  // Fetch pages
  const pagesQuery = useQuery({
    queryKey: ["pages", wsId, scopeKey],
    queryFn: async () => {
      const data = await api.getData<PageWithAuthor[]>(
        `/api/v1/workspaces/${wsId}/pages`,
        projId ? { project_id: projId } : undefined
      );
      const list = data ?? [];
      // Backend returns all accessible pages when project_id is omitted;
      // keep workspace-level tree cleanly scoped to workspace pages (project_id === null).
      return projId ? list : list.filter((p) => p.project_id === null);
    },
    enabled: Boolean(wsId),
  });

  const pages = pagesQuery.data ?? [];

  const pageMap = useMemo(() => new Map(pages.map((p) => [p.id, p])), [pages]);

  const filteredPages = useMemo(() => {
    const q = treeSearch.trim().toLowerCase();
    if (!q) return pages;
    const matchedIds = new Set<string>();
    for (const p of pages) {
      if (p.title.toLowerCase().includes(q)) {
        matchedIds.add(p.id);
        for (const anc of getAncestorIds(pages, p.id)) {
          matchedIds.add(anc);
        }
      }
    }
    return pages.filter((p) => matchedIds.has(p.id));
  }, [pages, treeSearch]);

  const pageTree = useMemo(() => buildPageTree(filteredPages), [filteredPages]);

  const selectedPage = selectedPageId ? pageMap.get(selectedPageId) ?? null : null;

  // Respond to ?page= query param changes (e.g. from CommandPalette navigation)
  useEffect(() => {
    if (!pageParam) return;
    if (pageMap.has(pageParam)) {
      if (selectedPageId !== pageParam) {
        setSelectedPageId(pageParam);
      }
      const ancestors = getAncestorIds(pages, pageParam);
      if (ancestors.length > 0) {
        setExpanded((prev) => {
          const next = { ...prev };
          for (const id of ancestors) next[id] = true;
          return next;
        });
      }
    }
  }, [pageParam, pageMap, pages, selectedPageId]);

  // Auto-select first page if nothing is selected
  useEffect(() => {
    if (pagesQuery.isLoading) return;
    if (selectedPageId && pageMap.has(selectedPageId)) return;
    if (pageParam && pageMap.has(pageParam)) {
      setSelectedPageId(pageParam);
      return;
    }
    if (pages.length > 0) {
      const firstRoot = pageTree[0]?.page ?? pages[0];
      setSelectedPageId(firstRoot.id);
    } else if (selectedPageId !== null) {
      setSelectedPageId(null);
    }
  }, [pagesQuery.isLoading, pages, pageMap, pageTree, pageParam, selectedPageId]);

  // Hydrate draft on page switch, or sync clean drafts when server data updates (e.g. SSE)
  useEffect(() => {
    if (!selectedPage) {
      baselineRef.current = null;
      setBaseline(null);
      return;
    }
    const prev = baselineRef.current;
    if (!prev || prev.id !== selectedPage.id) {
      const nextBaseline: PageBaseline = {
        id: selectedPage.id,
        title: selectedPage.title,
        content: selectedPage.content,
      };
      baselineRef.current = nextBaseline;
      setBaseline(nextBaseline);
      setDraftTitle(selectedPage.title);
      setDraftContent(selectedPage.content);
      setSaveStatus("saved");
      setSaveError("");
      return;
    }
    if (selectedPage.title !== prev.title || selectedPage.content !== prev.content) {
      const isCleanDraft =
        draftTitleRef.current === prev.title && draftContentRef.current === prev.content;
      const matchesServer =
        draftTitleRef.current === selectedPage.title &&
        draftContentRef.current === selectedPage.content;
      if (isCleanDraft || matchesServer) {
        const nextBaseline: PageBaseline = {
          id: selectedPage.id,
          title: selectedPage.title,
          content: selectedPage.content,
        };
        baselineRef.current = nextBaseline;
        setBaseline(nextBaseline);
        if (isCleanDraft) {
          setDraftTitle(selectedPage.title);
          setDraftContent(selectedPage.content);
        }
        setSaveStatus("saved");
        setSaveError("");
      }
    }
  }, [selectedPage]);

  const isDirty = Boolean(
    selectedPage &&
      baseline &&
      baseline.id === selectedPage.id &&
      (draftTitle !== baseline.title || draftContent !== baseline.content)
  );

  useEffect(() => {
    if (!selectedPage) return;
    if (saveStatus === "saving" || saveStatus === "error") return;
    setSaveStatus(isDirty ? "dirty" : "saved");
  }, [isDirty, selectedPage, saveStatus]);

  const canEditCurrent = Boolean(
    selectedPage && canWrite && (!selectedPage.is_locked || canAdmin)
  );

  const selectPage = useCallback(
    (nextId: string) => {
      if (nextId === selectedPageId) return;
      if (isDirty && canEditCurrent) {
        const proceed = window.confirm("当前文档有未保存的更改，确定切换并放弃这些更改吗？");
        if (!proceed) return;
      }
      setSelectedPageId(nextId);
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          next.set("page", nextId);
          return next;
        },
        { replace: true }
      );
    },
    [selectedPageId, isDirty, canEditCurrent, setSearchParams]
  );

  // Mutations
  const createPageMutation = useMutation({
    mutationFn: (payload: {
      project_id: string | null;
      parent_id: string | null;
      title: string;
      content: string;
    }) => api.postData<PageWithAuthor>(`/api/v1/workspaces/${wsId}/pages`, payload),
    onSuccess: (created) => {
      void queryClient.invalidateQueries({ queryKey: ["pages", wsId] });
      if (created.parent_id) {
        setExpanded((prev) => ({ ...prev, [created.parent_id!]: true }));
      }
      baselineRef.current = null;
      setBaseline(null);
      setSelectedPageId(created.id);
      setSearchParams(
        (prev) => {
          const next = new URLSearchParams(prev);
          next.set("page", created.id);
          return next;
        },
        { replace: true }
      );
      setCreateModalOpen(false);
      setCreateParentId(null);
      setNewPageTitle("");
      setCreateError("");
      setMode("split");
    },
    onError: (err) => {
      setCreateError(err instanceof ApiError ? err.message : "创建文档失败，请重试。");
    },
  });

  const savePageMutation = useMutation({
    mutationFn: ({
      pageId,
      title,
      content,
    }: {
      pageId: string;
      title: string;
      rawTitle: string;
      content: string;
    }) =>
      api.patchData<PageWithAuthor>(`/api/v1/workspaces/${wsId}/pages/${pageId}`, {
        title,
        content,
      }),
    onMutate: () => {
      setSaveStatus("saving");
      setSaveError("");
    },
    onSuccess: (updated, variables) => {
      queryClient.setQueryData<PageWithAuthor[]>(["pages", wsId, scopeKey], (old) =>
        old ? old.map((p) => (p.id === updated.id ? updated : p)) : [updated]
      );
      void queryClient.invalidateQueries({ queryKey: ["pages", wsId] });
      if (baselineRef.current?.id === updated.id) {
        const nextBaseline: PageBaseline = {
          id: updated.id,
          title: updated.title,
          content: updated.content,
        };
        baselineRef.current = nextBaseline;
        setBaseline(nextBaseline);

        const titleUnchanged = draftTitleRef.current === variables.rawTitle;
        const contentUnchanged = draftContentRef.current === variables.content;
        if (titleUnchanged) {
          setDraftTitle(updated.title);
        }
        if (contentUnchanged) {
          setDraftContent(updated.content);
        }
        const nextTitle = titleUnchanged ? updated.title : draftTitleRef.current;
        const nextContent = contentUnchanged ? updated.content : draftContentRef.current;
        setSaveStatus(
          nextTitle !== updated.title || nextContent !== updated.content ? "dirty" : "saved"
        );
        setSaveError("");
      }
    },
    onError: (err) => {
      setSaveStatus("error");
      setSaveError(err instanceof ApiError ? err.message : "保存失败，请重试。");
    },
  });

  const toggleLockMutation = useMutation({
    mutationFn: ({ pageId, is_locked }: { pageId: string; is_locked: boolean }) =>
      api.patchData<PageWithAuthor>(`/api/v1/workspaces/${wsId}/pages/${pageId}`, {
        is_locked,
      }),
    onSuccess: (updated) => {
      queryClient.setQueryData<PageWithAuthor[]>(["pages", wsId, scopeKey], (old) =>
        old ? old.map((p) => (p.id === updated.id ? updated : p)) : [updated]
      );
      void queryClient.invalidateQueries({ queryKey: ["pages", wsId] });
    },
    onError: (err) => {
      setSaveError(err instanceof ApiError ? err.message : "更新锁定状态失败。");
    },
  });

  const deletePageMutation = useMutation({
    mutationFn: (pageId: string) =>
      api.delete(`/api/v1/workspaces/${wsId}/pages/${pageId}`),
    onSuccess: (_, deletedId) => {
      void queryClient.invalidateQueries({ queryKey: ["pages", wsId] });
      if (selectedPageId === deletedId) {
        baselineRef.current = null;
        setBaseline(null);
        setSelectedPageId(null);
        setSearchParams(
          (prev) => {
            const next = new URLSearchParams(prev);
            next.delete("page");
            return next;
          },
          { replace: true }
        );
      }
      setDeleteTarget(null);
    },
    onError: (err) => {
      setSaveError(err instanceof ApiError ? err.message : "删除文档失败。");
      setDeleteTarget(null);
    },
  });

  const handleSave = useCallback(() => {
    if (!selectedPage || !canEditCurrent || savePageMutation.isPending) return;
    const trimmedTitle = draftTitle.trim();
    if (!trimmedTitle) {
      setSaveStatus("error");
      setSaveError("文档标题不能为空。");
      return;
    }
    if (trimmedTitle.length > 300) {
      setSaveStatus("error");
      setSaveError("文档标题不能超过 300 个字符。");
      return;
    }
    savePageMutation.mutate({
      pageId: selectedPage.id,
      title: trimmedTitle,
      rawTitle: draftTitle,
      content: draftContent,
    });
  }, [selectedPage, canEditCurrent, savePageMutation, draftTitle, draftContent]);

  // Ctrl/Cmd + S shortcut
  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "s") {
        if (!selectedPage || !canEditCurrent) return;
        e.preventDefault();
        handleSave();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [selectedPage, canEditCurrent, handleSave]);

  const handleImageUpload = async (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!file || !wsId || !selectedPage || !canEditCurrent) return;

    setUploading(true);
    setSaveError("");
    try {
      const formData = new FormData();
      formData.append("file", file);
      formData.append("page_id", selectedPage.id);
      if (projId) {
        formData.append("project_id", projId);
      }

      const attachment = await api.upload<Attachment>(
        `/api/v1/workspaces/${wsId}/attachments`,
        formData
      );
      const canonicalUrl = `/api/v1/workspaces/${encodeURIComponent(wsId)}/attachments/${encodeURIComponent(attachment.id)}`;
      const safeAlt = (attachment.filename || file.name).replace(/[\[\]]/g, "");
      const markdownSnippet = `![${safeAlt}](${canonicalUrl})`;

      const textarea = textareaRef.current;
      if (textarea) {
        const start = textarea.selectionStart ?? draftContent.length;
        const end = textarea.selectionEnd ?? draftContent.length;
        const prefix = start > 0 && draftContent[start - 1] !== "\n" ? "\n" : "";
        const suffix = end < draftContent.length && draftContent[end] !== "\n" ? "\n" : "";
        const insertion = `${prefix}${markdownSnippet}${suffix}`;
        const next = draftContent.slice(0, start) + insertion + draftContent.slice(end);
        setDraftContent(next);
        setSaveStatus("dirty");
        requestAnimationFrame(() => {
          const cursor = start + insertion.length;
          textarea.focus();
          textarea.setSelectionRange(cursor, cursor);
        });
      } else {
        setDraftContent((prev) => (prev ? `${prev}\n\n${markdownSnippet}` : markdownSnippet));
        setSaveStatus("dirty");
      }
      if (mode === "preview") {
        setMode("split");
      }
    } catch (err) {
      setSaveError(err instanceof ApiError ? err.message : "图片上传失败，请重试。");
      setSaveStatus("error");
    } finally {
      setUploading(false);
    }
  };

  const openCreateModal = (parentId: string | null) => {
    setCreateParentId(parentId);
    setNewPageTitle("");
    setCreateError("");
    setCreateModalOpen(true);
  };

  const handleCreateSubmit = (e: FormEvent) => {
    e.preventDefault();
    const title = newPageTitle.trim();
    if (!title) {
      setCreateError("请输入文档标题。");
      return;
    }
    if (title.length > 300) {
      setCreateError("文档标题不能超过 300 个字符。");
      return;
    }
    createPageMutation.mutate({
      project_id: projId ?? null,
      parent_id: createParentId,
      title,
      content: "",
    });
  };

  const toggleExpand = (id: string) => {
    setExpanded((prev) => ({ ...prev, [id]: !(prev[id] ?? true) }));
  };

  const renderTreeNodes = (nodes: PageNode[], depth = 0) => {
    return nodes.map((node) => {
      const { page, children } = node;
      const hasChildren = children.length > 0;
      const isExpanded = treeSearch.trim() ? true : (expanded[page.id] ?? true);
      const isSelected = page.id === selectedPageId;
      const canDeleteNode = canWrite && (!page.is_locked || canAdmin);

      return (
        <div key={page.id}>
          <div
            className={cn(
              "group flex items-center gap-1 rounded-md pr-1.5 h-8 text-13 transition-colors",
              isSelected
                ? "bg-accent-subtle text-accent-primary font-medium"
                : "text-secondary hover:text-primary hover:bg-layer-transparent-hover"
            )}
            style={{ paddingLeft: `${depth * 14 + 6}px` }}
          >
            <button
              type="button"
              onClick={(e) => {
                e.stopPropagation();
                if (hasChildren) toggleExpand(page.id);
              }}
              aria-label={isExpanded ? "折叠子文档" : "展开子文档"}
              className={cn(
                "flex h-5 w-5 items-center justify-center rounded shrink-0 text-icon-tertiary hover:text-icon-primary",
                !hasChildren && "invisible pointer-events-none"
              )}
            >
              {isExpanded ? (
                <ChevronDown className="h-3.5 w-3.5" />
              ) : (
                <ChevronRight className="h-3.5 w-3.5" />
              )}
            </button>

            <button
              type="button"
              onClick={() => selectPage(page.id)}
              className="flex flex-1 items-center gap-1.5 min-w-0 h-full text-left"
            >
              <FileText
                className={cn(
                  "h-3.5 w-3.5 shrink-0",
                  isSelected ? "text-accent-primary" : "text-icon-tertiary"
                )}
              />
              <span className="truncate flex-1">{page.title}</span>
              {page.is_locked && (
                <span
                  title="已锁定"
                  className="inline-flex items-center text-warning-primary shrink-0"
                >
                  <Lock className="h-3 w-3" />
                </span>
              )}
            </button>

            {canWrite && (
              <div className="flex items-center gap-0.5 opacity-0 group-hover:opacity-100 focus-within:opacity-100 transition-opacity shrink-0">
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation();
                    openCreateModal(page.id);
                  }}
                  title="新建子文档"
                  aria-label={`在 ${page.title} 下新建子文档`}
                  className="rounded p-1 text-icon-tertiary hover:text-primary hover:bg-layer-2 transition-colors"
                >
                  <Plus className="h-3 w-3" />
                </button>
                {canDeleteNode && (
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      setDeleteTarget(page);
                    }}
                    title="删除文档"
                    aria-label={`删除 ${page.title}`}
                    className="rounded p-1 text-icon-tertiary hover:text-danger-primary hover:bg-danger-subtle transition-colors"
                  >
                    <Trash2 className="h-3 w-3" />
                  </button>
                )}
              </div>
            )}
          </div>

          {hasChildren && isExpanded && (
            <div className="space-y-0.5">{renderTreeNodes(children, depth + 1)}</div>
          )}
        </div>
      );
    });
  };

  if (!wsId) {
    return (
      <div className="p-8">
        <EmptyState
          icon={<FileText className="h-5 w-5" />}
          title="未选择工作区"
          description="请先选择一个工作区以浏览和编辑文档。"
        />
      </div>
    );
  }

  return (
    <div className="flex h-full min-h-0 overflow-hidden bg-canvas">
      {/* Left Pages Tree Sidebar */}
      {sidebarOpen && (
        <aside className="flex w-64 shrink-0 flex-col border-r border-subtle bg-surface-1 h-full">
          <div className="flex items-center justify-between gap-2 px-3 py-3 border-b border-subtle shrink-0">
            <div className="min-w-0">
              <h2 className="text-13 font-semibold text-primary truncate">
                {isProjectMode ? "项目文档" : "工作区文档"}
              </h2>
              <p className="text-11 text-tertiary">{pages.length} 篇文档</p>
            </div>
            {canWrite && (
              <Button
                variant="secondary"
                size="xs"
                onClick={() => openCreateModal(null)}
                title="新建根文档"
              >
                <FilePlus2 className="h-3.5 w-3.5" />
                <span>新建文档</span>
              </Button>
            )}
          </div>

          <div className="px-2.5 py-2 border-b border-subtle shrink-0">
            <Input
              placeholder="筛选文档..."
              value={treeSearch}
              onChange={(e) => setTreeSearch(e.target.value)}
              leftIcon={<Search className="h-3.5 w-3.5" />}
              className="h-7 text-12"
            />
          </div>

          <div className="flex-1 overflow-y-auto scrollbar-sm px-1.5 py-2 space-y-0.5">
            {pagesQuery.isLoading ? (
              <div className="flex items-center justify-center py-10">
                <Spinner size="sm" label="加载文档树..." />
              </div>
            ) : pageTree.length === 0 ? (
              <div className="px-3 py-8 text-center">
                <p className="text-12 text-tertiary">
                  {treeSearch.trim() ? "没有匹配的文档" : "暂无文档"}
                </p>
                {canWrite && !treeSearch.trim() && (
                  <Button
                    variant="ghost"
                    size="sm"
                    className="mt-2"
                    onClick={() => openCreateModal(null)}
                  >
                    <Plus className="h-3.5 w-3.5" />
                    <span>创建第一篇文档</span>
                  </Button>
                )}
              </div>
            ) : (
              renderTreeNodes(pageTree)
            )}
          </div>
        </aside>
      )}

      {/* Main Editor Pane */}
      <div className="flex flex-1 flex-col min-w-0 h-full">
        {/* Top Toolbar */}
        <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2 border-b border-subtle bg-surface-1 shrink-0">
          <div className="flex items-center gap-2 min-w-0">
            <Button
              variant="ghost"
              size="icon"
              onClick={() => setSidebarOpen((o) => !o)}
              title={sidebarOpen ? "隐藏目录" : "显示目录"}
              aria-label={sidebarOpen ? "隐藏目录" : "显示目录"}
            >
              <PanelLeft className="h-4 w-4" />
            </Button>

            {selectedPage && (
              <div className="flex items-center gap-2 min-w-0">
                {selectedPage.is_locked && (
                  <Badge variant="warning" size="sm">
                    <Lock className="h-3 w-3" />
                    <span>已锁定</span>
                  </Badge>
                )}
                <SaveStatusIndicator status={saveStatus} />
                {selectedPage.updated_at && (
                  <span className="hidden md:inline text-11 text-tertiary">
                    更新于 {formatUpdatedAt(selectedPage.updated_at)}
                  </span>
                )}
              </div>
            )}
          </div>

          {selectedPage && (
            <div className="flex flex-wrap items-center gap-1.5">
              {/* Mode switcher */}
              <div
                role="tablist"
                aria-label="编辑模式"
                className="inline-flex items-center rounded-md bg-layer-1 border border-subtle p-0.5"
              >
                {(
                  [
                    { key: "edit", label: "编辑", icon: Pencil },
                    { key: "split", label: "分屏", icon: Columns2 },
                    { key: "preview", label: "预览", icon: Eye },
                  ] as const
                ).map((item) => {
                  const Icon = item.icon;
                  const active = mode === item.key;
                  return (
                    <button
                      key={item.key}
                      type="button"
                      role="tab"
                      aria-selected={active}
                      onClick={() => setMode(item.key)}
                      className={cn(
                        "inline-flex items-center gap-1 rounded px-2 h-6 text-11 font-medium transition-colors",
                        active
                          ? "bg-surface-1 text-primary shadow-raised-100"
                          : "text-secondary hover:text-primary"
                      )}
                    >
                      <Icon className="h-3 w-3" />
                      <span>{item.label}</span>
                    </button>
                  );
                })}
              </div>

              {/* Hidden file input for image upload */}
              <input
                ref={fileInputRef}
                type="file"
                accept="image/png,image/jpeg,image/gif,image/webp,image/*"
                className="hidden"
                onChange={(e) => void handleImageUpload(e)}
              />

              {canEditCurrent && (
                <Button
                  variant="secondary"
                  size="sm"
                  loading={uploading}
                  onClick={() => fileInputRef.current?.click()}
                  title="上传图片并插入 Markdown"
                >
                  <ImagePlus className="h-3.5 w-3.5" />
                  <span className="hidden sm:inline">上传图片</span>
                </Button>
              )}

              {canAdmin && (
                <Button
                  variant="secondary"
                  size="sm"
                  loading={toggleLockMutation.isPending}
                  onClick={() =>
                    toggleLockMutation.mutate({
                      pageId: selectedPage.id,
                      is_locked: !selectedPage.is_locked,
                    })
                  }
                  title={selectedPage.is_locked ? "解锁文档" : "锁定文档"}
                >
                  {selectedPage.is_locked ? (
                    <>
                      <Unlock className="h-3.5 w-3.5" />
                      <span className="hidden sm:inline">解锁</span>
                    </>
                  ) : (
                    <>
                      <Lock className="h-3.5 w-3.5" />
                      <span className="hidden sm:inline">锁定</span>
                    </>
                  )}
                </Button>
              )}

              {canEditCurrent && (
                <Button
                  variant="primary"
                  size="sm"
                  disabled={!isDirty && saveStatus === "saved"}
                  loading={savePageMutation.isPending}
                  onClick={handleSave}
                  title="保存文档 (Ctrl+S)"
                >
                  <Save className="h-3.5 w-3.5" />
                  <span>保存</span>
                </Button>
              )}
            </div>
          )}
        </div>

        {/* Error / lock notice banners */}
        {saveError && (
          <div className="flex items-center justify-between gap-2 px-4 py-2 bg-danger-subtle border-b border-danger-strong/30 text-12 text-danger-primary shrink-0">
            <span className="inline-flex items-center gap-1.5">
              <AlertCircle className="h-3.5 w-3.5 shrink-0" />
              {saveError}
            </span>
            <button type="button" onClick={() => setSaveError("")} aria-label="关闭错误提示">
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        {selectedPage?.is_locked && !canAdmin && (
          <div className="flex items-center gap-2 px-4 py-2 bg-warning-subtle border-b border-subtle text-12 text-warning-primary shrink-0">
            <Lock className="h-3.5 w-3.5 shrink-0" />
            <span>此文档已由管理员锁定，当前为只读视图。</span>
          </div>
        )}

        {/* Content Area */}
        {!selectedPage ? (
          <div className="flex-1 flex items-center justify-center p-8">
            <EmptyState
              icon={<FileText className="h-5 w-5" />}
              title={pages.length === 0 ? "开始编写你的第一篇文档" : "选择一篇文档开始阅读或编辑"}
              description={
                pages.length === 0
                  ? "支持嵌套文档树、Markdown 实时预览、Ctrl+S 保存及图片附件上传。"
                  : "从左侧目录选择文档，或点击下方按钮新建文档。"
              }
              action={
                canWrite ? (
                  <Button variant="primary" onClick={() => openCreateModal(null)}>
                    <FilePlus2 className="h-4 w-4" />
                    <span>新建文档</span>
                  </Button>
                ) : undefined
              }
            />
          </div>
        ) : (
          <div className="flex flex-1 flex-col min-h-0 overflow-hidden">
            {/* Document Title */}
            <div className="px-6 pt-5 pb-3 border-b border-subtle bg-surface-1/40 shrink-0">
              <input
                type="text"
                value={draftTitle}
                readOnly={!canEditCurrent}
                onChange={(e) => setDraftTitle(e.target.value)}
                placeholder="无标题文档"
                aria-label="文档标题"
                maxLength={300}
                className={cn(
                  "w-full bg-transparent text-20 font-semibold text-primary placeholder:text-placeholder outline-none",
                  !canEditCurrent && "cursor-default"
                )}
              />
              {selectedPage.author && (
                <p className="mt-1 text-11 text-tertiary">
                  作者：{selectedPage.author.name}
                  {canEditCurrent && " · 支持 Markdown 与 GFM 语法，按 Ctrl+S 保存"}
                </p>
              )}
            </div>

            {/* Editor / Split / Preview panes */}
            <div
              className={cn(
                "flex-1 min-h-0 grid",
                mode === "split" ? "grid-cols-1 lg:grid-cols-2" : "grid-cols-1"
              )}
            >
              {(mode === "edit" || mode === "split") && (
                <div
                  className={cn(
                    "flex flex-col min-h-0 h-full",
                    mode === "split" && "border-b lg:border-b-0 lg:border-r border-subtle"
                  )}
                >
                  <textarea
                    ref={textareaRef}
                    value={draftContent}
                    readOnly={!canEditCurrent}
                    onChange={(e) => setDraftContent(e.target.value)}
                    placeholder={
                      canEditCurrent
                        ? "使用 Markdown 编写内容... 支持标题、列表、表格、代码块和图片插入。"
                        : "暂无正文内容"
                    }
                    aria-label="Markdown 正文编辑器"
                    className={cn(
                      "flex-1 w-full h-full resize-none bg-canvas px-6 py-4 font-code text-13 leading-6 text-primary placeholder:text-placeholder outline-none scrollbar-sm",
                      !canEditCurrent && "cursor-default opacity-90"
                    )}
                  />
                </div>
              )}

              {(mode === "preview" || mode === "split") && (
                <div className="h-full overflow-y-auto scrollbar-sm px-6 py-4 bg-surface-1/30">
                  {draftContent.trim() ? (
                    <article className="if-prose max-w-none">
                      <ReactMarkdown
                        remarkPlugins={[remarkGfm]}
                        components={MARKDOWN_COMPONENTS}
                      >
                        {draftContent}
                      </ReactMarkdown>
                    </article>
                  ) : (
                    <p className="text-13 text-tertiary italic">预览区域：输入 Markdown 后将在此实时渲染。</p>
                  )}
                </div>
              )}
            </div>
          </div>
        )}
      </div>

      {/* Create Page Modal */}
      <Modal
        open={createModalOpen}
        onClose={() => {
          setCreateModalOpen(false);
          setCreateParentId(null);
          setCreateError("");
        }}
        title={createParentId ? "新建子文档" : "新建文档"}
        description={
          createParentId
            ? `将在「${pageMap.get(createParentId)?.title ?? "父文档"}」下创建子文档。`
            : isProjectMode
              ? "在当前项目中创建新的 Markdown 文档。"
              : "在当前工作区中创建新的共享文档。"
        }
        size="sm"
        footer={
          <>
            <Button
              variant="ghost"
              onClick={() => {
                setCreateModalOpen(false);
                setCreateParentId(null);
                setCreateError("");
              }}
            >
              取消
            </Button>
            <Button
              variant="primary"
              type="submit"
              form="create-page-form"
              loading={createPageMutation.isPending}
            >
              创建文档
            </Button>
          </>
        }
      >
        <form id="create-page-form" onSubmit={handleCreateSubmit} className="space-y-3">
          <Input
            id="new-page-title"
            label="文档标题"
            placeholder="例如：架构设计说明"
            value={newPageTitle}
            maxLength={300}
            autoFocus
            onChange={(e) => setNewPageTitle(e.target.value)}
          />
          {createError && <p className="text-12 text-danger-primary">{createError}</p>}
        </form>
      </Modal>

      {/* Delete Confirmation Modal */}
      <Modal
        open={Boolean(deleteTarget)}
        onClose={() => setDeleteTarget(null)}
        title="确认删除文档"
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setDeleteTarget(null)}>
              取消
            </Button>
            <Button
              variant="danger"
              loading={deletePageMutation.isPending}
              onClick={() => {
                if (deleteTarget) deletePageMutation.mutate(deleteTarget.id);
              }}
            >
              确认删除
            </Button>
          </>
        }
      >
        <p className="text-13 text-secondary">
          确定要删除文档{" "}
          <span className="font-semibold text-primary">{deleteTarget?.title}</span>{" "}
          吗？此操作无法撤销。
        </p>
      </Modal>
    </div>
  );
}

function SaveStatusIndicator({ status }: { status: SaveStatus }) {
  if (status === "saving") {
    return (
      <span className="inline-flex items-center gap-1.5 text-11 text-secondary">
        <Spinner size="xs" />
        <span>保存中...</span>
      </span>
    );
  }
  if (status === "dirty") {
    return (
      <span className="inline-flex items-center gap-1.5 text-11 text-warning-primary">
        <span className="h-1.5 w-1.5 rounded-full bg-warning-primary" />
        <span>未保存</span>
      </span>
    );
  }
  if (status === "error") {
    return (
      <span className="inline-flex items-center gap-1.5 text-11 text-danger-primary">
        <AlertCircle className="h-3 w-3" />
        <span>保存失败</span>
      </span>
    );
  }
  return (
    <span className="inline-flex items-center gap-1 text-11 text-success-primary">
      <Check className="h-3 w-3" />
      <span>已保存</span>
    </span>
  );
}
