import { afterEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { useKeyboardShortcuts } from "./useKeyboardShortcuts";

describe("useKeyboardShortcuts", () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it("fires single-key and modifier bindings", () => {
    const onJ = vi.fn();
    const onModK = vi.fn();
    renderHook(() =>
      useKeyboardShortcuts([
        { keys: "j", handler: onJ },
        { keys: "mod+k", handler: onModK },
      ])
    );

    window.dispatchEvent(new KeyboardEvent("keydown", { key: "j" }));
    expect(onJ).toHaveBeenCalledTimes(1);

    window.dispatchEvent(new KeyboardEvent("keydown", { key: "k", ctrlKey: true }));
    expect(onModK).toHaveBeenCalledTimes(1);

    window.dispatchEvent(new KeyboardEvent("keydown", { key: "k", metaKey: true }));
    expect(onModK).toHaveBeenCalledTimes(2);
  });

  it("handles two-key chord sequences and resets after timeout", () => {
    vi.useFakeTimers();
    const onGoInbox = vi.fn();
    const onGoMyIssues = vi.fn();

    renderHook(() =>
      useKeyboardShortcuts(
        [
          { keys: "g i", handler: onGoInbox },
          { keys: "g m", handler: onGoMyIssues },
        ],
        { sequenceTimeoutMs: 500 }
      )
    );

    window.dispatchEvent(new KeyboardEvent("keydown", { key: "g" }));
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "i" }));
    expect(onGoInbox).toHaveBeenCalledTimes(1);

    window.dispatchEvent(new KeyboardEvent("keydown", { key: "g" }));
    act(() => {
      vi.advanceTimersByTime(600);
    });
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "m" }));
    expect(onGoMyIssues).not.toHaveBeenCalled();

    window.dispatchEvent(new KeyboardEvent("keydown", { key: "g" }));
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "m" }));
    expect(onGoMyIssues).toHaveBeenCalledTimes(1);
  });

  it("ignores editable targets unless allowInInput is true and ignores composing events", () => {
    const onC = vi.fn();
    const onEsc = vi.fn();
    renderHook(() =>
      useKeyboardShortcuts([
        { keys: "c", handler: onC },
        { keys: "escape", handler: onEsc, allowInInput: true },
      ])
    );

    const input = document.createElement("input");
    document.body.appendChild(input);
    try {
      input.dispatchEvent(new KeyboardEvent("keydown", { key: "c", bubbles: true }));
      expect(onC).not.toHaveBeenCalled();

      input.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
      expect(onEsc).toHaveBeenCalledTimes(1);

      window.dispatchEvent(new KeyboardEvent("keydown", { key: "c", isComposing: true }));
      expect(onC).not.toHaveBeenCalled();
    } finally {
      input.remove();
    }
  });

  it("respects enabled flags", () => {
    const onA = vi.fn();
    const onB = vi.fn();
    const { rerender } = renderHook(
      ({ enabled }) =>
        useKeyboardShortcuts(
          [
            { keys: "a", handler: onA, enabled: false },
            { keys: "b", handler: onB },
          ],
          { enabled }
        ),
      { initialProps: { enabled: true } }
    );

    window.dispatchEvent(new KeyboardEvent("keydown", { key: "a" }));
    expect(onA).not.toHaveBeenCalled();

    window.dispatchEvent(new KeyboardEvent("keydown", { key: "b" }));
    expect(onB).toHaveBeenCalledTimes(1);

    rerender({ enabled: false });
    window.dispatchEvent(new KeyboardEvent("keydown", { key: "b" }));
    expect(onB).toHaveBeenCalledTimes(1);
  });
});
