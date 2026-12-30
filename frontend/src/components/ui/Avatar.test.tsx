import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import i18n from "../../i18n";
import { Avatar } from "./Avatar";

describe("Avatar", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
    window.__INFOFLOW_CONFIG__ = { apiBaseUrl: "https://api.example.com" };
  });

  afterEach(() => {
    delete window.__INFOFLOW_CONFIG__;
    vi.restoreAllMocks();
  });

  it("renders colored initials when src is absent", () => {
    render(<Avatar name="Alice Smith" color="#3f76ff" />);
    expect(screen.getByText("AS")).toBeInTheDocument();
    expect(screen.queryByRole("img")).not.toBeInTheDocument();
  });

  it("resolves relative src via buildApiUrl and preserves absolute https URLs", () => {
    const { rerender } = render(
      <Avatar name="Alice" src="/api/v1/users/u-1/avatar?exp=123&sig=abc" />
    );
    const relImg = screen.getByRole("img", { name: "Alice" });
    expect(relImg).toHaveAttribute(
      "src",
      "https://api.example.com/api/v1/users/u-1/avatar?exp=123&sig=abc"
    );

    rerender(<Avatar name="Alice" src="https://cdn.example.com/avatars/u-1/a1.png" />);
    const absImg = screen.getByRole("img", { name: "Alice" });
    expect(absImg).toHaveAttribute("src", "https://cdn.example.com/avatars/u-1/a1.png");
  });

  it("falls back to initials on image error and retries when src changes", () => {
    const { rerender } = render(
      <Avatar name="Bob Lee" src="https://cdn.example.com/broken.png" />
    );
    const img = screen.getByRole("img", { name: "Bob Lee" });
    fireEvent.error(img);

    expect(screen.queryByRole("img")).not.toBeInTheDocument();
    expect(screen.getByText("BL")).toBeInTheDocument();

    rerender(<Avatar name="Bob Lee" src="https://cdn.example.com/fixed.png" />);
    const retried = screen.getByRole("img", { name: "Bob Lee" });
    expect(retried).toHaveAttribute("src", "https://cdn.example.com/fixed.png");
  });
});
