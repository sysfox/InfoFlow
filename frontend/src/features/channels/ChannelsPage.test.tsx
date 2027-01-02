import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import * as channelsApi from "./api";
import { ChannelsPage } from "./ChannelsPage";
import { CommentReactionsBar } from "./CommentReactionsBar";
import type { WorkspaceRole } from "../../types/api";
import type { ChannelItem, ChannelMessage } from "./types";

let mockUserId = "u-1";

vi.mock("../../hooks/useAuth", () => ({
  useAuth: () => ({ user: { id: mockUserId } }),
}));

function mockWorkspaceRole(role: WorkspaceRole) {
  vi.spyOn(channelsApi, "fetchWorkspace").mockResolvedValue({
    id: "ws-1",
    name: "WS",
    slug: "ws",
    description: "",
    owner_id: "u-9",
    role,
    created_at: "",
    updated_at: "",
  });
}

function makeClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

const SAMPLE_CHANNEL: ChannelItem = {
  id: "ch-1",
  workspace_id: "ws-1",
  project_id: null,
  name: "general",
  slug: "general",
  description: "Team chat",
  is_private: false,
  is_archived: false,
  created_by: "u-1",
  message_count: 1,
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};

const SAMPLE_MSG: ChannelMessage = {
  id: "m-1",
  channel_id: "ch-1",
  parent_id: null,
  author_id: "u-1",
  author: { id: "u-1", name: "Alice", email: "a@example.com", avatar_color: "#333" },
  body: "Hello team",
  is_pinned: false,
  edited_at: null,
  reply_count: 0,
  reactions: [],
  created_at: new Date().toISOString(),
  updated_at: new Date().toISOString(),
};

