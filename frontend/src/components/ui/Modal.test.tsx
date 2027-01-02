import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { Modal } from "./Modal";

describe("Modal accessibility & keyboard behavior", () => {
  it("sets role='dialog', aria-modal='true', aria-labelledby, focuses first input, and closes on Escape", () => {
    const onClose = vi.fn();
    render(
      <Modal open onClose={onClose} title="Create issue" description="Fill out details">
        <form>
          <input aria-label="Title" placeholder="Issue title" />
          <button type="submit">Save</button>
        </form>
      </Modal>
    );

    const dialog = screen.getByRole("dialog");
    expect(dialog).toHaveAttribute("aria-modal", "true");
    expect(dialog).toHaveAttribute("aria-labelledby");
    expect(dialog).toHaveAttribute("aria-describedby");

    // First input should receive focus instead of the header close button
    expect(screen.getByLabelText("Title")).toHaveFocus();

    // IME composition Escape should NOT close
    fireEvent.keyDown(dialog, { key: "Escape", isComposing: true });
    expect(onClose).not.toHaveBeenCalled();

    // Normal Escape closes modal
    fireEvent.keyDown(dialog, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
