import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import i18n from "../../i18n";
import { isEditableEventTarget, ShortcutsModal } from "./ShortcutsModal";

describe("ShortcutsModal", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
  });

  afterEach(async () => {
    await i18n.changeLanguage("en");
    vi.restoreAllMocks();
  });

  it("renders localized shortcut groups and keys", async () => {
    render(<ShortcutsModal open onClose={() => {}} />);
    expect(screen.getByText("Keyboard shortcuts")).toBeInTheDocument();
    expect(screen.getByText("?")).toBeInTheDocument();
    expect(screen.getByText("c")).toBeInTheDocument();
    expect(screen.getByText("j")).toBeInTheDocument();
    expect(screen.getByText("k")).toBeInTheDocument();

    await i18n.changeLanguage("zh-CN");
    expect(await screen.findByText("键盘快捷键")).toBeInTheDocument();
  });

  it("detects editable targets to suppress shortcuts while typing", () => {
    const input = document.createElement("input");
    const textarea = document.createElement("textarea");
    const select = document.createElement("select");
    const div = document.createElement("div");
    expect(isEditableEventTarget(input)).toBe(true);
    expect(isEditableEventTarget(textarea)).toBe(true);
    expect(isEditableEventTarget(select)).toBe(true);
    expect(isEditableEventTarget(div)).toBe(false);
    expect(isEditableEventTarget(null)).toBe(false);
  });
});
