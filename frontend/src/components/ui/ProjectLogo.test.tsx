import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ProjectLogo } from "./ProjectIcon";

describe("ProjectLogo", () => {
  it("renders uploaded logo image and falls back to icon or Unicode initials on error", () => {
    const { rerender } = render(
      <ProjectLogo
        name="Core Platform"
        identifier="核心平台"
        icon="rocket"
        logoUrl="https://cdn.example.com/logos/p-1.png"
      />
    );
    const img = screen.getByRole("img", { name: "Core Platform" });
    expect(img).toHaveAttribute("src", "https://cdn.example.com/logos/p-1.png");

    // Simulate broken image -> falls back to icon SVG (no img element).
    fireEvent.error(img);
    expect(screen.queryByRole("img", { name: "Core Platform" })).not.toBeInTheDocument();

    // Without icon -> falls back to Unicode-safe 2-rune initials.
    rerender(
      <ProjectLogo
        name="Core Platform"
        identifier="核心平台"
        icon=""
        logoUrl=""
      />
    );
    expect(screen.getByText("核心")).toBeInTheDocument();
  });

  it("rejects unsafe non-http(s) and protocol-relative logo urls", () => {
    const { rerender } = render(
      <ProjectLogo
        name="Bad Logo"
        identifier="BAD"
        icon=""
        logoUrl="javascript:alert(1)"
      />
    );
    expect(screen.queryByRole("img")).not.toBeInTheDocument();
    expect(screen.getByText("BA")).toBeInTheDocument();

    rerender(
      <ProjectLogo
        name="Protocol Relative"
        identifier="PR"
        icon=""
        logoUrl="//evil.example.com/logo.png"
      />
    );
    expect(screen.queryByRole("img")).not.toBeInTheDocument();
    expect(screen.getByText("PR")).toBeInTheDocument();
  });
});
