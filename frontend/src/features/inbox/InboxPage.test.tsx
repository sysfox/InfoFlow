import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import i18n from "../../i18n";
import * as inboxApi from "./api";
import { InboxPage } from "./InboxPage";
import { NotificationBellPopover } from "./NotificationBellPopover";
import type { NotificationItem } from "./types";

function makeClient() {
  return new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  });
}

const SAMPLE_NOTIF: NotificationItem = {
  id: "n-1",
  workspace_id: "ws-1",
  project_id: "p-1",
  user_id: "u-1",
  actor_id: "u-2",
  actor: { id: "u-2", name: "Alice" },
  kind: "mention",
  entity_type: "issue",
  entity_id: "i-1",
  title: "Mentioned in issue",
  body: "Check this bug",
  url: "/w/ws-1/p/p-1/issues",
  is_read: false,
  read_at: null,
  is_archived: false,
  snoozed_until: null,
  created_at: new Date().toISOString(),
};

describe("inbox helpers", () => {
  it("validates safe internal URLs", () => {
    expect(inboxApi.isSafeInternalUrl("/w/ws-1/inbox")).toBe(true);
    expect(inboxApi.isSafeInternalUrl("//evil.example")).toBe(false);
    expect(inboxApi.isSafeInternalUrl("https://evil.example")).toBe(false);
    expect(inboxApi.isSafeInternalUrl("")).toBe(false);
    expect(inboxApi.isSafeInternalUrl(null)).toBe(false);
  });

  it("localizes known English system notification prefixes in zh-CN", () => {
    expect(inboxApi.localizeNotificationTitle("Assigned to SCAL-251: Refactor Event Bus", "zh-CN")).toBe(
      "指派给你：SCAL-251: Refactor Event Bus"
    );
    expect(inboxApi.localizeNotificationTitle("Comment on CORE-1: Welcome flow", "zh-CN")).toBe(
      "评论了 CORE-1: Welcome flow"
    );
    expect(inboxApi.localizeNotificationTitle("Mentioned in CORE-2", "zh-CN")).toBe(
      "在以下内容中提及了你：CORE-2"
    );
    expect(inboxApi.localizeNotificationTitle("Custom title", "zh-CN")).toBe("Custom title");
    expect(inboxApi.localizeNotificationTitle("Assigned to SCAL-251: Refactor Event Bus", "en")).toBe(
      "Assigned to SCAL-251: Refactor Event Bus"
    );
  });
});

describe("InboxPage", () => {
  beforeEach(async () => {
    vi.restoreAllMocks();
    await i18n.changeLanguage("en");
  });

  it("renders notifications and marks all read", async () => {
    const user = userEvent.setup();
    vi.spyOn(inboxApi, "fetchInbox").mockResolvedValue({
      items: [SAMPLE_NOTIF],
      total: 1,
      unread_count: 1,
    });
    const readAllSpy = vi.spyOn(inboxApi, "markAllNotificationsRead").mockResolvedValue(undefined);

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/inbox"]}>
          <Routes>
            <Route path="/w/:wsId/inbox" element={<InboxPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Mentioned in issue")).toBeInTheDocument();
    expect(screen.getByLabelText("All types")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Mark all read" }));
    await waitFor(() => expect(readAllSpy).toHaveBeenCalledWith("ws-1"));
  });

  it("shows error state when loading fails", async () => {
    vi.spyOn(inboxApi, "fetchInbox").mockRejectedValue(new Error("boom"));

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/inbox"]}>
          <Routes>
            <Route path="/w/:wsId/inbox" element={<InboxPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("Failed to load notifications")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Retry" })).toBeInTheDocument();
  });

  it("shows empty state when no notifications", async () => {
    vi.spyOn(inboxApi, "fetchInbox").mockResolvedValue({
      items: [],
      total: 0,
      unread_count: 0,
    });

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/inbox"]}>
          <Routes>
            <Route path="/w/:wsId/inbox" element={<InboxPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("All caught up")).toBeInTheDocument();
  });

  it("localizes notification prefix in zh-CN and mutes row delete button at rest", async () => {
    await i18n.changeLanguage("zh-CN");
    vi.spyOn(inboxApi, "fetchInbox").mockResolvedValue({
      items: [{ ...SAMPLE_NOTIF, title: "Assigned to SCAL-251: Refactor Event Bus" }],
      total: 1,
      unread_count: 1,
    });

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter initialEntries={["/w/ws-1/inbox"]}>
          <Routes>
            <Route path="/w/:wsId/inbox" element={<InboxPage />} />
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>
    );

    expect(await screen.findByText("指派给你：SCAL-251: Refactor Event Bus")).toBeInTheDocument();
    const deleteBtn = screen.getByRole("button", { name: "删除" });
    expect(deleteBtn.className).toContain("opacity-40");
    expect(deleteBtn.className).toContain("hover:text-danger-primary");
  });
});

describe("NotificationBellPopover", () => {
  beforeEach(async () => {
    vi.restoreAllMocks();
    await i18n.changeLanguage("en");
  });

  it("opens popover and shows error when mark-all-read fails", async () => {
    const user = userEvent.setup();
    vi.spyOn(inboxApi, "fetchInbox").mockResolvedValue({
      items: [SAMPLE_NOTIF],
      total: 1,
      unread_count: 1,
    });
    vi.spyOn(inboxApi, "markAllNotificationsRead").mockRejectedValue(new Error("fail"));

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter>
          <NotificationBellPopover workspaceId="ws-1" />
        </MemoryRouter>
      </QueryClientProvider>
    );

    await user.click(screen.getByRole("button", { name: "Notifications" }));
    expect(await screen.findByText("Mentioned in issue")).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Mark all read" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to update notification");
  });

  it("shows query error inside popover", async () => {
    const user = userEvent.setup();
    vi.spyOn(inboxApi, "fetchInbox").mockRejectedValue(new Error("net"));

    render(
      <QueryClientProvider client={makeClient()}>
        <MemoryRouter>
          <NotificationBellPopover workspaceId="ws-1" />
        </MemoryRouter>
      </QueryClientProvider>
    );

    await user.click(screen.getByRole("button", { name: "Notifications" }));
    expect(await screen.findByText("Failed to load notifications")).toBeInTheDocument();
  });
});
