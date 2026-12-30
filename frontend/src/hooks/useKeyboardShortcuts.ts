import { useEffect, useRef } from "react";

export interface ShortcutBinding {
  /** Key combo (e.g. "j", "c", "mod+k", "shift+?") or space-separated chord (e.g. "g i"). */
  keys: string;
  handler: (event: KeyboardEvent) => void;
  /** Allow firing while focus is inside an input, textarea, select, or contenteditable element. */
  allowInInput?: boolean;
  /** Disable this individual binding. */
  enabled?: boolean;
  /** Optional label for shortcut help dialogs. */
  description?: string;
}

export interface UseKeyboardShortcutsOptions {
  enabled?: boolean;
  /** Timeout in milliseconds between keys of a chord sequence (default 900). */
  sequenceTimeoutMs?: number;
}

function isEditableTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return true;
  if (target.isContentEditable) return true;
  return Boolean(target.closest('[contenteditable="true"]'));
}

function normalizeToken(raw: string): string {
  const token = raw.trim().toLowerCase();
  if (token === "esc") return "escape";
  if (token === "space") return " ";
  return token;
}

function matchesSingleStep(event: KeyboardEvent, step: string): boolean {
  const parts = step.split("+").map((p) => normalizeToken(p));
  const keyToken = parts[parts.length - 1];
  const modifiers = new Set(parts.slice(0, -1));

  const wantsMod = modifiers.has("mod");
  const wantsCtrl = modifiers.has("ctrl") || modifiers.has("control");
  const wantsMeta = modifiers.has("meta") || modifiers.has("cmd");
  const wantsAlt = modifiers.has("alt") || modifiers.has("option");
  const wantsShift = modifiers.has("shift");

  if (wantsMod) {
    if (!(event.metaKey || event.ctrlKey)) return false;
  } else {
    if (event.ctrlKey !== wantsCtrl) return false;
    if (event.metaKey !== wantsMeta) return false;
  }
  if (event.altKey !== wantsAlt) return false;

  const eventKey = normalizeToken(event.key);
  if (keyToken !== eventKey) return false;

  // For shifted punctuation like "?" or uppercase letters, allow implicit Shift.
  const isPunctuationShift = event.shiftKey && !wantsShift && eventKey.length === 1 && !/[a-z]/.test(eventKey);
  if (wantsShift && !event.shiftKey) return false;
  if (!wantsShift && event.shiftKey && !isPunctuationShift) return false;

  return true;
}

export function useKeyboardShortcuts(
  bindings: ShortcutBinding[],
  options: UseKeyboardShortcutsOptions = {}
): void {
  const { enabled = true, sequenceTimeoutMs = 900 } = options;
  const bindingsRef = useRef<ShortcutBinding[]>(bindings);
  bindingsRef.current = bindings;

  useEffect(() => {
    if (!enabled || typeof window === "undefined") return;

    let buffer: string[] = [];
    let resetTimer: number | null = null;

    const clearBuffer = () => {
      buffer = [];
      if (resetTimer !== null) {
        window.clearTimeout(resetTimer);
        resetTimer = null;
      }
    };

    const scheduleClear = () => {
      if (resetTimer !== null) {
        window.clearTimeout(resetTimer);
      }
      resetTimer = window.setTimeout(clearBuffer, sequenceTimeoutMs);
    };

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing) return;
      const inInput = isEditableTarget(event.target);
      const activeBindings = bindingsRef.current;

      // Skip bare modifier key presses so chords stay intact.
      if (event.key === "Shift" || event.key === "Control" || event.key === "Meta" || event.key === "Alt") {
        return;
      }

      // First try direct single-step bindings (including modifier combos).
      for (const binding of activeBindings) {
        if (binding.enabled === false) continue;
        if (inInput && !binding.allowInInput) continue;
        const steps = binding.keys.trim().split(/\s+/).filter(Boolean);
        if (steps.length === 1 && matchesSingleStep(event, steps[0])) {
          // If this single key is also the prefix of a chord (e.g. "g"), don't swallow it unless no chord matches.
          const isChordPrefix =
            !event.ctrlKey &&
            !event.metaKey &&
            !event.altKey &&
            activeBindings.some((other) => {
              if (other.enabled === false || (inInput && !other.allowInInput)) return false;
              const otherSteps = other.keys.trim().split(/\s+/).filter(Boolean);
              return otherSteps.length > 1 && normalizeToken(otherSteps[0]) === normalizeToken(event.key);
            });
          if (!isChordPrefix) {
            clearBuffer();
            event.preventDefault();
            binding.handler(event);
            return;
          }
        }
      }

      if (inInput || event.ctrlKey || event.metaKey || event.altKey) {
        clearBuffer();
        return;
      }

      const key = normalizeToken(event.key);
      const nextBuffer = [...buffer, key];

      let hasPrefixMatch = false;
      for (const binding of activeBindings) {
        if (binding.enabled === false) continue;
        const steps = binding.keys.trim().split(/\s+/).filter(Boolean).map(normalizeToken);
        if (steps.length < 2) continue;
        if (steps.length === nextBuffer.length && steps.every((s, i) => s === nextBuffer[i])) {
          clearBuffer();
          event.preventDefault();
          binding.handler(event);
          return;
        }
        if (steps.length > nextBuffer.length && nextBuffer.every((s, i) => s === steps[i])) {
          hasPrefixMatch = true;
        }
      }

      if (hasPrefixMatch) {
        buffer = nextBuffer;
        scheduleClear();
      } else {
        clearBuffer();
      }
    };

    window.addEventListener("keydown", onKeyDown);
    return () => {
      window.removeEventListener("keydown", onKeyDown);
      clearBuffer();
    };
  }, [enabled, sequenceTimeoutMs]);
}
