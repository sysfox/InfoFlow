import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useState } from "react";
import i18n from "../../i18n";
import { extractToc, SlashMarkdownEditor } from "./SlashMarkdownEditor";
import { PageBacklinksPanel } from "./PageBacklinksPanel";
import { PageCommentsPanel } from "./PageCommentsPanel";
import { PageReactionsBar } from "./PageReactionsBar";
import { PageShareModal } from "./PageShareModal";
import { PageTemplatesModal } from "./PageTemplatesModal";
import { PageVersionsDrawer } from "./PageVersionsDrawer";
import type { BacklinkItem, PageComment, PageLinkItem, PageShare, PageTemplate, PageVersion } from "./types";

function okJson(data: unknown, status = 200): Response {
  return new Response(JSON.stringify({ data }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function errJson(code: string, message: string, status = 500): Response {
  return new Response(JSON.stringify({ error: { code, message } }), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
  return <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
}

describe("SlashMarkdownEditor", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
  });

  it("extracts headings while ignoring fenced code blocks", () => {
    const md = [
      "# Title",
      "```md",
      "# Not a heading",
      "```",
      "## Section A",
      "### Sub A",
    ].join("\n");
    expect(extractToc(md)).toEqual([
      { level: 1, text: "Title", line: 0 },
      { level: 2, text: "Section A", line: 4 },
      { level: 3, text: "Sub A", line: 5 },
    ]);
  });

  it("forwards ariaLabel and placeholder and applies slash commands", async () => {
    function Harness() {
      const [val, setVal] = useState("");
      return (
        <SlashMarkdownEditor
          value={val}
          onChange={setVal}
          ariaLabel="Markdown body editor"
          placeholder="Write docs..."
        />
      );
    }
    const user = userEvent.setup();
    render(<Harness />);

    const textarea = screen.getByLabelText("Markdown body editor") as HTMLTextAreaElement;
    expect(textarea).toHaveAttribute("placeholder", "Write docs...");

    await user.type(textarea, "/h2");
    expect(await screen.findByRole("listbox", { name: "Commands" })).toBeInTheDocument();
    await user.keyboard("{Enter}");
    expect(textarea.value).toBe("## ");
  });

  it("triggers onCreateIssueFromSelection when text is selected", async () => {
    const onCreate = vi.fn();
    const user = userEvent.setup();
    render(
      <SlashMarkdownEditor
        value="Follow up on API rate limit"
        onChange={vi.fn()}
        ariaLabel="Markdown body editor"
        onCreateIssueFromSelection={onCreate}
      />
    );

    const textarea = screen.getByLabelText("Markdown body editor") as HTMLTextAreaElement;
    textarea.setSelectionRange(0, 12);
    fireEvent.select(textarea);

    await user.click(await screen.findByRole("button", { name: "Create issue" }));
    expect(onCreate).toHaveBeenCalledWith("Follow up on");
  });
});

describe("PageBacklinksPanel", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders outgoing links and backlinks and handles navigation", async () => {
    const outgoing: PageLinkItem[] = [
      {
        id: "l-1",
        workspace_id: "ws-1",
        source_page_id: "p-1",
        target_type: "issue",
        target_id: "iss-9",
        target_title: "IF-9 Upgrade db",
        project_id: "proj-1",
        created_at: "2026-12-01T00:00:00Z",
      },
    ];
    const backlinks: BacklinkItem[] = [
      {
        link_id: "bl-1",
        source_page_id: "p-2",
        title: "Overview",
        project_id: null,
        updated_at: "2026-12-01T00:00:00Z",
        created_at: "2026-12-01T00:00:00Z",
      },
    ];

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/links")) return okJson(outgoing);
      if (url.endsWith("/backlinks")) return okJson(backlinks);
      return errJson("NOT_FOUND", "unexpected", 404);
    });

    const onNavigate = vi.fn();
    const user = userEvent.setup();
    render(wrap(<PageBacklinksPanel workspaceId="ws-1" pageId="p-1" onNavigate={onNavigate} />));

    await user.click(await screen.findByRole("button", { name: /IF-9 Upgrade db/ }));
    expect(onNavigate).toHaveBeenCalledWith("issue", "iss-9", "proj-1");

    await user.click(screen.getByRole("button", { name: "Overview" }));
    expect(onNavigate).toHaveBeenCalledWith("page", "p-2", null);
  });

  it("shows error alerts when outgoing or backlinks fail to load", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () => errJson("INTERNAL", "fail", 500));

    render(wrap(<PageBacklinksPanel workspaceId="ws-1" pageId="p-1" />));

    const alerts = await screen.findAllByRole("alert");
    expect(alerts).toHaveLength(2);
    expect(alerts[0]).toHaveTextContent("Failed to load");
  });
});

