export const PROJECT_IDENTIFIER_MAX_RUNES = 64;
export const PROJECT_IDENTIFIER_MAX_BYTES = 256;

export type ProjectIdentifierErrorCode =
  | "empty"
  | "too_long"
  | "invalid_chars";

export function validateProjectIdentifier(raw: string):
  | { ok: true; value: string }
  | { ok: false; code: ProjectIdentifierErrorCode } {
  const value = raw.trim();
  if (!value) {
    return { ok: false, code: "empty" };
  }
  const runes = Array.from(value);
  if (runes.length > PROJECT_IDENTIFIER_MAX_RUNES) {
    return { ok: false, code: "too_long" };
  }
  const byteLen = new TextEncoder().encode(value).length;
  if (byteLen > PROJECT_IDENTIFIER_MAX_BYTES) {
    return { ok: false, code: "too_long" };
  }
  for (const ch of runes) {
    const cp = ch.codePointAt(0) ?? 0;
    if (ch === "/" || ch === "\\" || cp < 0x20 || (cp >= 0x7f && cp <= 0x9f)) {
      return { ok: false, code: "invalid_chars" };
    }
  }
  return { ok: true, value };
}

export function suggestProjectIdentifier(name: string): string {
  const cleaned = name
    .trim()
    .replace(/[\u0000-\u001f\u007f-\u009f/\\]/g, "");
  return Array.from(cleaned).slice(0, 4).join("");
}

export function projectIdentifierInitials(identifier: string): string {
  return Array.from(identifier.trim()).slice(0, 2).join("");
}
