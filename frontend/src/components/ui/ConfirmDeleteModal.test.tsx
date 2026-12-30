import { describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ConfirmDeleteModal } from "./ConfirmDeleteModal";

describe("ConfirmDeleteModal", () => {
  it("keeps confirm disabled until exact expectedValue is typed", async () => {
    const user = userEvent.setup();
    const onConfirm = vi.fn();
    render(
      <ConfirmDeleteModal
        open
        onClose={vi.fn()}
        onConfirm={onConfirm}
        title="Delete workspace"
        description="This action cannot be undone."
        resourceType="Workspace"
        resourceName="Acme Lab"
        expectedValue="Acme Lab"
        confirmText="Delete workspace"
      />
    );

    const confirmBtn = screen.getByRole("button", { name: "Delete workspace" });
    expect(confirmBtn).toBeDisabled();
    expect(screen.getByText("Workspace")).toBeInTheDocument();
    expect(screen.getByText("Acme Lab")).toBeInTheDocument();

    const input = screen.getByRole("textbox");
    await user.type(input, "Acme");
    expect(confirmBtn).toBeDisabled();
    expect(screen.getByText("Input does not match.")).toBeInTheDocument();

    await user.type(input, " Lab");
    expect(confirmBtn).toBeEnabled();
    await user.click(confirmBtn);
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it("requires both exact typed value and acknowledgement checkbox when requireAck is set", async () => {
    const user = userEvent.setup();
    const onConfirm = vi.fn();
    render(
      <ConfirmDeleteModal
        open
        onClose={vi.fn()}
        onConfirm={onConfirm}
        title="Delete printer"
        description="Removes printer config."
        expectedValue="P1S-Lab"
        requireAck
        confirmText="Confirm delete"
      />
    );

    const confirmBtn = screen.getByRole("button", { name: "Confirm delete" });
    const input = screen.getByRole("textbox");
    const checkbox = screen.getByRole("checkbox");

    expect(confirmBtn).toBeDisabled();
    await user.type(input, "P1S-Lab");
    expect(confirmBtn).toBeDisabled();

    await user.click(checkbox);
    expect(confirmBtn).toBeEnabled();

    await user.click(confirmBtn);
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it("submits via Enter only when enabled and resets state on reopen", async () => {
    const user = userEvent.setup();
    const onConfirm = vi.fn();
    const { rerender } = render(
      <ConfirmDeleteModal
        open
        onClose={vi.fn()}
        onConfirm={onConfirm}
        title="Delete node"
        description="Permanent deletion."
        expectedValue="node-1"
        confirmText="Delete node"
      />
    );

    const input = screen.getByRole("textbox");
    await user.type(input, "wrong{Enter}");
    expect(onConfirm).not.toHaveBeenCalled();

    await user.clear(input);
    await user.type(input, "node-1{Enter}");
    expect(onConfirm).toHaveBeenCalledTimes(1);

    rerender(
      <ConfirmDeleteModal
        open={false}
        onClose={vi.fn()}
        onConfirm={onConfirm}
        title="Delete node"
        description="Permanent deletion."
        expectedValue="node-1"
        confirmText="Delete node"
      />
    );
    rerender(
      <ConfirmDeleteModal
        open
        onClose={vi.fn()}
        onConfirm={onConfirm}
        title="Delete node"
        description="Permanent deletion."
        expectedValue="node-1"
        confirmText="Delete node"
      />
    );

    expect(screen.getByRole("textbox")).toHaveValue("");
    expect(screen.getByRole("button", { name: "Delete node" })).toBeDisabled();
  });

  it("renders inline error alert and blocks closing while loading", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    render(
      <ConfirmDeleteModal
        open
        onClose={onClose}
        onConfirm={vi.fn()}
        title="Delete project"
        description="Permanent."
        confirmText="Delete"
        loading
        error="Permission denied"
      />
    );

    expect(screen.getByRole("alert")).toHaveTextContent("Permission denied");
    const cancelBtn = screen.getByRole("button", { name: "Cancel" });
    expect(cancelBtn).toBeDisabled();
    await user.click(cancelBtn);
    expect(onClose).not.toHaveBeenCalled();
  });
});