describe("PageCommentsPanel", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("filters resolved comments and surfaces mutation errors", async () => {
    const comments: PageComment[] = [
      {
        id: "c-1",
        page_id: "p-1",
        parent_id: null,
        author_id: "u-1",
        author: { id: "u-1", name: "Alice" },
        anchor_text: "",
        body: "Open comment",
        is_resolved: false,
        resolved_by: null,
        resolved_at: null,
        created_at: "2026-12-01T00:00:00Z",
        updated_at: "2026-12-01T00:00:00Z",
      },
      {
        id: "c-2",
        page_id: "p-1",
        parent_id: null,
        author_id: "u-1",
        author: { id: "u-1", name: "Alice" },
        anchor_text: "",
        body: "Closed comment",
        is_resolved: true,
        resolved_by: "u-1",
        resolved_at: "2026-12-02T00:00:00Z",
        created_at: "2026-12-01T00:00:00Z",
        updated_at: "2026-12-02T00:00:00Z",
      },
    ];

    vi.spyOn(globalThis, "fetch").mockImplementation(async (_input, init) => {
      if ((init?.method ?? "GET") === "GET") return okJson(comments);
      return errJson("FORBIDDEN", "cannot post comment", 403);
    });

    const user = userEvent.setup();
    render(wrap(<PageCommentsPanel workspaceId="ws-1" pageId="p-1" />));

    expect(await screen.findByText("Open comment")).toBeInTheDocument();
    expect(screen.queryByText("Closed comment")).not.toBeInTheDocument();

    await user.click(screen.getByLabelText("Show resolved"));
    expect(screen.getByText("Closed comment")).toBeInTheDocument();

    await user.type(screen.getByPlaceholderText("Add a comment..."), "New note");
    await user.click(screen.getByRole("button", { name: "Add" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("cannot post comment");
  });

  it("shows load error when fetching comments fails", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("INTERNAL", "down", 500));

    render(wrap(<PageCommentsPanel workspaceId="ws-1" pageId="p-1" />));

    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to load");
  });

  it("gates delete button to comment author or workspace admin", async () => {
    const comments: PageComment[] = [
      {
        id: "c-own",
        page_id: "p-1",
        parent_id: null,
        author_id: "u-me",
        author: { id: "u-me", name: "Me" },
        anchor_text: "",
        body: "My own comment",
        is_resolved: false,
        resolved_by: null,
        resolved_at: null,
        created_at: "2026-12-01T00:00:00Z",
        updated_at: "2026-12-01T00:00:00Z",
      },
      {
        id: "c-other",
        page_id: "p-1",
        parent_id: null,
        author_id: "u-other",
        author: { id: "u-other", name: "Other" },
        anchor_text: "",
        body: "Other user comment",
        is_resolved: false,
        resolved_by: null,
        resolved_at: null,
        created_at: "2026-12-01T00:00:00Z",
        updated_at: "2026-12-01T00:00:00Z",
      },
    ];

    vi.spyOn(globalThis, "fetch").mockImplementation(async () => okJson(comments));

    const { rerender } = render(
      wrap(<PageCommentsPanel workspaceId="ws-1" pageId="p-1" currentUserId="u-me" canAdmin={false} />)
    );
    expect(await screen.findByText("My own comment")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Delete" })).toHaveLength(1);

    rerender(
      wrap(<PageCommentsPanel workspaceId="ws-1" pageId="p-1" currentUserId="u-me" canAdmin={true} />)
    );
    expect(await screen.findByText("Other user comment")).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Delete" })).toHaveLength(2);
  });
});

describe("PageReactionsBar", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("renders load error when reactions fail", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("INTERNAL", "fail", 500));

    render(wrap(<PageReactionsBar workspaceId="ws-1" pageId="p-1" />));

    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to load");
  });

  it("shows mutation error when toggling reaction fails", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (_input, init) => {
      if ((init?.method ?? "GET") === "GET") {
        return okJson([{ emoji: "👍", count: 1, reacted_by_me: false, user_ids: ["u-2"] }]);
      }
      return errJson("INTERNAL", "toggle failed", 500);
    });

    const user = userEvent.setup();
    render(wrap(<PageReactionsBar workspaceId="ws-1" pageId="p-1" />));

    await user.click(await screen.findByRole("button", { name: /👍/ }));
    expect(await screen.findByRole("alert")).toHaveTextContent("toggle failed");
  });
});

