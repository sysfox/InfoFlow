import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type FormEvent,
  type ImgHTMLAttributes,
  type ReactNode,
} from "react";
import { useNavigate, useParams, useSearchParams } from "react-router-dom";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import {
  AlertCircle,
  Check,
  ChevronDown,
  ChevronRight,
  Columns2,
  Download,
  Eye,
  FilePlus2,
  FileText,
  History,
  ImagePlus,
  LayoutTemplate,
  ListTree,
  Lock,
  MessageSquare,
  PanelLeft,
  Pencil,
  Plus,
  Save,
  Search,
  Share2,
  Trash2,
  Unlock,
  X,
} from "lucide-react";
import { api, ApiError, buildApiUrl, getApiBaseUrl } from "../../api/client";
import { compareLocaleStrings, getActiveLocale } from "../../i18n/format";
import type { Attachment, Page, Project, SignedAttachmentURL, Workspace } from "../../types/api";
import {
  Avatar,
  Badge,
  Button,
  Drawer,
  EmptyState,
  ImageLightbox,
  Input,
  Modal,
  Skeleton,
  SkeletonText,
  Spinner,
  cn,
} from "../../components/ui";
import {
  PageBacklinksPanel,
  PageCommentsPanel,
  PageReactionsBar,
  PageShareModal,
  PageTemplatesModal,
  PageVersionsDrawer,
  SlashMarkdownEditor,
} from "../page-ext";
import { AiAssistActions } from "../ai-assist";
import { isSafeHttpUrl, isSafeRelativePath, resolveSafeUrl } from "../../lib/safeUrl";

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

function PageMarkdownImage({
  src,
  alt,
  wsId,
  ...props
}: ImgHTMLAttributes<HTMLImageElement> & { wsId?: string }) {
  const { t } = useTranslation("pages");
  const parsedRef = useMemo(() => parseAttachmentImageSrc(src), [src]);
  const crossWorkspace = Boolean(parsedRef && parsedRef.wsId !== wsId);
  const attRef = crossWorkspace ? null : parsedRef;
  const retriedRef = useRef(false);
  const [zoomOpen, setZoomOpen] = useState(false);

  const signQuery = useQuery({
    queryKey: ["attachment-sign", attRef?.wsId, attRef?.attachmentId],
    queryFn: async () => {
      const signed = await api.postData<SignedAttachmentURL>(
        `/api/v1/workspaces/${encodeURIComponent(attRef!.wsId)}/attachments/${encodeURIComponent(attRef!.attachmentId)}/sign`
      );
      const resolved = resolveSafeUrl(signed.url, buildApiUrl);
      if (!resolved) throw new Error("Unsafe signed attachment URL");
      return { ...signed, url: resolved };
    },
    enabled: Boolean(attRef),
    staleTime: 8 * 60 * 1000,
    retry: 1,
  });

  useEffect(() => {
    retriedRef.current = false;
  }, [src]);

  if (crossWorkspace || (!attRef && src && !isSafeHttpUrl(src) && !isSafeRelativePath(src))) {
    return (
      <span className="inline-flex items-center gap-1.5 rounded-lg border border-subtle bg-layer-1 px-3 py-2 my-2 text-12 text-tertiary">
        <AlertCircle className="h-3.5 w-3.5 shrink-0" />
        <span>{alt || t("image.loadFailed")}</span>
      </span>
    );
  }

  if (attRef) {
    if (signQuery.isLoading) {
      return (
        <span className="inline-flex items-center gap-2 rounded-lg border border-subtle bg-layer-1 px-3 py-2 my-2 text-12 text-tertiary">
          <Spinner size="xs" />
          <span>{t("image.loading")}</span>
        </span>
      );
    }
    if (signQuery.isError || !signQuery.data?.url) {
      return (
        <span className="inline-flex items-center gap-1.5 rounded-lg border border-subtle bg-layer-1 px-3 py-2 my-2 text-12 text-tertiary">
          <AlertCircle className="h-3.5 w-3.5 shrink-0" />
          <span>{alt || t("image.loadFailed")}</span>
        </span>
      );
    }
    return (
      <>
        <img
          {...props}
          src={signQuery.data.url}
          alt={alt || ""}
          loading="lazy"
          onClick={() => setZoomOpen(true)}
          onError={() => {
            if (!retriedRef.current) {
              retriedRef.current = true;
              void signQuery.refetch();
            }
          }}
          className="max-w-full cursor-zoom-in rounded-lg border border-subtle my-2"
        />
        {zoomOpen && (
          <ImageLightbox
            src={signQuery.data.url}
            alt={alt || ""}
            onClose={() => setZoomOpen(false)}
          />
        )}
      </>
    );
  }

  return (
    <>
      <img
        {...props}
        src={src}
        alt={alt || ""}
        loading="lazy"
        onClick={() => src && setZoomOpen(true)}
        className="max-w-full cursor-zoom-in rounded-lg border border-subtle my-2"
      />
      {zoomOpen && src && (
        <ImageLightbox src={src} alt={alt || ""} onClose={() => setZoomOpen(false)} />
      )}
    </>
  );
}

