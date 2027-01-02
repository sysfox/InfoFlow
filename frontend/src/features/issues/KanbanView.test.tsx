import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { KanbanView } from "./KanbanView";
import type { IssueItem, State } from "./types";

const TODO_STATE: State = {
  id: "s-todo",
  project_id: "p-1",
  name: "Todo",
  color: "#94a3b8",
  state_group: "unstarted",
  position: "a0",
  is_default: true,
  created_at: "2027-01-01T00:00:00Z",
  updated_at: "2027-01-01T00:00:00Z",
};

function makeIssue(
  overrides: Partial<IssueItem> & {
    id: string;
    sequence_id: number;
    identifier: string;
    title: string;
  }
): IssueItem {
  return {
    workspace_id: "ws-1",
    project_id: "p-1",
    state_id: TODO_STATE.id,
    priority: "medium",
    description: "",
    position: `a${overrides.sequence_id}`,
    parent_id: null,
    assignee_id: null,
    assignee: null,
    start_date: null,
    due_date: null,
    estimate: null,
    labels: [],
    comment_count: 0,
    reporter_id: "u-1",
    created_at: "2027-01-01T00:00:00Z",
    updated_at: "2027-01-01T00:00:00Z",
    ...overrides,
  };
}

describe("KanbanView hide-subtasks toggle", () => {
  it("hides the toggle when there are no subtasks", () => {
    render(
      <KanbanView
        states={[TODO_STATE]}
        issues={[
          makeIssue({
            id: "i-1",
            sequence_id: 1,
            identifier: "MOB-1",
            title: "Parent task",
          }),
        ]}
        canWrite={true}
        onSelectIssue={vi.fn()}
        onCreateIssueInState={vi.fn()}
        onMoveIssue={vi.fn()}
      />
    );

    expect(screen.queryByRole("button", { name: /subtasks|子任务/i })).not.toBeInTheDocument();
  });

  it("shows subtasks by default and filters them out when toggled on", async () => {
    const user = userEvent.setup();
    const issues: IssueItem[] = [
      makeIssue({
        id: "i-1",
        sequence_id: 1,
        identifier: "MOB-1",
        title: "Push notifications",
        sub_issue_count: 2,
      }),
      makeIssue({
        id: "i-2",
        sequence_id: 2,
        identifier: "MOB-2",
        title: "APNs silent push refresh",
        parent_id: "i-1",
      }),
      makeIssue({
        id: "i-3",
        sequence_id: 3,
        identifier: "MOB-3",
        title: "FCM notification channels",
        parent_id: "i-1",
      }),
    ];

    render(
      <KanbanView
        states={[TODO_STATE]}
        issues={issues}
        canWrite={true}
        onSelectIssue={vi.fn()}
        onCreateIssueInState={vi.fn()}
        onMoveIssue={vi.fn()}
      />
    );

    const todoCol = screen.getByRole("region", { name: "Todo" });
    expect(within(todoCol).getByText("Push notifications")).toBeInTheDocument();
    expect(within(todoCol).getByText("APNs silent push refresh")).toBeInTheDocument();
    expect(within(todoCol).getByText("FCM notification channels")).toBeInTheDocument();
    expect(within(todoCol).getByText("3")).toBeInTheDocument();

    const toggle = screen.getByRole("button", { name: /subtasks|子任务/i });
    expect(toggle).toHaveAttribute("aria-pressed", "false");

    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-pressed", "true");
    expect(within(todoCol).getByText("Push notifications")).toBeInTheDocument();
    expect(within(todoCol).queryByText("APNs silent push refresh")).not.toBeInTheDocument();
    expect(within(todoCol).queryByText("FCM notification channels")).not.toBeInTheDocument();
    expect(within(todoCol).getByText("1")).toBeInTheDocument();

    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-pressed", "false");
    expect(within(todoCol).getByText("APNs silent push refresh")).toBeInTheDocument();
    expect(within(todoCol).getByText("3")).toBeInTheDocument();
  });
});
