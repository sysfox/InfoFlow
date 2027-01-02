import i18n from "../i18n";

/**
 * Converts Markdown-ish snippets into concise single-line plain text
 * suitable for inbox previews and command palette results.
 */
export function stripMarkdownPreview(raw: string): string {
  if (!raw) return "";
  let s = raw.replace(/\r\n/g, "\n");
  // Drop fenced code delimiters, keep inner content collapsed.
  s = s.replace(/```[^\n]*\n?([\s\S]*?)```/g, "$1");
  s = s.replace(/~~~[^\n]*\n?([\s\S]*?)~~~/g, "$1");
  // Remove markdown table separator rows like | --- | --- |
  s = s.replace(/^\s*\|?(?:\s*:?-+:?\s*\|)+\s*:?-*:?\s*$/gm, " ");
  // Remove leading heading, blockquote, list markers.
  s = s.replace(/^\s{0,3}#{1,6}\s+/gm, "");
  s = s.replace(/^\s{0,3}>\s?/gm, "");
  s = s.replace(/^\s*[-*+]\s+\[[ xX]\]\s+/gm, "");
  s = s.replace(/^\s*[-*+]\s+/gm, "");
  // Unwrap images and links.
  s = s.replace(/!\[([^\]]*)\]\([^)]+\)/g, "$1");
  s = s.replace(/\[([^\]]+)\]\([^)]+\)/g, "$1");
  // Unwrap inline code and emphasis markers.
  s = s.replace(/`([^`]*)`/g, "$1");
  s = s.replace(/(\*\*|__|\*|_|~~)([^*\n_~]+)\1/g, "$2");
  // Replace table pipes with spaces.
  s = s.replace(/\|/g, " ");
  // Collapse whitespace and newlines.
  return s.replace(/\s+/g, " ").trim();
}

const DEFAULT_STATE_KEYS = {
  backlog: "common:stateGroups.backlog.label",
  todo: "common:defaultStates.todo",
  "in progress": "common:stateGroups.started.label",
  done: "common:stateGroups.completed.label",
  cancelled: "common:stateGroups.cancelled.label",
} as const;

type TranslateFn = (key: string, opts?: { defaultValue?: string }) => string;

/**
 * Localizes built-in default workflow state names while leaving custom state names intact.
 */
export function localizeStateName(name: string | undefined, translate?: TranslateFn): string {
  if (!name) return "";
  const key = DEFAULT_STATE_KEYS[name.trim().toLowerCase() as keyof typeof DEFAULT_STATE_KEYS];
  if (!key) return name;
  if (translate) return translate(key, { defaultValue: name });
  return i18n.t(key, { defaultValue: name });
}
