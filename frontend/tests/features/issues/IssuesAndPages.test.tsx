import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import type { DndContextProps, DragEndEvent, DragOverEvent, DragStartEvent } from "@dnd-kit/core";
import { AuthProvider } from "../../../src/hooks/useAuth";
import { CreateIssueModal } from "../../../src/features/issues/CreateIssueModal";
import { KanbanView } from "../../../src/features/issues/KanbanView";
import { ProjectIssuesPage } from "../../../src/features/issues/ProjectIssuesPage";
import { TableView } from "../../../src/features/issues/TableView";
import { PagesPage } from "../../../src/features/pages/PagesPage";
import type {
  IssueItem,
  Label,
  ProjectDetailResponse,
  State,
} from "../../../src/features/issues/types";
import type { Attachment, Page, Workspace } from "../../../src/types/api";

// Capture DndContext drag handlers while keeping real @dnd-kit/core hooks & rendering intact
let latestDndHandlers: Pick<DndContextProps, "onDragStart" | "onDragOver" | "onDragEnd" | "onDragCancel"> = {};

vi.mock("@dnd-kit/core", async () => {
  const actual = await vi.importActual<typeof import("@dnd-kit/core")>("@dnd-kit/core");
  const RealDndContext = actual.DndContext;
  return {
    ...actual,
    DndContext: (props: DndContextProps) => {
      latestDndHandlers = {
        onDragStart: props.onDragStart,
        onDragOver: props.onDragOver,
        onDragEnd: props.onDragEnd,
        onDragCancel: props.onDragCancel,
      };
      return <RealDndContext {...props} />;
    },
  };
});

const STATES: State[] = [
  {
    id: "st-todo",
    project_id: "p-1",
    name: "Todo",
    color: "#64748b",
    state_group: "unstarted",
    position: "a",
    is_default: true,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  },
  {
    id: "st-progress",
    project_id: "p-1",
    name: "In Progress",
    color: "#3b82f6",
    state_group: "started",
    position: "b",
    is_default: false,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  },
  {
    id: "st-done",
    project_id: "p-1",
    name: "Done",
    color: "#10b981",
    state_group: "completed",
    position: "c",
    is_default: false,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  },
];

const LABELS: Label[] = [
  {
    id: "lbl-bug",
    project_id: "p-1",
    name: "Bug",
    color: "#ef4444",
    created_at: "2026-01-01T00:00:00Z",
  },
  {
    id: "lbl-sec",
    project_id: "p-1",
    name: "Security",
    color: "#f59e0b",
    created_at: "2026-01-01T00:00:00Z",
  },
];

