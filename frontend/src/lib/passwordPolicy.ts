export const PASSWORD_MIN_LENGTH = 12;
export const PASSWORD_MAX_LENGTH = 128;

export type PasswordRuleKey =
  | "minLength"
  | "maxLength"
  | "uppercase"
  | "lowercase"
  | "digit"
  | "special";

export type PasswordStrengthLevel = "empty" | "weak" | "fair" | "good" | "strong";

export type PasswordRuleResults = Record<PasswordRuleKey, boolean>;

export interface PasswordEvaluation {
  isValid: boolean;
  /** 0 when empty or over maxLength; 1..4 otherwise (4 strictly means all rules pass). */
  score: 0 | 1 | 2 | 3 | 4;
  level: PasswordStrengthLevel;
  byteLength: number;
  rules: PasswordRuleResults;
  failedRules: PasswordRuleKey[];
}

export const CORE_PASSWORD_RULES: readonly Exclude<PasswordRuleKey, "maxLength">[] = [
  "minLength",
  "uppercase",
  "lowercase",
  "digit",
  "special",
];

const ORDERED_RULE_KEYS: readonly PasswordRuleKey[] = [
  "maxLength",
  "minLength",
  "uppercase",
  "lowercase",
  "digit",
  "special",
];

const UPPERCASE_RE = /[A-Z]/;
const LOWERCASE_RE = /[a-z]/;
const DIGIT_RE = /[0-9]/;
const SPECIAL_RE = /[^A-Za-z0-9\s]/;

const textEncoder = typeof TextEncoder !== "undefined" ? new TextEncoder() : null;

function utf8ByteLength(value: string): number {
  if (textEncoder) {
    return textEncoder.encode(value).length;
  }
  return value.length;
}

/**
 * Evaluates a candidate password against InfoFlow's strong password policy.
 * Enforces >= 12 chars, <= 128 UTF-8 bytes (matching backend Go `len(raw) <= 128`),
 * uppercase, lowercase, digit, and non-whitespace special character.
 */
export function evaluatePassword(password: string): PasswordEvaluation {
  const byteLength = utf8ByteLength(password);
  const rules: PasswordRuleResults = {
    minLength: password.length >= PASSWORD_MIN_LENGTH,
    maxLength: byteLength <= PASSWORD_MAX_LENGTH && password.length <= PASSWORD_MAX_LENGTH,
    uppercase: UPPERCASE_RE.test(password),
    lowercase: LOWERCASE_RE.test(password),
    digit: DIGIT_RE.test(password),
    special: SPECIAL_RE.test(password),
  };

  const failedRules = ORDERED_RULE_KEYS.filter((key) => !rules[key]);
  const isValid = failedRules.length === 0;

  if (password.length === 0) {
    return {
      isValid: false,
      score: 0,
      level: "empty",
      byteLength,
      rules,
      failedRules,
    };
  }

  if (!rules.maxLength) {
    return {
      isValid: false,
      score: 0,
      level: "weak",
      byteLength,
      rules,
      failedRules,
    };
  }

  const corePassed = CORE_PASSWORD_RULES.filter((key) => rules[key]).length;
  let score: 1 | 2 | 3 | 4;
  let level: Exclude<PasswordStrengthLevel, "empty">;

  if (isValid) {
    score = 4;
    level = "strong";
  } else if (corePassed >= 4) {
    score = 3;
    level = "good";
  } else if (corePassed === 3) {
    score = 2;
    level = "fair";
  } else {
    score = 1;
    level = "weak";
  }

  return {
    isValid,
    score,
    level,
    byteLength,
    rules,
    failedRules,
  };
}

export function isStrongPassword(password: string): boolean {
  return evaluatePassword(password).isValid;
}

export function getFirstPasswordErrorKey(password: string): PasswordRuleKey | null {
  return evaluatePassword(password).failedRules[0] ?? null;
}