interface TocHeading {
  level: 1 | 2 | 3;
  text: string;
  id: string;
}

function slugifyHeading(raw: string): string {
  const cleaned = raw
    .trim()
    .toLowerCase()
    .replace(/[`*_~]/g, "")
    .replace(/[^\p{L}\p{N}\s-]/gu, "")
    .replace(/\s+/g, "-")
    .replace(/-+/g, "-")
    .replace(/^-|-$/g, "");
  return cleaned || "section";
}

function extractMarkdownHeadings(markdown: string): TocHeading[] {
  const headings: TocHeading[] = [];
  const counts = new Map<string, number>();
  let inFence = false;
  for (const line of markdown.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (/^(```|~~~)/.test(trimmed)) {
      inFence = !inFence;
      continue;
    }
    if (inFence) continue;
    const match = /^(#{1,3})\s+(.+?)\s*#*$/.exec(trimmed);
    if (!match) continue;
    const level = match[1].length as 1 | 2 | 3;
    const text = match[2].replace(/[`*_~]/g, "").trim();
    if (!text) continue;
    const base = slugifyHeading(text);
    const seen = counts.get(base) ?? 0;
    counts.set(base, seen + 1);
    const id = seen === 0 ? `wiki-h-${base}` : `wiki-h-${base}-${seen}`;
    headings.push({ level, text, id });
  }
  return headings;
}

function extractNodeText(node: ReactNode): string {
  if (typeof node === "string" || typeof node === "number") return String(node);
  if (Array.isArray(node)) return node.map(extractNodeText).join("");
  if (node && typeof node === "object" && "props" in node) {
    return extractNodeText((node as { props?: { children?: ReactNode } }).props?.children);
  }
  return "";
}

function sanitizeMarkdownFilename(title: string): string {
  const base = title
    .trim()
    .replace(/[<>:"/\\|?*\x00-\x1f]/g, "-")
    .replace(/\s+/g, "-")
    .replace(/-+/g, "-")
    .replace(/^-|-$/g, "")
    .slice(0, 80);
  return `${base || "page"}.md`;
}

function createMarkdownComponents(wsId?: string, headingIdQueue?: () => string | undefined): Components {
  const makeHeading =
    (Tag: "h1" | "h2" | "h3") =>
    ({ children, ...props }: { children?: ReactNode }) => {
      const id = headingIdQueue?.() ?? `wiki-h-${slugifyHeading(extractNodeText(children))}`;
      return (
        <Tag {...props} id={id} className="scroll-mt-4">
          {children}
        </Tag>
      );
    };
  return {
    h1: makeHeading("h1"),
    h2: makeHeading("h2"),
    h3: makeHeading("h3"),
    img: ({ src, alt, ...props }) => <PageMarkdownImage {...props} wsId={wsId} src={src} alt={alt} />,
    a: ({ href, children, ...props }) => {
      const safe =
        Boolean(href) &&
        (isSafeHttpUrl(href) || /^mailto:[^\s\\]+$/i.test(href!) || isSafeRelativePath(href) || href!.startsWith("#"));
      if (!safe) return <span>{children}</span>;
      return (
        <a {...props} href={href} target="_blank" rel="noopener noreferrer">
          {children}
        </a>
      );
    },
  };
}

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
    avatar_url?: string;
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
    nodes.sort((a, b) => compareLocaleStrings(a.page.title, b.page.title));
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
    return d.toLocaleString(getActiveLocale(), {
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
  const { t, i18n } = useTranslation("pages");
  const { t: tExt } = useTranslation("pageExt");
  const { wsId, projId, pageId: routePageId } = useParams<{
    wsId: string;
    projId?: string;
    pageId?: string;
  }>();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const queryClient = useQueryClient();


  const isProjectMode = Boolean(projId);
  const scopeKey = projId ?? "workspace";
  const pageParam = routePageId ?? searchParams.get("page");

  const [selectedPageId, setSelectedPageId] = useState<string | null>(pageParam);
  const [expanded, setExpanded] = useState<Record<string, boolean>>({});
  const [treeSearch, setTreeSearch] = useState("");
  const [isCompactViewport, setIsCompactViewport] = useState(() =>
    typeof window !== "undefined" ? window.innerWidth < 768 : false
  );
  const [tocOpen, setTocOpen] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(() =>
    typeof window !== "undefined" ? window.innerWidth >= 768 : true
  );

  useEffect(() => {
    if (typeof window === "undefined" || typeof window.matchMedia !== "function") return;
    const mq = window.matchMedia("(max-width: 767px)");
    const onChange = (e: MediaQueryListEvent) => setIsCompactViewport(e.matches);
    setIsCompactViewport(mq.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);

  const [draftTitle, setDraftTitle] = useState("");
  const [draftContent, setDraftContent] = useState("");
  const [mode, setMode] = useState<EditorMode>(() =>
    typeof window !== "undefined" && window.innerWidth < 768 ? "preview" : "split"
  );
  const [saveStatus, setSaveStatus] = useState<SaveStatus>("saved");
  const [saveError, setSaveError] = useState("");
  const [uploading, setUploading] = useState(false);

  const [createModalOpen, setCreateModalOpen] = useState(false);
  const [createParentId, setCreateParentId] = useState<string | null>(null);
  const [newPageTitle, setNewPageTitle] = useState("");
  const [createError, setCreateError] = useState("");

  const [deleteTarget, setDeleteTarget] = useState<PageWithAuthor | null>(null);
  const [versionsOpen, setVersionsOpen] = useState(false);
  const [templatesOpen, setTemplatesOpen] = useState(false);
  const [shareOpen, setShareOpen] = useState(false);
  const [sidePanelOpen, setSidePanelOpen] = useState(false);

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

  const pageTree = useMemo(() => buildPageTree(filteredPages), [filteredPages, i18n.language]);

  const selectedPage = selectedPageId ? pageMap.get(selectedPageId) ?? null : null;

  const previewHeadings = useMemo(() => extractMarkdownHeadings(draftContent), [draftContent]);
  const markdownComponents = useMemo(() => {
    let cursor = 0;
    return createMarkdownComponents(wsId, () => previewHeadings[cursor++]?.id);
  }, [wsId, previewHeadings]);

  const handleExportMarkdown = useCallback(() => {
    if (!selectedPage) return;
    const title = draftTitle.trim() || selectedPage.title || "page";
    const body = draftContent.trimStart().startsWith("# ") ? draftContent : `# ${title}\n\n${draftContent}`;
    const blob = new Blob([body], { type: "text/markdown;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const link = document.createElement("a");
    link.href = url;
    link.download = sanitizeMarkdownFilename(title);
    document.body.appendChild(link);
    link.click();
    document.body.removeChild(link);
    window.setTimeout(() => URL.revokeObjectURL(url), 10_000);
  }, [selectedPage, draftTitle, draftContent]);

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
  const effectiveMode: EditorMode = !canEditCurrent
    ? "preview"
    : isCompactViewport && mode === "split"
      ? "edit"
      : mode;

  useEffect(() => {
    if (routePageId) {
      setSelectedPageId(routePageId);
    }
  }, [routePageId]);

  const selectPage = useCallback(
    (nextId: string) => {
      if (typeof window !== "undefined" && window.innerWidth < 768) {
        setSidebarOpen(false);
      }
      if (nextId === selectedPageId) return;
      if (isDirty && canEditCurrent) {
        const proceed = window.confirm(t("confirmLeaveUnsaved"));
        if (!proceed) return;
      }
      setSelectedPageId(nextId);
      if (routePageId && wsId) {
        const basePath = projId
          ? `/w/${encodeURIComponent(wsId)}/projects/${encodeURIComponent(projId)}/pages`
          : `/w/${encodeURIComponent(wsId)}/pages`;
        navigate(`${basePath}/${encodeURIComponent(nextId)}`, { replace: true });
      } else {
        setSearchParams(
          (prev) => {
            const next = new URLSearchParams(prev);
            next.set("page", nextId);
            return next;
          },
          { replace: true }
        );
      }
    },
    [selectedPageId, isDirty, canEditCurrent, routePageId, wsId, projId, navigate, setSearchParams, t]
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
      setMode(typeof window !== "undefined" && window.innerWidth < 768 ? "edit" : "split");
      if (typeof window !== "undefined" && window.innerWidth < 768) {
        setSidebarOpen(false);
      }
    },
    onError: (err) => {
      setCreateError(err instanceof ApiError ? err.message : t("errors.createFailed"));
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
      setSaveError(err instanceof ApiError ? err.message : t("errors.saveFailed"));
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
      setSaveError(err instanceof ApiError ? err.message : t("errors.lockFailed"));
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
      setSaveError(err instanceof ApiError ? err.message : t("errors.deleteFailed"));
      setDeleteTarget(null);
    },
  });

  const handleSave = useCallback(() => {
    if (!selectedPage || !canEditCurrent || savePageMutation.isPending) return;
    const trimmedTitle = draftTitle.trim();
    if (!trimmedTitle) {
      setSaveStatus("error");
      setSaveError(t("errors.titleRequired"));
      return;
    }
    if (trimmedTitle.length > 300) {
      setSaveStatus("error");
      setSaveError(t("errors.titleTooLong"));
      return;
    }
    savePageMutation.mutate({
      pageId: selectedPage.id,
      title: trimmedTitle,
      rawTitle: draftTitle,
      content: draftContent,
    });
  }, [selectedPage, canEditCurrent, savePageMutation, draftTitle, draftContent, t]);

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
      setSaveError(err instanceof ApiError ? err.message : t("errors.imageUploadFailed"));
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
      setCreateError(t("errors.titleInputRequired"));
      return;
    }
    if (title.length > 300) {
      setCreateError(t("errors.titleTooLong"));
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
              "group flex items-center gap-1 rounded-md pr-1.5 min-h-9 md:min-h-8 h-9 md:h-8 text-13 transition-colors",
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
              aria-label={isExpanded ? t("sidebar.collapseChild") : t("sidebar.expandChild")}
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
              title={page.title}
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
                  title={t("sidebar.locked")}
                  className="inline-flex items-center text-warning-primary shrink-0"
                >
                  <Lock className="h-3 w-3" />
                </span>
              )}
            </button>

            {canWrite && (
              <div className="flex items-center gap-0.5 opacity-100 md:opacity-0 md:group-hover:opacity-100 md:focus-within:opacity-100 transition-opacity shrink-0">
                <button
                  type="button"
                  onClick={(e) => {
                    e.stopPropagation();
                    openCreateModal(page.id);
                  }}
                  title={t("sidebar.newSubpage")}
                  aria-label={t("sidebar.newSubpageAria", { title: page.title })}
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
                    title={t("sidebar.deletePage")}
                    aria-label={t("sidebar.deletePageAria", { title: page.title })}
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
          title={t("editor.noWorkspaceTitle")}
        />
      </div>
    );
  }

  const sidebarContent = (showMobileClose: boolean) => (
    <>
      <div className="flex items-center justify-between gap-2 px-3 py-3 border-b border-subtle shrink-0">
        <div className="min-w-0">
          <h2 className="text-13 font-semibold text-primary truncate">
            {isProjectMode ? t("sidebar.projectDocs") : t("sidebar.workspaceDocs")}
          </h2>
          <p className="text-11 text-tertiary">{t("sidebar.count", { count: pages.length })}</p>
        </div>
        <div className="flex items-center gap-1 shrink-0">
          {canWrite && (
            <Button
              variant="secondary"
              size="xs"
              onClick={() => openCreateModal(null)}
              title={t("sidebar.newRootTitle")}
            >
              <FilePlus2 className="h-3.5 w-3.5" />
              <span>{t("sidebar.newPage")}</span>
            </Button>
          )}
          {showMobileClose && (
            <button
              type="button"
              onClick={() => setSidebarOpen(false)}
              aria-label={t("toolbar.hideSidebar")}
              className="if-touch-target inline-flex h-9 w-9 items-center justify-center rounded-md text-icon-tertiary hover:text-icon-primary hover:bg-layer-transparent-hover"
            >
              <X className="h-4 w-4" />
            </button>
          )}
        </div>
      </div>

      <div className="px-2.5 py-2 border-b border-subtle shrink-0">
        <Input
          placeholder={t("sidebar.filterPlaceholder")}
          value={treeSearch}
          onChange={(e) => setTreeSearch(e.target.value)}
          leftIcon={<Search className="h-3.5 w-3.5" />}
          className="h-9 md:h-7 text-12"
        />
      </div>

      <div className="flex-1 overflow-y-auto overscroll-contain scrollbar-sm px-1.5 py-2 space-y-0.5">
        {pagesQuery.isLoading ? (
          <div className="space-y-1.5 px-1.5 py-1">
            {Array.from({ length: 6 }).map((_, i) => (
              <Skeleton key={i} rounded="md" className="h-8 md:h-7 w-full" />
            ))}
          </div>
        ) : pageTree.length === 0 ? (
          <div className="px-3 py-8 text-center">
            <p className="text-12 text-tertiary">
              {treeSearch.trim() ? t("sidebar.noMatches") : t("sidebar.empty")}
            </p>
            {canWrite && !treeSearch.trim() && (
              <Button
                variant="ghost"
                size="sm"
                className="mt-2"
                onClick={() => openCreateModal(null)}
              >
                <Plus className="h-3.5 w-3.5" />
                <span>{t("sidebar.createFirst")}</span>
              </Button>
            )}
          </div>
        ) : (
          renderTreeNodes(pageTree)
        )}
      </div>
    </>
  );

  return (
    <div className="flex h-full min-h-0 overflow-hidden bg-canvas">
      {/* Desktop docked Pages Tree Sidebar */}
      {sidebarOpen && !isCompactViewport && (
        <aside className="hidden md:flex w-64 shrink-0 flex-col border-r border-subtle bg-surface-1 h-full">
          {sidebarContent(false)}
        </aside>
      )}

      {/* Mobile animated Drawer Pages Tree */}
      {isCompactViewport && (
        <Drawer
          open={sidebarOpen}
          onClose={() => setSidebarOpen(false)}
          side="left"
          size="sm"
          mobilePlacement="side"
          swipeToClose
          ariaLabel={isProjectMode ? t("sidebar.projectDocs") : t("sidebar.workspaceDocs")}
          header={null}
          bodyClassName="flex flex-col overflow-hidden"
        >
          {sidebarContent(true)}
        </Drawer>
      )}

      {/* Main Editor Pane */}
      <div className="flex flex-1 flex-col min-w-0 h-full">
        {/* Top Toolbar (wraps cleanly if narrow, never overlaps) */}
        <div className="flex flex-wrap items-center justify-between gap-x-2 gap-y-1.5 px-2.5 sm:px-4 py-1.5 sm:py-2 border-b border-subtle bg-surface-1 shrink-0 min-w-0">
          <div className="flex items-center gap-1.5 sm:gap-2 min-w-0 shrink-0">
            <Button
              variant="ghost"
              size="icon"
              className="shrink-0"
              onClick={() => setSidebarOpen((o) => !o)}
              title={sidebarOpen ? t("toolbar.hideSidebar") : t("toolbar.showSidebar")}
              aria-label={sidebarOpen ? t("toolbar.hideSidebar") : t("toolbar.showSidebar")}
            >
              <PanelLeft className="h-4 w-4" />
            </Button>

            {selectedPage && (
              <div className="flex items-center gap-1.5 sm:gap-2 min-w-0 shrink-0">
                {selectedPage.is_locked && (
                  <Badge variant="warning" size="sm" className="shrink-0 whitespace-nowrap">
                    <Lock className="h-3 w-3 shrink-0" />
                    <span className="hidden sm:inline">{t("toolbar.locked")}</span>
                  </Badge>
                )}
                {!isCompactViewport && canEditCurrent && <SaveStatusIndicator status={saveStatus} />}
              </div>
            )}
          </div>

          {selectedPage && (
            <div className="flex flex-wrap items-center justify-end gap-1 sm:gap-1.5 min-w-0 max-w-full ml-auto">
              {/* Mode switcher (Split hidden below md; hidden for read-only users) */}
              {canEditCurrent && (
                <div
                  role="tablist"
                  aria-label={t("toolbar.editModeAria")}
                  className="inline-flex shrink-0 items-center rounded-md bg-layer-1 border border-subtle p-0.5"
                >
                  {(
                    [
                      { key: "edit", label: t("toolbar.modes.edit"), icon: Pencil },
                      { key: "split", label: t("toolbar.modes.split"), icon: Columns2 },
                      { key: "preview", label: t("toolbar.modes.preview"), icon: Eye },
                    ] as const
                  ).map((item) => {
                    const Icon = item.icon;
                    const active = effectiveMode === item.key;
                    return (
                      <button
                        key={item.key}
                        type="button"
                        role="tab"
                        aria-selected={active}
                        aria-label={item.label}
                        title={item.label}
                        onClick={() => setMode(item.key)}
                        className={cn(
                          "items-center gap-1 rounded px-2 h-8 sm:h-6 text-11 font-medium transition-colors whitespace-nowrap",
                          item.key === "split" ? "hidden md:inline-flex" : "inline-flex",
                          active
                            ? "bg-surface-1 text-primary shadow-raised-100"
                            : "text-secondary hover:text-primary"
                        )}
                      >
                        <Icon className="h-3.5 w-3.5 sm:h-3 sm:w-3" />
                        <span className="hidden sm:inline">{item.label}</span>
                      </button>
                    );
                  })}
                </div>
              )}

              {/* Hidden file input for image upload */}
              <input
                ref={fileInputRef}
                type="file"
                accept="image/png,image/jpeg,image/gif,image/webp,image/*"
                className="hidden"
                onChange={(e) => void handleImageUpload(e)}
              />

              {wsId && (
                <AiAssistActions
                  wsId={wsId}
                  mode="page"
                  pageId={selectedPage.id}
                  title={draftTitle}
                  content={draftContent}
                  hideWhenDisabled
                />
              )}

              {canWrite && (
                <Button
                  variant="ghost"
                  size="icon"
                  onClick={() => setTemplatesOpen(true)}
                  title={tExt("templates.title")}
                  aria-label={tExt("templates.title")}
                >
                  <LayoutTemplate className="h-3.5 w-3.5" />
                </Button>
              )}

              <Button
                variant="ghost"
                size="icon"
                onClick={() => setVersionsOpen(true)}
                title={tExt("versions.title")}
                aria-label={tExt("versions.title")}
              >
                <History className="h-3.5 w-3.5" />
              </Button>

              <Button
                variant="ghost"
                size="icon"
                onClick={() => setSidePanelOpen(true)}
                title={tExt("comments.title")}
                aria-label={tExt("comments.title")}
              >
                <MessageSquare className="h-3.5 w-3.5" />
              </Button>

              <Button
                variant="ghost"
                size="icon"
                onClick={handleExportMarkdown}
                title={t("toolbar.exportMarkdown")}
                aria-label={t("toolbar.exportMarkdown")}
              >
                <Download className="h-3.5 w-3.5" />
              </Button>

              {canEditCurrent && (
                <Button
                  variant="ghost"
                  size="icon"
                  onClick={() => setShareOpen(true)}
                  title={tExt("shares.title")}
                  aria-label={tExt("shares.title")}
                >
                  <Share2 className="h-3.5 w-3.5" />
                </Button>
              )}

              {canEditCurrent && (
                <Button
                  variant="secondary"
                  size="sm"
                  loading={uploading}
                  onClick={() => fileInputRef.current?.click()}
                  title={t("toolbar.uploadImageTitle")}
                  aria-label={t("toolbar.uploadImage")}
                  className="shrink-0 px-2 xl:px-2.5"
                >
                  <ImagePlus className="h-3.5 w-3.5" />
                  <span className="hidden xl:inline">{t("toolbar.uploadImage")}</span>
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
                  title={selectedPage.is_locked ? t("toolbar.unlockTitle") : t("toolbar.lockTitle")}
                  aria-label={selectedPage.is_locked ? t("toolbar.unlock") : t("toolbar.lock")}
                  className="shrink-0 px-2 xl:px-2.5"
                >
                  {selectedPage.is_locked ? (
                    <>
                      <Unlock className="h-3.5 w-3.5" />
                      <span className="hidden xl:inline">{t("toolbar.unlock")}</span>
                    </>
                  ) : (
                    <>
                      <Lock className="h-3.5 w-3.5" />
                      <span className="hidden xl:inline">{t("toolbar.lock")}</span>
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
                  title={t("toolbar.saveTitle")}
                  className="shrink-0 px-2.5 whitespace-nowrap"
                >
                  <Save className="h-3.5 w-3.5" />
                  <span>{t("toolbar.save")}</span>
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
            <button type="button" onClick={() => setSaveError("")} aria-label={t("toolbar.dismissError")}>
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
        )}

        {selectedPage?.is_locked && !canAdmin && (
          <div className="flex items-center gap-2 px-4 py-2 bg-warning-subtle border-b border-subtle text-12 text-warning-primary shrink-0">
            <Lock className="h-3.5 w-3.5 shrink-0" />
            <span>{t("editor.lockedReadOnlyNotice")}</span>
          </div>
        )}

        {/* Content Area */}
        {pagesQuery.isLoading ? (
          <div className="flex-1 p-5 sm:p-6 space-y-5 max-w-4xl">
            <Skeleton rounded="md" className="h-7 w-1/2" />
            <SkeletonText lines={6} />
            <Skeleton rounded="lg" className="h-36 w-full" />
          </div>
        ) : !selectedPage ? (
          <div className="flex-1 flex items-center justify-center p-8">
            <EmptyState
              icon={<FileText className="h-5 w-5" />}
              title={pages.length === 0 ? t("editor.emptyStartTitle") : t("editor.emptySelectTitle")}
              action={
                canWrite ? (
                  <Button variant="primary" onClick={() => openCreateModal(null)}>
                    <FilePlus2 className="h-4 w-4" />
                    <span>{t("editor.newPage")}</span>
                  </Button>
                ) : undefined
              }
            />
          </div>
        ) : (
          <div key={selectedPage.id} className="if-tab-enter flex flex-1 flex-col min-h-0 overflow-hidden">
            {/* Document Title */}
            <div className="px-4 sm:px-6 pt-4 sm:pt-5 pb-3 border-b border-subtle bg-surface-1/40 shrink-0">
              <input
                type="text"
                value={draftTitle}
                readOnly={!canEditCurrent}
                onChange={(e) => setDraftTitle(e.target.value)}
                placeholder={t("editor.titlePlaceholder")}
                aria-label={t("editor.titleAria")}
                maxLength={300}
                className={cn(
                  "w-full bg-transparent text-20 font-semibold text-primary placeholder:text-placeholder outline-none",
                  !canEditCurrent && "cursor-default"
                )}
              />
              <div className="mt-1 flex flex-wrap items-center justify-between gap-x-3 gap-y-1 text-11 text-tertiary">
                <div className="flex items-center gap-2 min-w-0">
                  {selectedPage.author ? (
                    <span className="inline-flex items-center gap-1.5 min-w-0">
                      <Avatar
                        name={selectedPage.author.name}
                        color={selectedPage.author.avatar_color}
                        src={selectedPage.author.avatar_url}
                        size="xs"
                      />
                      <span className="truncate">
                        {t("editor.authorLine", { name: selectedPage.author.name })}
                      </span>
                    </span>
                  ) : null}
                  {selectedPage.updated_at && (
                    <span className="whitespace-nowrap truncate text-tertiary tabular-nums">
                      {t("toolbar.updatedAt", { time: formatUpdatedAt(selectedPage.updated_at) })}
                    </span>
                  )}
                </div>
                {isCompactViewport && canEditCurrent && (
                  <span className="shrink-0">
                    <SaveStatusIndicator status={saveStatus} />
                  </span>
                )}
              </div>
              {wsId && (
                <div className="mt-2">
                  <PageReactionsBar
                    workspaceId={wsId}
                    pageId={selectedPage.id}
                    canWrite={canWrite}
                  />
                </div>
              )}
            </div>

            {/* Editor / Split / Preview panes */}
            <div
              key={effectiveMode}
              className={cn(
                "if-tab-enter flex-1 min-h-0 grid",
                effectiveMode === "split" ? "grid-cols-1 lg:grid-cols-2" : "grid-cols-1"
              )}
            >
              {(effectiveMode === "edit" || effectiveMode === "split") && (
                <div
                  className={cn(
                    "flex flex-col min-h-0 h-full overflow-y-auto scrollbar-sm px-4 sm:px-6 py-4 pb-[max(1.5rem,env(safe-area-inset-bottom))]",
                    effectiveMode === "split" && "border-b lg:border-b-0 lg:border-r border-subtle"
                  )}
                >
                  <SlashMarkdownEditor
                    value={draftContent}
                    onChange={(next) => setDraftContent(next)}
                    readOnly={!canEditCurrent}
                    showToc={effectiveMode === "edit"}
                    textareaRef={textareaRef}
                    ariaLabel={t("editor.bodyAria")}
                    placeholder={
                      canEditCurrent
                        ? t("editor.bodyPlaceholderEditable")
                        : t("editor.bodyPlaceholderReadonly")
                    }
                    className="flex-1 min-h-0 h-full [&_textarea]:h-full [&_textarea]:min-h-[320px] [&_textarea]:resize-none [&_textarea]:rounded-none [&_textarea]:border-0 [&_textarea]:bg-transparent [&_textarea]:shadow-none [&_textarea]:focus:ring-0 [&_textarea]:focus:border-transparent [&_textarea]:p-0"
                  />
                </div>
              )}

              {(effectiveMode === "preview" || effectiveMode === "split") && (
                <div className="h-full overflow-y-auto scrollbar-sm px-4 sm:px-6 py-4 pb-[max(1.5rem,env(safe-area-inset-bottom))] bg-surface-1/30">
                  {previewHeadings.length >= 2 && (
                    <div className="mb-4 rounded-md border border-subtle bg-layer-1/80">
                      <button
                        type="button"
                        onClick={() => setTocOpen((v) => !v)}
                        aria-expanded={tocOpen}
                        className="flex w-full items-center justify-between px-3 py-1.5 text-12 font-medium text-secondary hover:text-primary transition-colors"
                      >
                        <span className="inline-flex items-center gap-1.5">
                          <ListTree className="h-3.5 w-3.5 text-icon-tertiary" />
                          {t("toolbar.tocTitle")}
                          <span className="text-11 text-tertiary">({previewHeadings.length})</span>
                        </span>
                        {tocOpen ? (
                          <ChevronDown className="h-3.5 w-3.5 text-icon-tertiary" />
                        ) : (
                          <ChevronRight className="h-3.5 w-3.5 text-icon-tertiary" />
                        )}
                      </button>
                      {tocOpen && (
                        <nav
                          aria-label={t("toolbar.tocTitle")}
                          className="border-t border-subtle px-2 py-1.5 space-y-0.5 max-h-56 overflow-y-auto scrollbar-sm"
                        >
                          {previewHeadings.map((h) => (
                            <button
                              key={h.id}
                              type="button"
                              onClick={() => {
                                const el = document.getElementById(h.id);
                                el?.scrollIntoView({ behavior: "smooth", block: "start" });
                              }}
                              className={cn(
                                "block w-full truncate rounded px-2 py-1 text-left text-12 text-secondary hover:bg-surface-1 hover:text-primary transition-colors",
                                h.level === 2 && "pl-5",
                                h.level === 3 && "pl-8 text-11 text-tertiary"
                              )}
                            >
                              {h.text}
                            </button>
                          ))}
                        </nav>
                      )}
                    </div>
                  )}
                  {draftContent.trim() ? (
                    <article className="if-prose max-w-none">
                      <ReactMarkdown
                        remarkPlugins={[remarkGfm]}
                        components={markdownComponents}
                      >
                        {draftContent}
                      </ReactMarkdown>
                    </article>
                  ) : (
                    <p className="text-13 text-tertiary italic">{t("editor.previewEmpty")}</p>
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
        title={createParentId ? t("createModal.titleSub") : t("createModal.titleRoot")}
        description={
          createParentId
            ? t("createModal.descSub", {
                parent: pageMap.get(createParentId)?.title ?? t("createModal.parentFallback"),
              })
            : undefined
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
              {t("createModal.cancel")}
            </Button>
            <Button
              variant="primary"
              type="submit"
              form="create-page-form"
              loading={createPageMutation.isPending}
            >
              {t("createModal.submit")}
            </Button>
          </>
        }
      >
        <form id="create-page-form" onSubmit={handleCreateSubmit} className="space-y-3">
          <Input
            id="new-page-title"
            label={t("createModal.titleLabel")}
            placeholder={t("createModal.titlePlaceholder")}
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
        title={t("deleteModal.title")}
        size="sm"
        footer={
          <>
            <Button variant="ghost" onClick={() => setDeleteTarget(null)}>
              {t("deleteModal.cancel")}
            </Button>
            <Button
              variant="danger"
              loading={deletePageMutation.isPending}
              onClick={() => {
                if (deleteTarget) deletePageMutation.mutate(deleteTarget.id);
              }}
            >
              {t("deleteModal.confirm")}
            </Button>
          </>
        }
      >
        <p className="text-13 text-secondary">
          {t("deleteModal.bodyBefore")}
          <span className="font-semibold text-primary">{deleteTarget?.title}</span>
          {t("deleteModal.bodyAfter")}
        </p>
      </Modal>

      {wsId && selectedPage && (
        <>
          <PageVersionsDrawer
            open={versionsOpen}
            onClose={() => setVersionsOpen(false)}
            workspaceId={wsId}
            pageId={selectedPage.id}
            currentContent={draftContent}
            canWrite={canEditCurrent}
            onRestored={() => {
              void queryClient.invalidateQueries({ queryKey: ["pages", wsId] });
            }}
          />

          <PageShareModal
            open={shareOpen}
            onClose={() => setShareOpen(false)}
            workspaceId={wsId}
            pageId={selectedPage.id}
          />

          <Drawer
            open={sidePanelOpen}
            onClose={() => setSidePanelOpen(false)}
            title={tExt("comments.title")}
            size="md"
          >
            <div className="flex flex-col gap-6 p-4">
              <PageBacklinksPanel workspaceId={wsId} pageId={selectedPage.id} />
              <div className="border-t border-subtle pt-4">
                <PageCommentsPanel
                  workspaceId={wsId}
                  pageId={selectedPage.id}
                  canWrite={canWrite}
                />
              </div>
            </div>
          </Drawer>
        </>
      )}

      {wsId && (
        <PageTemplatesModal
          open={templatesOpen}
          onClose={() => setTemplatesOpen(false)}
          workspaceId={wsId}
          projectId={projId ?? null}
          parentId={selectedPage?.id ?? null}
          canWrite={canWrite}
          onInstantiated={(created) => {
            void queryClient.invalidateQueries({ queryKey: ["pages", wsId] });
            setSelectedPageId(created.id);
            setSearchParams(
              (prev) => {
                const next = new URLSearchParams(prev);
                next.set("page", created.id);
                return next;
              },
              { replace: true }
            );
          }}
        />
      )}
    </div>
  );
}

function SaveStatusIndicator({ status }: { status: SaveStatus }) {
  const { t } = useTranslation("pages");
  if (status === "saving") {
    return (
      <span className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap text-11 text-secondary">
        <Spinner size="xs" />
        <span>{t("status.saving")}</span>
      </span>
    );
  }
  if (status === "dirty") {
    return (
      <span className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap text-11 text-warning-primary">
        <span className="h-1.5 w-1.5 shrink-0 rounded-full bg-warning-primary" />
        <span>{t("status.dirty")}</span>
      </span>
    );
  }
  if (status === "error") {
    return (
      <span className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap text-11 text-danger-primary">
        <AlertCircle className="h-3 w-3 shrink-0" />
        <span>{t("status.error")}</span>
      </span>
    );
  }
  return (
    <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap text-11 text-success-primary">
      <Check className="h-3 w-3 shrink-0" />
      <span>{t("status.saved")}</span>
    </span>
  );
}
