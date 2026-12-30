import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import * as channelsApi from "./api";
import { ChannelsPage } from "./ChannelsPage";
import { CommentReactionsBar } from "./CommentReactionsBar";
import type { ChannelItem, ChannelMessage } from "./types";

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
    await i18n.changeLanguage("en");
  });

  it("renders channels/messages, sends a message, and opens/closes thread", async () => {
    const user = userEvent.setup();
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
