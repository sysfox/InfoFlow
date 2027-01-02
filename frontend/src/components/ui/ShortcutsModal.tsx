import { useTranslation } from "react-i18next";
import { Modal } from "./Modal";

export interface ShortcutsModalProps {
  open: boolean;
  onClose: () => void;
}

const SHORTCUT_GROUPS = [
  {
    titleKey: "shortcuts.groups.general",
    items: [
      { keys: ["?"], labelKey: "shortcuts.items.showHelp" },
      { keys: ["Esc"], labelKey: "shortcuts.items.closeOverlay" },
    ],
  },
  {
    titleKey: "shortcuts.groups.issues",
    items: [
      { keys: ["c"], labelKey: "shortcuts.items.createIssue" },
      { keys: ["j"], labelKey: "shortcuts.items.nextIssue" },
      { keys: ["k"], labelKey: "shortcuts.items.prevIssue" },
    ],
  },
] as const;

export function isEditableEventTarget(target: EventTarget | null): boolean {
  if (!(target instanceof HTMLElement)) return false;
  const tag = target.tagName;
  if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return true;
  if (target.isContentEditable) return true;
  return Boolean(target.closest("[contenteditable='true'], [role='textbox']"));
}

export function ShortcutsModal({ open, onClose }: ShortcutsModalProps) {
  const { t } = useTranslation("common");

  return (
    <Modal open={open} onClose={onClose} title={t("shortcuts.title")} size="sm">
      <div className="space-y-4">
        {SHORTCUT_GROUPS.map((group) => (
          <div key={group.titleKey} className="space-y-2">
            <h3 className="text-11 font-semibold uppercase tracking-wide text-tertiary">
              {t(group.titleKey)}
            </h3>
            <ul className="divide-y divide-subtle rounded-lg border border-subtle bg-layer-1/50">
              {group.items.map((item) => (
                <li
                  key={item.labelKey}
                  className="flex items-center justify-between gap-4 px-3 py-2 text-13"
                >
                  <span className="text-primary">{t(item.labelKey)}</span>
                  <span className="flex items-center gap-1 shrink-0">
                    {item.keys.map((key) => (
                      <kbd
                        key={key}
                        className="inline-flex min-w-[24px] items-center justify-center rounded border border-strong bg-surface-1 px-1.5 py-0.5 font-mono text-11 font-medium text-secondary shadow-xs"
                      >
                        {key}
                      </kbd>
                    ))}
                  </span>
                </li>
              ))}
            </ul>
          </div>
        ))}
      </div>
    </Modal>
  );
}
