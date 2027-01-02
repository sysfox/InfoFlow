import { describe, expect, it } from "vitest";
import { localizeStateName, stripMarkdownPreview } from "./plainText";
import { localizeNotificationTitle } from "../features/inbox/api";

describe("stripMarkdownPreview", () => {
  it("removes headings, fenced code delimiters, tables, links, and inline markers", () => {
    const raw = [
      "## Summary",
      "Check [docs](https://example.com) and `code` with **bold**.",
      "| Field | Length |",
      "| --- | --- |",
      "| name | 32 |",
      "```ts",
      "const x = 1;",
      "```",
    ].join("\n");
    const out = stripMarkdownPreview(raw);
    expect(out).not.toContain("##");
    expect(out).not.toContain("| --- |");
    expect(out).not.toContain("```");
    expect(out).not.toContain("https://example.com");
    expect(out).toContain("Summary");
    expect(out).toContain("docs");
    expect(out).toContain("bold");
    expect(out).toContain("const x = 1;");
  });
});

describe("localizeStateName", () => {
  it("maps default workflow states and leaves custom states intact", () => {
    const dict: Record<string, string> = {
      "common:stateGroups.backlog.label": "待规划",
      "common:defaultStates.todo": "待办",
      "common:stateGroups.started.label": "进行中",
      "common:stateGroups.completed.label": "已完成",
      "common:stateGroups.cancelled.label": "已取消",
    };
    const t = (key: string, opts?: { defaultValue?: string }) => dict[key] ?? opts?.defaultValue ?? key;
    expect(localizeStateName("Backlog", t)).toBe("待规划");
    expect(localizeStateName("Todo", t)).toBe("待办");
    expect(localizeStateName("In Progress", t)).toBe("进行中");
    expect(localizeStateName("Done", t)).toBe("已完成");
    expect(localizeStateName("Cancelled", t)).toBe("已取消");
    expect(localizeStateName("QA Review", t)).toBe("QA Review");
  });
});

describe("localizeNotificationTitle State changed on", () => {
  it("translates State changed on prefix in zh-CN", () => {
    expect(localizeNotificationTitle("State changed on DESK-1: Fix bug", "zh-CN")).toBe(
      "状态已变更：DESK-1: Fix bug"
    );
    expect(localizeNotificationTitle("State changed on DESK-1: Fix bug", "en")).toBe(
      "State changed on DESK-1: Fix bug"
    );
  });
});
