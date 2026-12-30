import { beforeEach, describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";
import i18n from "../i18n";
import enAuth from "../i18n/locales/en/auth.json";
import zhAuth from "../i18n/locales/zh-CN/auth.json";
import enSettings from "../i18n/locales/en/settings.json";
import zhSettings from "../i18n/locales/zh-CN/settings.json";
import { PasswordStrengthIndicator } from "./PasswordStrengthIndicator";

function flattenKeys(obj: unknown, prefix = ""): string[] {
  const keys: string[] = [];
  if (obj && typeof obj === "object" && !Array.isArray(obj)) {
    for (const [k, v] of Object.entries(obj as Record<string, unknown>)) {
      const next = prefix ? `${prefix}.${k}` : k;
      if (v && typeof v === "object" && !Array.isArray(v)) {
        keys.push(...flattenKeys(v, next));
      } else {
        keys.push(next);
      }
    }
  }
  return keys.sort();
}

describe("PasswordStrengthIndicator", () => {
  beforeEach(async () => {
    await i18n.changeLanguage("en");
  });

  it("renders nothing when password is empty by default", () => {
    const { container } = render(<PasswordStrengthIndicator password="" />);
    expect(container.firstChild).toBeNull();
  });

  it("renders checklist and meter when showWhenEmpty is true", () => {
    render(<PasswordStrengthIndicator password="" showWhenEmpty />);
    expect(screen.getByRole("progressbar", { name: "Password strength" })).toHaveAttribute(
      "aria-valuenow",
      "0"
    );
    expect(screen.getByText("12+ characters")).toBeInTheDocument();
    expect(screen.getByText("Uppercase (A-Z)")).toBeInTheDocument();
    expect(screen.getByText("Lowercase (a-z)")).toBeInTheDocument();
    expect(screen.getByText("Number (0-9)")).toBeInTheDocument();
    expect(screen.getByText("Special symbol")).toBeInTheDocument();
  });

  it("shows Weak for short simple passwords and Strong when all criteria pass", () => {
    const { rerender } = render(<PasswordStrengthIndicator password="abc" />);
    expect(screen.getByText("Weak")).toBeInTheDocument();
    expect(screen.getByRole("progressbar")).toHaveAttribute("aria-valuenow", "1");

    rerender(<PasswordStrengthIndicator password="Str0ng!Pass1" />);
    expect(screen.getByText("Strong")).toBeInTheDocument();
    expect(screen.getByRole("progressbar")).toHaveAttribute("aria-valuenow", "4");
  });

  it("shows max length error when exceeding 128 bytes", () => {
    render(<PasswordStrengthIndicator password={"Aa1!" + "x".repeat(130)} />);
    expect(screen.getByText("Password must be at most 128 bytes.")).toBeInTheDocument();
    expect(screen.getByRole("progressbar")).toHaveAttribute("aria-valuenow", "0");
  });

  it("maintains symmetric en and zh-CN keys for auth and settings locales", () => {
    expect(flattenKeys(enAuth)).toEqual(flattenKeys(zhAuth));
    expect(flattenKeys(enSettings)).toEqual(flattenKeys(zhSettings));
  });
});
