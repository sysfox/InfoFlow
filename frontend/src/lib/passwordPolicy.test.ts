import { describe, expect, it } from "vitest";
import {
  evaluatePassword,
  getFirstPasswordErrorKey,
  isStrongPassword,
  PASSWORD_MAX_LENGTH,
  PASSWORD_MIN_LENGTH,
} from "./passwordPolicy";

describe("passwordPolicy", () => {
  it("reports empty password as invalid with empty level and score 0", () => {
    const res = evaluatePassword("");
    expect(res.isValid).toBe(false);
    expect(res.score).toBe(0);
    expect(res.level).toBe("empty");
    expect(res.failedRules).toEqual(["minLength", "uppercase", "lowercase", "digit", "special"]);
    expect(isStrongPassword("")).toBe(false);
    expect(getFirstPasswordErrorKey("")).toBe("minLength");
  });

  it("rejects passwords shorter than 12 characters even with all character classes", () => {
    const short = "Ab1!Ab1!Ab1"; // 11 chars
    expect(short.length).toBe(PASSWORD_MIN_LENGTH - 1);
    const res = evaluatePassword(short);
    expect(res.isValid).toBe(false);
    expect(res.rules.minLength).toBe(false);
    expect(res.rules.uppercase).toBe(true);
    expect(res.rules.lowercase).toBe(true);
    expect(res.rules.digit).toBe(true);
    expect(res.rules.special).toBe(true);
    expect(res.score).toBe(3);
    expect(res.level).toBe("good");
    expect(getFirstPasswordErrorKey(short)).toBe("minLength");
  });

  it("rejects passwords missing each individual character class", () => {
    expect(getFirstPasswordErrorKey("abcdef12345!")).toBe("uppercase");
    expect(getFirstPasswordErrorKey("ABCDEF12345!")).toBe("lowercase");
    expect(getFirstPasswordErrorKey("Abcdefghijk!")).toBe("digit");
    expect(getFirstPasswordErrorKey("Abcdefghij12")).toBe("special");
  });

  it("does not count whitespace alone as a special character", () => {
    const res = evaluatePassword("Abcdefghij1 ");
    expect(res.isValid).toBe(false);
    expect(res.rules.special).toBe(false);
    expect(getFirstPasswordErrorKey("Abcdefghij1 ")).toBe("special");
  });

  it("rejects passwords exceeding 128 ASCII chars or 128 UTF-8 bytes", () => {
    const tooLongAscii = "A1!a" + "x".repeat(PASSWORD_MAX_LENGTH);
    const resAscii = evaluatePassword(tooLongAscii);
    expect(resAscii.isValid).toBe(false);
    expect(resAscii.rules.maxLength).toBe(false);
    expect(resAscii.score).toBe(0);
    expect(resAscii.level).toBe("weak");
    expect(getFirstPasswordErrorKey(tooLongAscii)).toBe("maxLength");

    // 45 CJK chars = 135 UTF-8 bytes (> 128 bytes even though length < 128)
    const tooLongUtf8 = "Aa1!" + "密".repeat(45);
    const resUtf8 = evaluatePassword(tooLongUtf8);
    expect(resUtf8.isValid).toBe(false);
    expect(resUtf8.byteLength).toBeGreaterThan(PASSWORD_MAX_LENGTH);
    expect(resUtf8.rules.maxLength).toBe(false);
  });

  it("accepts a strong password of exactly 12 characters", () => {
    const exact12 = "Str0ng!Pass1";
    expect(exact12.length).toBe(PASSWORD_MIN_LENGTH);
    const res = evaluatePassword(exact12);
    expect(res.isValid).toBe(true);
    expect(res.score).toBe(4);
    expect(res.level).toBe("strong");
    expect(res.failedRules).toEqual([]);
    expect(isStrongPassword(exact12)).toBe(true);
    expect(getFirstPasswordErrorKey(exact12)).toBeNull();
  });

  it("accepts a strong password of exactly 128 ASCII characters", () => {
    const exact128 = "Aa1!" + "z".repeat(PASSWORD_MAX_LENGTH - 4);
    expect(exact128.length).toBe(PASSWORD_MAX_LENGTH);
    expect(isStrongPassword(exact128)).toBe(true);
  });

  it("computes progressive strength levels", () => {
    expect(evaluatePassword("abc").level).toBe("weak");
    expect(evaluatePassword("Abc1").level).toBe("fair");
    expect(evaluatePassword("Abc1!").level).toBe("good");
    expect(evaluatePassword("Abc1!defghij").level).toBe("strong");
  });
});