describe("ChannelsPage", () => {
  beforeEach(async () => {
    vi.restoreAllMocks();
    mockUserId = "u-1";
    await i18n.changeLanguage("en");
  });

  it("renders channels/messages, sends a message, and opens/closes thread", async () => {
    const user = userEvent.setup();
    mockWorkspaceRole("member");
    vi.spyOn(channelsApi, "fetchChannels").mockResolvedValue([SAMPLE_CHANNEL]);
    vi.spyOn(channelsApi, "fetchMessages").mockResolvedValue({
      data: [SAMPLE_MSG],
      meta: { total: 1, limit: 100, offset: 0 },
    });
    const createMsgSpy = vi.spyOn(channelsApi, "createMessage").mockResolvedValue(SAMPLE_MSG);

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/channels"]}>
          <Routes>
            <Route path="/w/:wsId/channels" element={<ChannelsPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Hello team")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Add reaction" }));
    const emojiBtn = await screen.findByRole("button", { name: "👍" });
    expect(emojiBtn.parentElement).toHaveClass("top-full");
    expect(emojiBtn.parentElement).not.toHaveClass("bottom-7");
    await user.click(screen.getByRole("button", { name: "Add reaction" }));

    const composer = screen.getByLabelText("Write a message (Markdown supported)...");
    await user.type(composer, "Hi there");
    await user.click(screen.getByRole("button", { name: "Send" }));

    await waitFor(() =>
      expect(createMsgSpy).toHaveBeenCalledWith("ws-1", "ch-1", { body: "Hi there" })
    );

    await user.click(screen.getByRole("button", { name: "Reply" }));
    expect(await screen.findByText("Thread")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByText("Thread")).not.toBeInTheDocument();
  });

  const OTHER_MSG: ChannelMessage = {
    ...SAMPLE_MSG,
    id: "m-2",
    author_id: "u-2",
    author: { id: "u-2", name: "Bob", email: "b@example.com", avatar_color: "#444" },
    body: "From Bob",
  };

  function renderChannels(role: WorkspaceRole, messages: ChannelMessage[]) {
    mockWorkspaceRole(role);
    vi.spyOn(channelsApi, "fetchChannels").mockResolvedValue([{ ...SAMPLE_CHANNEL, created_by: "u-9" }]);
    vi.spyOn(channelsApi, "fetchMessages").mockResolvedValue({
      data: messages,
      meta: { total: messages.length, limit: 100, offset: 0 },
    });
    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/channels"]}>
          <Routes>
            <Route path="/w/:wsId/channels" element={<ChannelsPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );
  }

  it("hides edit/delete on others' messages and channel admin actions for members", async () => {
    mockUserId = "u-3";
    renderChannels("member", [OTHER_MSG]);

    expect(await screen.findByText("From Bob")).toBeInTheDocument();
    expect(await screen.findByLabelText("Write a message (Markdown supported)...")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Archive" })).not.toBeInTheDocument();
    expect(screen.queryByLabelText("Delete")).not.toBeInTheDocument();
  });

  it("lets authors edit/delete their own messages", async () => {
    renderChannels("member", [SAMPLE_MSG]);

    expect(await screen.findByText("Hello team")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Edit" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Delete" })).toBeInTheDocument();
  });

  it("lets owners/admins delete others' messages and manage channels but not edit them", async () => {
    mockUserId = "u-3";
    renderChannels("admin", [OTHER_MSG]);

    expect(await screen.findByText("From Bob")).toBeInTheDocument();
    expect(await screen.findByRole("button", { name: "Archive" })).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Delete" })).toHaveLength(2);
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
  });

  it("renders read-only for guests", async () => {
    mockUserId = "u-3";
    renderChannels("guest", [OTHER_MSG]);

    expect(await screen.findByText("From Bob")).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.queryByRole("button", { name: "New channel" })).not.toBeInTheDocument()
    );
    expect(screen.queryByLabelText("Write a message (Markdown supported)...")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Archive" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Delete" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Add reaction" })).not.toBeInTheDocument();
  });

  it("shows messages oldest first and renders Markdown safely", async () => {
    const newer: ChannelMessage = { ...SAMPLE_MSG, id: "m-new", body: "Newest line" };
    const older: ChannelMessage = {
      ...SAMPLE_MSG,
      id: "m-old",
      body: "Oldest `inline` [docs](https://example.com)\nsecond line\n```ts\nconst a = 1;\n```\n<script>alert(1)</script>",
    };
    renderChannels("member", [newer, older]);

    expect(await screen.findByText("Newest line")).toBeInTheDocument();
    const oldestEl = screen.getByText("second line", { exact: false });
    const newestEl = screen.getByText("Newest line");
    expect(
      oldestEl.compareDocumentPosition(newestEl) & Node.DOCUMENT_POSITION_FOLLOWING
    ).toBeTruthy();

    expect(screen.getByText("inline").tagName).toBe("CODE");
    expect(screen.getByText("const a = 1;").closest("pre")).not.toBeNull();
    const link = screen.getByRole("link", { name: "docs" });
    expect(link).toHaveAttribute("href", "https://example.com");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
    expect(document.querySelector("script")).toBeNull();
  });

  it("opens a single pane on mobile and goes back to the list", async () => {
    const user = userEvent.setup();
    renderChannels("member", [SAMPLE_MSG]);

    expect(await screen.findByText("Hello team")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByRole("button", { name: /general/ })).toBeInTheDocument();
  });

  it("shows error state when channels fail to load", async () => {
    vi.spyOn(channelsApi, "fetchChannels").mockRejectedValue(new Error("boom"));

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/channels"]}>
          <Routes>
            <Route path="/w/:wsId/channels" element={<ChannelsPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to load channels");
  });
});

describe("CommentReactionsBar", () => {
  beforeEach(async () => {
    vi.restoreAllMocks();
    await i18n.changeLanguage("en");
  });

  it("shows query error when reactions fail to load", async () => {
    vi.spyOn(channelsApi, "fetchCommentReactions").mockRejectedValue(new Error("net"));

    render(
      <QueryClientProvider client={makeClient()}>
        <CommentReactionsBar workspaceId="ws-1" projectId="p-1" issueId="i-1" commentId="c-1" />
      </QueryClientProvider>
    );

    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to load channels");
  });

  it("shows mutation error when toggling reaction fails", async () => {
    const user = userEvent.setup();
    vi.spyOn(channelsApi, "fetchCommentReactions").mockResolvedValue([
      { emoji: "👍", count: 1, user_ids: ["u-2"], reacted_by_me: false },
    ]);
    vi.spyOn(channelsApi, "addCommentReaction").mockRejectedValue(new Error("fail"));

    render(
      <QueryClientProvider client={makeClient()}>
        <CommentReactionsBar workspaceId="ws-1" projectId="p-1" issueId="i-1" commentId="c-1" />
      </QueryClientProvider>
    );

    const btn = await screen.findByRole("button", { name: /👍/ });
    await user.click(btn);
    expect(await screen.findByRole("alert")).toHaveTextContent("Operation failed");

    await user.click(screen.getByRole("button", { name: "Add reaction" }));
    const pickerEmoji = await screen.findByRole("button", { name: "🎉" });
    expect(pickerEmoji.parentElement).toHaveClass("top-full");
    expect(pickerEmoji.parentElement).not.toHaveClass("bottom-6");
  });
});
