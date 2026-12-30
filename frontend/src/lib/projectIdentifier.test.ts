import { describe, expect, it } from "vitest";
import {
  PROJECT_IDENTIFIER_MAX_RUNES,
  projectIdentifierInitials,
  suggestProjectIdentifier,
  validateProjectIdentifier,
} from "./projectIdentifier";

describe("validateProjectIdentifier", () => {
  it("accepts arbitrary casing, numbers-first, symbols, spaces, and Unicode/CJK", () => {
    const cases = [
      "a",
      "INF",
      "inf-core",
      "MyProj_v2.0",
      "01",
      "2026-Q1",
      "core team",
      "核心平台",
      "🚀-AI",
      "プロジェクト#1",
      "  mixedCase  ",
    ];
    for (const input of cases) {
      const res = validateProjectIdentifier(input);
      expect(res.ok, `expected "${input}" to be valid`).toBe(true);
      if (res.ok) {
        expect(res.value).toBe(input.trim());
      }
    }
  });

  it("rejects empty, whitespace-only, overly long, control chars, and path separators", () => {
    expect(validateProjectIdentifier("")).toEqual({ ok: false, code: "empty" });
    expect(validateProjectIdentifier("   ")).toEqual({ ok: false, code: "empty" });
    expect(validateProjectIdentifier("a".repeat(PROJECT_IDENTIFIER_MAX_RUNES + 1))).toEqual({
      ok: false,
      code: "too_long",
    });
    expect(validateProjectIdentifier("a/b")).toEqual({ ok: false, code: "invalid_chars" });
    expect(validateProjectIdentifier("a\\b")).toEqual({ ok: false, code: "invalid_chars" });
    expect(validateProjectIdentifier("a\nb")).toEqual({ ok: false, code: "invalid_chars" });
    expect(validateProjectIdentifier("a\tb")).toEqual({ ok: false, code: "invalid_chars" });
    expect(validateProjectIdentifier("a\x00b")).toEqual({ ok: false, code: "invalid_chars" });
  });

  it("handles exact max rune length", () => {
    const exact = "项".repeat(PROJECT_IDENTIFIER_MAX_RUNES);
    expect(validateProjectIdentifier(exact)).toEqual({ ok: true, value: exact });
  });
});

describe("suggestProjectIdentifier & projectIdentifierInitials", () => {
  it("preserves Unicode and avoids splitting surrogate pairs", () => {
    expect(suggestProjectIdentifier("核心平台 v2")).toBe("核心平台");
    expect(suggestProjectIdentifier("a/b\\c")).toBe("abc");
    expect(projectIdentifierInitials("核心平台")).toBe("核心");
    expect(projectIdentifierInitials("🚀Launch")).toBe("🚀L");
  });
});
