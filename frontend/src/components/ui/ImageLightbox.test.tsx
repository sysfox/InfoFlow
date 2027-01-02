import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ImageLightbox } from "./ImageLightbox";

describe("ImageLightbox", () => {
  it("renders nothing when src is null", () => {
    const { container } = render(<ImageLightbox src={null} onClose={vi.fn()} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("closes on Escape and backdrop click", () => {
    const onClose = vi.fn();
    render(<ImageLightbox src="https://example.com/a.png" alt="Preview" onClose={onClose} />);
    const dialog = screen.getByRole("dialog", { name: "Preview" });
    fireEvent.keyDown(window, { key: "Escape" });
    expect(onClose).toHaveBeenCalledTimes(1);
    fireEvent.click(dialog);
    expect(onClose).toHaveBeenCalledTimes(2);
  });
});