function makeIssue(overrides: Partial<IssueItem> & Pick<IssueItem, "id" | "sequence_id" | "identifier" | "title" | "state_id" | "position">): IssueItem {
  return {
    workspace_id: "ws-1",
    project_id: "p-1",
    description: "",
    priority: "medium",
    assignee_id: null,
    reporter_id: "u-1",
    parent_id: null,
    start_date: null,
    due_date: null,
    estimate: null,
    labels: [],
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

function makeProjectDetail(canWrite: boolean): ProjectDetailResponse {
  return {
    id: "p-1",
    workspace_id: "ws-1",
    name: "Core Platform",
    identifier: "INF",
    description: "",
    icon: "",
    is_private: false,
    is_archived: false,
    issue_counter: 3,
    created_by: "u-1",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    states: STATES,
    labels: LABELS,
    access: {
      workspace_role: canWrite ? "member" : "guest",
      project_role: canWrite ? "member" : "viewer",
      is_private: false,
      can_read: true,
      can_write: canWrite,
      can_admin: false,
      can_delete_project: false,
    },
  };
}

function okJson(payload: unknown, status = 200) {
  return new Response(JSON.stringify(payload), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function createQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

describe("TableView & ProjectIssuesPage filter refresh behavior", () => {
  beforeEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  afterEach(() => {
    localStorage.clear();
    vi.restoreAllMocks();
  });

  it("refreshes filtered TableView list after inline quick state update so moved issue leaves filtered results", async () => {
    let issuesStore: IssueItem[] = [
      makeIssue({ id: "iss-1", sequence_id: 1, identifier: "INF-1", title: "Fix cookie header", state_id: "st-todo", position: "a" }),
      makeIssue({ id: "iss-2", sequence_id: 2, identifier: "INF-2", title: "Add Vitest suite", state_id: "st-todo", position: "b" }),
      makeIssue({ id: "iss-3", sequence_id: 3, identifier: "INF-3", title: "Ship release", state_id: "st-done", position: "a" }),
    ];

    const listFetches: string[] = [];

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const parsed = new URL(url, "http://localhost");
      const method = init?.method ?? "GET";

      if (parsed.pathname === "/api/v1/system/status") {
        return okJson({
          data: { name: "InfoFlow", initialized: true, registration_open: false, ui_embedded: true },
        });
      }
      if (parsed.pathname === "/api/v1/auth/me") {
        return okJson({
          data: {
            id: "u-1",
            email: "alice@example.com",
            name: "Alice",
            avatar_color: "#3b82f6",
            is_active: true,
            created_at: "2026-01-01T00:00:00Z",
            updated_at: "2026-01-01T00:00:00Z",
          },
        });
      }
      if (parsed.pathname === "/api/v1/workspaces/ws-1/projects/p-1" && method === "GET") {
        return okJson({ data: makeProjectDetail(true) });
      }
      if (parsed.pathname === "/api/v1/workspaces/ws-1/members") {
        return okJson({ data: [] });
      }
      if (parsed.pathname.endsWith("/cycles") || parsed.pathname.endsWith("/modules")) {
        return okJson({ data: [] });
      }
      if (parsed.pathname === "/api/v1/workspaces/ws-1/projects/p-1/issues" && method === "GET") {
        listFetches.push(parsed.search);
        const filterState = parsed.searchParams.get("state_id");
        const filtered = filterState
          ? issuesStore.filter((i) => i.state_id === filterState)
          : issuesStore;
        return okJson({
          data: filtered,
          meta: { total: filtered.length, limit: 500, offset: 0 },
        });
      }
      if (
        parsed.pathname === "/api/v1/workspaces/ws-1/projects/p-1/issues/iss-1" &&
        method === "PATCH"
      ) {
        const patch = JSON.parse(String(init?.body)) as { state_id?: string };
        issuesStore = issuesStore.map((i) =>
          i.id === "iss-1" ? { ...i, state_id: patch.state_id ?? i.state_id } : i
        );
        const updated = issuesStore.find((i) => i.id === "iss-1")!;
        return okJson({ data: updated });
      }
      return okJson({ error: { code: "NOT_FOUND", message: `unexpected ${url}` } }, 404);
    });

    const qc = createQueryClient();
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={qc}>
        <AuthProvider>
          <MemoryRouter initialEntries={["/w/ws-1/projects/p-1/issues?view=table"]}>
            <Routes>
              <Route path="/w/:wsId/projects/:projId/issues" element={<ProjectIssuesPage />} />
            </Routes>
          </MemoryRouter>
        </AuthProvider>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Fix cookie header")).toBeInTheDocument();
    expect(screen.getByText("Ship release")).toBeInTheDocument();

    // Open filters and filter by state = Todo
    await user.click(screen.getByRole("button", { name: /Filters/ }));
    await user.selectOptions(screen.getByLabelText("Filter by state"), "st-todo");

    await waitFor(() => expect(screen.queryByText("Ship release")).not.toBeInTheDocument());
    expect(screen.getByText("Fix cookie header")).toBeInTheDocument();
    expect(screen.getByText("Add Vitest suite")).toBeInTheDocument();

    const fetchesBeforeUpdate = listFetches.length;

    // Inline quick-update INF-1 from Todo -> Done in TableView
    await user.selectOptions(screen.getByLabelText("State for INF-1"), "st-done");

    // Invalidation refetches the filtered Todo list and removes INF-1 from the filtered table
    await waitFor(() => {
      expect(listFetches.length).toBeGreaterThan(fetchesBeforeUpdate);
      expect(screen.queryByText("Fix cookie header")).not.toBeInTheDocument();
    });
    expect(screen.getByText("Add Vitest suite")).toBeInTheDocument();
  });

  it("hides inline edit selects in TableView when canWrite is false (viewer/guest)", () => {
    const onSelect = vi.fn();
    const onQuickUpdate = vi.fn();
    const issue = makeIssue({
      id: "iss-ro",
      sequence_id: 1,
      identifier: "INF-1",
      title: "Readonly task",
      state_id: "st-todo",
      position: "a",
    });

    render(
      <TableView
        states={STATES}
        issues={[issue]}
        canWrite={false}
        onSelectIssue={onSelect}
        onQuickUpdateIssue={onQuickUpdate}
      />
    );

    expect(screen.getByText("Readonly task")).toBeInTheDocument();
    expect(screen.queryByLabelText("State for INF-1")).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Priority for INF-1")).not.toBeInTheDocument();
  });
});

describe("CreateIssueModal state reset across opens", () => {
  it("resets form inputs, description preview tab, labels, state default, and validation error on reopen", async () => {
    const onClose = vi.fn();
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    const user = userEvent.setup();

    const baseProps = {
      onClose,
      states: STATES,
      labels: LABELS,
      members: [],
      cycles: [],
      modules: [],
      onSubmit,
    };

    const { rerender } = render(
      <CreateIssueModal {...baseProps} open={true} defaultStateId="st-todo" />
    );

    // Fill dirty values and trigger validation error
    await user.type(screen.getByLabelText("Title"), "Dirty draft title");
    await user.type(screen.getByLabelText(/Description/), "**bold** details");
    await user.click(screen.getByRole("button", { name: "Preview" }));
    expect(screen.getByText("bold")).toBeInTheDocument();

    await user.selectOptions(screen.getByLabelText("Priority"), "urgent");
    await user.type(screen.getByLabelText("Estimate"), "8");
    fireEvent.change(screen.getByLabelText("Start date"), { target: { value: "2026-06-15" } });
    fireEvent.change(screen.getByLabelText("Due date"), { target: { value: "2026-06-10" } });
    await user.click(screen.getByRole("button", { name: "Bug" }));

    await user.click(screen.getByRole("button", { name: "Create issue" }));
    expect(await screen.findByText("Due date must be on or after start date.")).toBeInTheDocument();
    expect(onSubmit).not.toHaveBeenCalled();

    // Close and reopen with a new defaultStateId
    rerender(<CreateIssueModal {...baseProps} open={false} defaultStateId="st-todo" />);
    rerender(<CreateIssueModal {...baseProps} open={true} defaultStateId="st-progress" />);

    expect(screen.getByLabelText("Title")).toHaveValue("");
    // Description tab reset back to Edit
    expect(screen.getByLabelText(/Description/)).toHaveValue("");
    expect(screen.getByLabelText("State")).toHaveValue("st-progress");
    expect(screen.getByLabelText("Priority")).toHaveValue("none");
    expect(screen.getByLabelText("Start date")).toHaveValue("");
    expect(screen.getByLabelText("Due date")).toHaveValue("");
    expect(screen.getByLabelText("Estimate")).toHaveValue(null);
    expect(
      screen.queryByText("Due date must be on or after start date.")
    ).not.toBeInTheDocument();

    // Submit fresh valid issue to verify clean labels (none carried over from previous open)
    await user.type(screen.getByLabelText("Title"), "  Clean task  ");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
    expect(onSubmit).toHaveBeenCalledWith(
      expect.objectContaining({
        title: "Clean task",
        description: "",
        state_id: "st-progress",
        priority: "none",
        label_ids: [],
        estimate: null,
      }),
      { attachments: [], watch: false }
    );
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});

describe("KanbanView cross-column drop handler behavior", () => {
  const issues: IssueItem[] = [
    makeIssue({ id: "iss-1", sequence_id: 1, identifier: "INF-1", title: "Task 1", state_id: "st-todo", position: "a" }),
    makeIssue({ id: "iss-2", sequence_id: 2, identifier: "INF-2", title: "Task 2", state_id: "st-todo", position: "b" }),
    makeIssue({ id: "iss-3", sequence_id: 3, identifier: "INF-3", title: "Task 3", state_id: "st-done", position: "a" }),
    makeIssue({ id: "iss-4", sequence_id: 4, identifier: "INF-4", title: "Task 4", state_id: "st-done", position: "b" }),
  ];

  function makeDragEvent(
    activeId: string,
    overId: string,
    translatedTop = 0,
    overTop = 100,
    overHeight = 80
  ) {
    return {
      active: {
        id: activeId,
        rect: { current: { initial: null, translated: { top: translatedTop, left: 0, width: 280, height: 80, right: 280, bottom: translatedTop + 80 } } },
      },
      over: {
        id: overId,
        rect: { top: overTop, left: 0, width: 280, height: overHeight, right: 280, bottom: overTop + overHeight },
      },
    } as unknown as DragEndEvent & DragOverEvent;
  }

  beforeEach(() => {
    latestDndHandlers = {};
  });

  it("handles direct cross-column drop onto column container without prior onDragOver", () => {
    const onMoveIssue = vi.fn();
    render(
      <KanbanView
        states={STATES}
        issues={issues}
        canWrite={true}
        onSelectIssue={vi.fn()}
        onCreateIssueInState={vi.fn()}
        onMoveIssue={onMoveIssue}
      />
    );

    act(() => {
      latestDndHandlers.onDragStart?.({ active: { id: "iss-1" } } as unknown as DragStartEvent);
    });
    // Jump straight to onDragEnd on col:st-done without an intermediate onDragOver
    act(() => {
      latestDndHandlers.onDragEnd?.(makeDragEvent("iss-1", "col:st-done"));
    });

    expect(onMoveIssue).toHaveBeenCalledTimes(1);
    expect(onMoveIssue).toHaveBeenCalledWith("iss-1", {
      state_id: "st-done",
      after_issue_id: "iss-4",
      before_issue_id: null,
    });
  });

  it("handles direct cross-column drop above and below a target card without prior onDragOver", () => {
    const onMoveIssue = vi.fn();
    render(
      <KanbanView
        states={STATES}
        issues={issues}
        canWrite={true}
        onSelectIssue={vi.fn()}
        onCreateIssueInState={vi.fn()}
        onMoveIssue={onMoveIssue}
      />
    );

    // Drop above midpoint of iss-3 (translatedTop=110 <= overTop 100 + 80/2 = 140) -> before iss-3
    act(() => {
      latestDndHandlers.onDragStart?.({ active: { id: "iss-1" } } as unknown as DragStartEvent);
    });
    act(() => {
      latestDndHandlers.onDragEnd?.(makeDragEvent("iss-1", "iss-3", 110, 100, 80));
    });
    expect(onMoveIssue).toHaveBeenLastCalledWith("iss-1", {
      state_id: "st-done",
      after_issue_id: null,
      before_issue_id: "iss-3",
    });

    // Drop below midpoint of iss-3 (translatedTop=160 > 140) -> between iss-3 and iss-4
    act(() => {
      latestDndHandlers.onDragStart?.({ active: { id: "iss-1" } } as unknown as DragStartEvent);
    });
    act(() => {
      latestDndHandlers.onDragEnd?.(makeDragEvent("iss-1", "iss-3", 160, 100, 80));
    });
    expect(onMoveIssue).toHaveBeenLastCalledWith("iss-1", {
      state_id: "st-done",
      after_issue_id: "iss-3",
      before_issue_id: "iss-4",
    });
  });

  it("handles cross-column drag WITH onDragOver into an empty column followed by onDragEnd", () => {
    const onMoveIssue = vi.fn();
    render(
      <KanbanView
        states={STATES}
        issues={issues}
        canWrite={true}
        onSelectIssue={vi.fn()}
        onCreateIssueInState={vi.fn()}
        onMoveIssue={onMoveIssue}
      />
    );

    act(() => {
      latestDndHandlers.onDragStart?.({ active: { id: "iss-2" } } as unknown as DragStartEvent);
    });
    act(() => {
      latestDndHandlers.onDragOver?.(makeDragEvent("iss-2", "col:st-progress"));
    });
    act(() => {
      latestDndHandlers.onDragEnd?.(makeDragEvent("iss-2", "col:st-progress"));
    });

    expect(onMoveIssue).toHaveBeenCalledWith("iss-2", {
      state_id: "st-progress",
      after_issue_id: null,
      before_issue_id: null,
    });
  });

  it("does not emit move when canWrite is false", () => {
    const onMoveIssue = vi.fn();
    render(
      <KanbanView
        states={STATES}
        issues={issues}
        canWrite={false}
        onSelectIssue={vi.fn()}
        onCreateIssueInState={vi.fn()}
        onMoveIssue={onMoveIssue}
      />
    );

    act(() => {
      latestDndHandlers.onDragStart?.({ active: { id: "iss-1" } } as unknown as DragStartEvent);
      latestDndHandlers.onDragEnd?.(makeDragEvent("iss-1", "col:st-done"));
    });
    expect(onMoveIssue).not.toHaveBeenCalled();
  });
});

describe("PagesPage canonical Wiki image URLs & realtime draft conflict protection", () => {
  beforeEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  afterEach(() => {
    localStorage.clear();
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  const WORKSPACE: Workspace = {
    id: "ws-1",
    name: "Docs WS",
    slug: "docs-ws",
    description: "",
    owner_id: "u-1",
    role: "admin",
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };

  function makePage(overrides: Partial<Page> = {}): Page {
    return {
      id: "pg-1",
      workspace_id: "ws-1",
      project_id: null,
      parent_id: null,
      title: "Architecture Spec",
      content: "Initial content",
      is_locked: false,
      author_id: "u-1",
      updated_by: "u-1",
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-06-01T00:00:00Z",
      ...overrides,
    };
  }

  it("inserts canonical relative attachment URL on image upload and signs only canonical InfoFlow attachment images in preview", async () => {
    const signCalls: string[] = [];
    const page = makePage({
      content: "External ![ext](https://external.example.com/logo.png)",
    });

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";

      if (url === "/api/v1/workspaces/ws-1" && method === "GET") {
        return okJson({ data: WORKSPACE });
      }
      if (url === "/api/v1/workspaces/ws-1/pages" && method === "GET") {
        return okJson({ data: [page] });
      }
      if (url === "/api/v1/workspaces/ws-1/attachments" && method === "POST") {
        const attachment: Attachment = {
          id: "att-77",
          workspace_id: "ws-1",
          project_id: null,
          issue_id: null,
          page_id: "pg-1",
          filename: "arch[v1].png",
          content_type: "image/png",
          size_bytes: 256,
          uploaded_by: "u-1",
          created_at: "2026-06-01T00:00:00Z",
          url: "https://ephemeral.example.com/should-not-be-persisted?sig=temp",
        };
        return okJson({ data: attachment });
      }
      if (url === "/api/v1/workspaces/ws-1/attachments/att-77/sign" && method === "POST") {
        signCalls.push(url);
        return okJson({
          data: { url: "/api/v1/workspaces/ws-1/attachments/att-77?sig=fresh-signature&exp=99999" },
        });
      }
      return okJson({ error: { code: "NOT_FOUND", message: `unexpected ${url}` } }, 404);
    });

    const qc = createQueryClient();
    const { container } = render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/w/ws-1/pages"]}>
          <Routes>
            <Route path="/w/:wsId/pages" element={<PagesPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    const editor = (await screen.findByLabelText("Markdown body editor")) as HTMLTextAreaElement;
    await waitFor(() =>
      expect(editor.value).toBe("External ![ext](https://external.example.com/logo.png)")
    );

    // External image renders directly without calling /sign
    const extImg = await screen.findByAltText("ext");
    expect(extImg).toHaveAttribute("src", "https://external.example.com/logo.png");
    expect(signCalls).toHaveLength(0);

    // Upload image via hidden file input
    const fileInput = container.querySelector('input[type="file"]') as HTMLInputElement;
    const pngFile = new File(["fake-png"], "arch[v1].png", { type: "image/png" });
    fireEvent.change(fileInput, { target: { files: [pngFile] } });

    // Canonical relative path (NOT ephemeral signed URL!) must be inserted into Markdown
    await waitFor(() =>
      expect(editor.value).toContain("![archv1.png](/api/v1/workspaces/ws-1/attachments/att-77)")
    );
    expect(editor.value).not.toContain("should-not-be-persisted");

    // Preview signs the canonical attachment URL and renders the signed <img>
    const uploadedImg = await screen.findByAltText("archv1.png");
    expect(uploadedImg).toHaveAttribute(
      "src",
      "/api/v1/workspaces/ws-1/attachments/att-77?sig=fresh-signature&exp=99999"
    );
    expect(signCalls).toEqual(["/api/v1/workspaces/ws-1/attachments/att-77/sign"]);
  });

  it("protects unsaved local drafts from realtime server updates while auto-syncing clean drafts", async () => {
    let serverPage = makePage({
      title: "Architecture Spec",
      content: "Server v1",
    });

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url === "/api/v1/workspaces/ws-1" && method === "GET") {
        return okJson({ data: WORKSPACE });
      }
      if (url === "/api/v1/workspaces/ws-1/pages" && method === "GET") {
        return okJson({ data: [serverPage] });
      }
      return okJson({ error: { code: "NOT_FOUND", message: `unexpected ${url}` } }, 404);
    });

    const qc = createQueryClient();
    const user = userEvent.setup();
    render(
      <QueryClientProvider client={qc}>
        <MemoryRouter initialEntries={["/w/ws-1/pages"]}>
          <Routes>
            <Route path="/w/:wsId/pages" element={<PagesPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    const titleInput = (await screen.findByPlaceholderText("Untitled page")) as HTMLInputElement;
    const editor = (await screen.findByLabelText("Markdown body editor")) as HTMLTextAreaElement;
    await waitFor(() => {
      expect(titleInput.value).toBe("Architecture Spec");
      expect(editor.value).toBe("Server v1");
    });

    // 1. Clean draft receives realtime update -> auto-syncs cleanly
    serverPage = makePage({
      title: "Architecture Spec v2",
      content: "Server v2 clean sync",
      updated_at: "2026-06-02T00:00:00Z",
    });
    await act(async () => {
      await qc.invalidateQueries({ queryKey: ["pages", "ws-1"] });
    });

    await waitFor(() => {
      expect(titleInput.value).toBe("Architecture Spec v2");
      expect(editor.value).toBe("Server v2 clean sync");
    });
    expect(screen.getByText("Saved")).toBeInTheDocument();

    // 2. User starts editing locally (dirty draft)
    await user.type(editor, " + my unsaved edits");
    expect(editor.value).toBe("Server v2 clean sync + my unsaved edits");
    expect(screen.getByText("Unsaved")).toBeInTheDocument();

    // 3. Concurrent realtime SSE refetch arrives with remote changes
    serverPage = makePage({
      title: "Remote Conflicting Title",
      content: "Remote overwriting content",
      updated_at: "2026-06-03T00:00:00Z",
    });
    await act(async () => {
      await qc.invalidateQueries({ queryKey: ["pages", "ws-1"] });
    });

    // Wait for sidebar tree to reflect the new remote page title (confirming refetch completed)
    await waitFor(() =>
      expect(screen.getByText("Remote Conflicting Title")).toBeInTheDocument()
    );

    // Local dirty draft MUST remain completely intact and NOT overwritten!
    expect(titleInput.value).toBe("Architecture Spec v2");
    expect(editor.value).toBe("Server v2 clean sync + my unsaved edits");
    expect(screen.getByText("Unsaved")).toBeInTheDocument();
  });
});
