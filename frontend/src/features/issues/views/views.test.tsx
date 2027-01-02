import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import i18n from "../../../i18n";
import type { IssueItem, State } from "../types";
import { CalendarView } from "./CalendarView";
import { TimelineView } from "./TimelineView";
import { GalleryView } from "./GalleryView";

const STATE_TODO: State = {
  id: "st-1",
  project_id: "proj-1",
  name: "Todo",
  color: "#3b82f6",
  state_group: "unstarted",
  position: "a0",
  is_default: true,
  created_at: "2026-12-01T00:00:00Z",
  updated_at: "2026-12-01T00:00:00Z",
};

function makeIssue(overrides: Partial<IssueItem> = {}): IssueItem {
  const today = new Date().toISOString().slice(0, 10);
  return {
    id: "iss-1",
    workspace_id: "ws-1",
    project_id: "proj-1",
    sequence_id: 1,
    identifier: "IF-1",
    title: "Calibrate extruder",
    description: "",
    state_id: "st-1",
    priority: "high",
    assignee_id: "u-1",
    reporter_id: "u-1",
    parent_id: null,
    start_date: today,
    due_date: today,
    estimate: 2,
    position: "a0",
    created_at: "2026-12-01T00:00:00Z",
    updated_at: "2026-12-01T00:00:00Z",
    assignee: {
      id: "u-1",
      name: "Alice",
      email: "alice@example.com",
      avatar_color: "#2563eb",
      avatar_url: "https://cdn.example.com/avatars/alice.png",
    },
    ...overrides,
  };
}

describe("Issue views (Calendar, Timeline, Gallery)", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
  });

  afterEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  it("renders CalendarView with localized weekday headers, navigation, and issue click", async () => {
    const onSelectIssue = vi.fn();
    const issue = makeIssue();
    const user = userEvent.setup();

    render(<CalendarView issues={[issue]} states={[STATE_TODO]} onSelectIssue={onSelectIssue} />);

    expect(screen.getByText("Mon")).toBeInTheDocument();
    expect(screen.getByText("Sun")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous month" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next month" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Today" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Calibrate extruder/ }));
    expect(onSelectIssue).toHaveBeenCalledWith(issue);

    await i18n.changeLanguage("zh-CN");
    expect(await screen.findByText("周一")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "上个月" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "今天" })).toBeInTheDocument();
  });

  it("renders TimelineView with localized chrome, scheduled bar, and empty/unscheduled states", async () => {
    const onSelectIssue = vi.fn();
    const issue = makeIssue();
    const user = userEvent.setup();

    const { rerender } = render(
      <TimelineView issues={[issue]} states={[STATE_TODO]} onSelectIssue={onSelectIssue} />
    );

    expect(screen.getByText("Issue")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Previous week" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next week" })).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /IF-1.*Calibrate extruder/ }));
    expect(onSelectIssue).toHaveBeenCalledWith(issue);

    const unscheduledIssue = makeIssue({
      id: "iss-u1",
      identifier: "IF-2",
      title: "Unplanned sensor test",
      start_date: null,
      due_date: null,
    });
    const onUpdateDates = vi.fn();
    rerender(
      <TimelineView
        issues={[issue, unscheduledIssue]}
        states={[STATE_TODO]}
        onSelectIssue={onSelectIssue}
        onUpdateDates={onUpdateDates}
        canWrite
      />
    );
    const pill = screen.getByRole("button", { name: "1 unscheduled" });
    expect(pill).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("Unplanned sensor test")).not.toBeInTheDocument();

    await user.click(pill);
    expect(pill).toHaveAttribute("aria-expanded", "true");
    await user.click(screen.getByRole("button", { name: /IF-2.*Unplanned sensor test/ }));
    expect(onSelectIssue).toHaveBeenCalledWith(unscheduledIssue);

    await user.click(screen.getByRole("button", { name: "Schedule for today" }));
    expect(onUpdateDates).toHaveBeenCalledWith("iss-u1", {
      start_date: expect.any(String),
      due_date: expect.any(String),
    });

    rerender(
      <TimelineView
        issues={[makeIssue({ start_date: null, due_date: null })]}
        states={[STATE_TODO]}
      />
    );
    expect(screen.getByText("1 unscheduled")).toBeInTheDocument();
    expect(screen.getByText("Unscheduled (1)")).toBeInTheDocument();

    rerender(<TimelineView issues={[]} states={[STATE_TODO]} />);
    expect(screen.getByText("No issues")).toBeInTheDocument();
  });

  it("renders GalleryView with translated priority, avatar src, and localized empty state", async () => {
    const onSelectIssue = vi.fn();
    const issue = makeIssue();
    const user = userEvent.setup();

    const { rerender } = render(
      <GalleryView issues={[issue]} states={[STATE_TODO]} onSelectIssue={onSelectIssue} />
    );

    expect(screen.getByText("High")).toBeInTheDocument();
    const avatarImg = screen.getByRole("img", { name: "Alice" });
    expect(avatarImg).toHaveAttribute("src", "https://cdn.example.com/avatars/alice.png");

    await user.click(screen.getByRole("button", { name: /Calibrate extruder/ }));
    expect(onSelectIssue).toHaveBeenCalledWith(issue);

    rerender(<GalleryView issues={[]} states={[STATE_TODO]} />);
    expect(screen.getByText("No issues")).toBeInTheDocument();

    await i18n.changeLanguage("zh-CN");
    expect(await screen.findByText("暂无任务")).toBeInTheDocument();
  });
});
