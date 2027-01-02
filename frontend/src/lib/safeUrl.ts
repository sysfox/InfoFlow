// eslint-disable-next-line no-control-regex
const CONTROL_OR_BACKSLASH_RE = /[\u0000-\u001f\u007f\\]/;

/** Absolute http(s) URL without embedded credentials. */
export function isSafeHttpUrl(raw?: string | null): boolean {
  if (!raw) return false;
  const trimmed = raw.trim();
  if (!trimmed || CONTROL_OR_BACKSLASH_RE.test(trimmed)) return false;
  try {
    const u = new URL(trimmed);
    return (u.protocol === "https:" || u.protocol === "http:") && !u.username && !u.password;
  } catch {
    return false;
  }
}

/** Same-origin absolute path; rejects protocol-relative (`//`, `/\`) and control characters. */
export function isSafeRelativePath(raw?: string | null): boolean {
  if (!raw || !raw.startsWith("/")) return false;
  if (raw.startsWith("//") || raw.startsWith("/\\")) return false;
  return !CONTROL_OR_BACKSLASH_RE.test(raw);
}

/** Resolve a server-provided URL: absolute http(s) as-is, safe relative paths via `resolvePath`, otherwise null. */
export function resolveSafeUrl(raw: string | null | undefined, resolvePath: (path: string) => string): string | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (isSafeHttpUrl(trimmed)) return trimmed;
  if (isSafeRelativePath(trimmed)) return resolvePath(trimmed);
  return null;
}
