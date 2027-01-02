import "@testing-library/jest-dom/vitest";
import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { TableView } from "./TableView";
import type { IssueItem, State } from "./types";

const STATE: State = {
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

function makeIssue(overrides: Partial<IssueItem> & { id: string; sequence_id: number; identifier: string; title: string }): IssueItem {
  return {
    workspace_id: "ws-1",
    project_id: "p-1",
    state_id: STATE.id,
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

function getRowIds(): string[] {
  const rows = screen.getAllByRole("row").slice(1); // skip header
  return rows.map((row) => within(row).getAllByRole("cell")[0].textContent?.trim() ?? "");
}

describe("TableView sorting", () => {
  const issues: IssueItem[] = [
    makeIssue({
      id: "i-1",
      sequence_id: 1,
      identifier: "SCAL-1",
      title: "Null fields issue A",
      assignee: null,
      due_date: null,
      estimate: null,
    }),
    makeIssue({
      id: "i-2",
      sequence_id: 2,
      identifier: "SCAL-2",
      title: "Earlier due, Charlie, est 5",
      assignee: { id: "u-c", name: "Charlie", email: "c@example.com", avatar_color: "#ef4444" },
      due_date: "2027-01-10",
      estimate: 5,
    }),
    makeIssue({
      id: "i-3",
      sequence_id: 3,
      identifier: "SCAL-3",
      title: "Later due, Alice, est 2",
      assignee: { id: "u-a", name: "Alice", email: "a@example.com", avatar_color: "#3b82f6" },
      due_date: "2027-02-20",
      estimate: 2,
    }),
    makeIssue({
      id: "i-4",
      sequence_id: 4,
      identifier: "SCAL-4",
      title: "Null fields issue B",
      assignee: null,
      due_date: null,
      estimate: null,
    }),
  ];

  it("keeps null values last for assignee, due_date, and estimate in both asc and desc", async () => {
    const user = userEvent.setup();
    render(
      <TableView
        states={[STATE]}
        issues={issues}
        canWrite={false}
        onSelectIssue={vi.fn()}
        onQuickUpdateIssue={vi.fn()}
      />
    );

    // Due Date: asc then desc
    const dueBtn = screen.getByRole("button", { name: /Due Date|截止日期/i });
    await user.click(dueBtn);
    expect(getRowIds()).toEqual(["SCAL-2", "SCAL-3", "SCAL-1", "SCAL-4"]);
    await user.click(dueBtn);
    expect(getRowIds()).toEqual(["SCAL-3", "SCAL-2", "SCAL-1", "SCAL-4"]);

    // Assignee: asc then desc
    const assigneeBtn = screen.getByRole("button", { name: /Assignee|负责人/i });
    await user.click(assigneeBtn);
    expect(getRowIds()).toEqual(["SCAL-3", "SCAL-2", "SCAL-1", "SCAL-4"]);
    await user.click(assigneeBtn);
    expect(getRowIds()).toEqual(["SCAL-2", "SCAL-3", "SCAL-1", "SCAL-4"]);

    // Estimate: asc then desc
    const estBtn = screen.getByRole("button", { name: /Est|估时/i });
    await user.click(estBtn);
    expect(getRowIds()).toEqual(["SCAL-3", "SCAL-2", "SCAL-1", "SCAL-4"]);
    await user.click(estBtn);
    expect(getRowIds()).toEqual(["SCAL-2", "SCAL-3", "SCAL-1", "SCAL-4"]);
  });
});
