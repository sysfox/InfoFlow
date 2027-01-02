import { describe, expect, it } from "vitest";
import { isSafeHttpUrl, isSafeRelativePath, resolveSafeUrl } from "./safeUrl";

describe("isSafeHttpUrl", () => {
  it("accepts plain http(s) URLs", () => {
    expect(isSafeHttpUrl("https://example.com/a?b=1")).toBe(true);
    expect(isSafeHttpUrl("http://example.com")).toBe(true);
  });

  it("rejects other schemes, credentials and malformed input", () => {
    expect(isSafeHttpUrl("javascript:alert(1)")).toBe(false);
    expect(isSafeHttpUrl("data:text/html,x")).toBe(false);
    expect(isSafeHttpUrl("https://user:pw@example.com")).toBe(false);
    expect(isSafeHttpUrl("https://exa\tmple.com")).toBe(false);
    expect(isSafeHttpUrl("/relative")).toBe(false);
    expect(isSafeHttpUrl("")).toBe(false);
    expect(isSafeHttpUrl(null)).toBe(false);
  });
});

describe("isSafeRelativePath", () => {
  it("accepts same-origin absolute paths", () => {
    expect(isSafeRelativePath("/api/v1/x?y=1")).toBe(true);
  });

  it("rejects protocol-relative, backslash and control-char paths", () => {
    expect(isSafeRelativePath("//evil.example")).toBe(false);
    expect(isSafeRelativePath("/\\evil.example")).toBe(false);
    expect(isSafeRelativePath("/\t/evil.example")).toBe(false);
    expect(isSafeRelativePath("https://evil.example")).toBe(false);
    expect(isSafeRelativePath("relative")).toBe(false);
    expect(isSafeRelativePath(undefined)).toBe(false);
  });
});

describe("resolveSafeUrl", () => {
  const resolve = (p: string) => `https://api.test${p}`;
  it("resolves relative paths and passes http(s) through", () => {
    expect(resolveSafeUrl("/a/b", resolve)).toBe("https://api.test/a/b");
    expect(resolveSafeUrl("https://cdn.test/x", resolve)).toBe("https://cdn.test/x");
  });
  it("returns null for unsafe values", () => {
    expect(resolveSafeUrl("//evil.test/x", resolve)).toBeNull();
    expect(resolveSafeUrl("javascript:alert(1)", resolve)).toBeNull();
    expect(resolveSafeUrl("", resolve)).toBeNull();
  });
});