describe("PageShareModal", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("creates a share link and shows one-time URL", async () => {
    const share: PageShare = {
      id: "sh-1",
      workspace_id: "ws-1",
      page_id: "p-1",
      permission: "view",
      is_enabled: true,
      expires_at: null,
      token: "tok-abc",
      created_by: "u-1",
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
    };

    vi.spyOn(globalThis, "fetch").mockImplementation(async (_input, init) => {
      const method = init?.method ?? "GET";
      if (method === "GET") return okJson([]);
      if (method === "POST") return okJson(share, 201);
      return okJson(null, 204);
    });

    const user = userEvent.setup();
    render(wrap(<PageShareModal open={true} onClose={vi.fn()} workspaceId="ws-1" pageId="p-1" />));

    expect(await screen.findByText("No active share links")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Create link" }));
    expect(await screen.findByText(/\/public\/pages\/tok-abc/)).toBeInTheDocument();
  });

  it("shows load error when listing shares fails", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("INTERNAL", "boom", 500));

    render(wrap(<PageShareModal open={true} onClose={vi.fn()} workspaceId="ws-1" pageId="p-1" />));

    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to load");
  });
});

describe("PageTemplatesModal", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("lists and instantiates a template", async () => {
    const tpl: PageTemplate = {
      id: "tpl-1",
      workspace_id: "ws-1",
      project_id: null,
      name: "RFC",
      description: "",
      category: "Eng",
      icon: "",
      title_template: "RFC: {{date}}",
      content_template: "# Context",
      is_global: false,
      created_by: "u-1",
      created_at: "2026-12-01T00:00:00Z",
      updated_at: "2026-12-01T00:00:00Z",
    };

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/instantiate")) {
        return okJson({ id: "p-new", title: "RFC: 2026-12-01", content: "# Context" });
      }
      return okJson([tpl]);
    });

    const onInstantiated = vi.fn();
    const onClose = vi.fn();
    const user = userEvent.setup();
    render(
      wrap(
        <PageTemplatesModal
          open={true}
          onClose={onClose}
          workspaceId="ws-1"
          onInstantiated={onInstantiated}
        />
      )
    );

    expect(await screen.findByText("RFC")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Use" }));
    await waitFor(() =>
      expect(onInstantiated).toHaveBeenCalledWith({
        id: "p-new",
        title: "RFC: 2026-12-01",
        content: "# Context",
      })
    );
    expect(onClose).toHaveBeenCalled();
  });

  it("shows load error when fetching templates fails", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("INTERNAL", "fail", 500));

    render(wrap(<PageTemplatesModal open={true} onClose={vi.fn()} workspaceId="ws-1" />));

    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to load");
  });
});

describe("PageVersionsDrawer", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("loads version diff and restores selected snapshot", async () => {
    const summary: PageVersion = {
      id: "v-1",
      page_id: "p-1",
      version_number: 1,
      title: "Draft 1",
      edited_by: "u-1",
      created_at: "2026-12-01T00:00:00Z",
    };
    const detail: PageVersion = { ...summary, content: "line A\nline B" };

    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input);
      if (url.endsWith("/restore")) return okJson({ restored: true });
      if (url.endsWith("/versions/v-1")) return okJson(detail);
      return okJson([summary]);
    });

    const onRestored = vi.fn();
    const user = userEvent.setup();
    render(
      wrap(
        <PageVersionsDrawer
          open={true}
          onClose={vi.fn()}
          workspaceId="ws-1"
          pageId="p-1"
          currentContent={"line A\nline C"}
          onRestored={onRestored}
        />
      )
    );

    await user.click(await screen.findByRole("button", { name: /v1/ }));
    expect(await screen.findByText("line B")).toBeInTheDocument();
    expect(screen.getByText("line C")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Restore" }));
    await waitFor(() => expect(onRestored).toHaveBeenCalled());
  });

  it("shows load error when versions fail to load", async () => {
    vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(errJson("INTERNAL", "fail", 500));

    render(
      wrap(
        <PageVersionsDrawer
          open={true}
          onClose={vi.fn()}
          workspaceId="ws-1"
          pageId="p-1"
          currentContent="hello"
        />
      )
    );

    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to load");
  });
});
