import { useMemo, useRef, useState, type ChangeEvent, type KeyboardEvent, type RefObject } from "react";
import {
  CheckSquare,
  ChevronRight,
  Code2,
  GitBranch,
  Heading1,
  Heading2,
  Heading3,
  Link2,
  MessageSquarePlus,
  PlusSquare,
  Table,
  Workflow,
} from "lucide-react";
import { Button, cn } from "../../components/ui";
import { usePageExtT } from "./api";

export interface TocHeading {
  level: number;
  text: string;
  line: number;
}

export function extractToc(markdown: string): TocHeading[] {
  const headings: TocHeading[] = [];
  const lines = markdown.split(/\r?\n/);
  let inFence = false;
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (/^(```|~~~)/.test(line.trim())) {
      inFence = !inFence;
      continue;
    }
    if (inFence) continue;
    const m = /^(#{1,6})\s+(.+?)\s*$/.exec(line);
    if (m) {
      headings.push({ level: m[1].length, text: m[2], line: i });
    }
  }
  return headings;
}

interface SlashCommand {
  id: string;
  labelKey: string;
  keywords: string;
  snippet: string;
  icon: typeof Heading1;
}

const SLASH_COMMANDS: SlashCommand[] = [
  { id: "h1", labelKey: "editor.commands.h1", keywords: "h1 heading title", snippet: "# ", icon: Heading1 },
  { id: "h2", labelKey: "editor.commands.h2", keywords: "h2 heading subtitle", snippet: "## ", icon: Heading2 },
  { id: "h3", labelKey: "editor.commands.h3", keywords: "h3 heading section", snippet: "### ", icon: Heading3 },
  {
    id: "callout",
    labelKey: "editor.commands.callout",
    keywords: "callout note info warning quote",
    snippet: "> [!NOTE]\n> ",
    icon: MessageSquarePlus,
  },
  {
    id: "checklist",
    labelKey: "editor.commands.checklist",
    keywords: "checklist todo task checkbox",
    snippet: "- [ ] ",
    icon: CheckSquare,
  },
  {
    id: "table",
    labelKey: "editor.commands.table",
    keywords: "table grid columns",
    snippet: "| Column 1 | Column 2 |\n| --- | --- |\n|  |  |\n",
    icon: Table,
  },
  {
    id: "code",
    labelKey: "editor.commands.code",
    keywords: "code snippet fence",
    snippet: "```\n\n```\n",
    icon: Code2,
  },
  {
    id: "mermaid",
    labelKey: "editor.commands.mermaid",
    keywords: "mermaid diagram chart flow",
    snippet: "```mermaid\nflowchart LR\n  A[Start] --> B[End]\n```\n",
    icon: Workflow,
  },
  {
    id: "issueRef",
    labelKey: "editor.commands.issueRef",
    keywords: "issue ref ticket mention",
    snippet: "PROJ-123 ",
    icon: GitBranch,
  },
  {
    id: "pageLink",
    labelKey: "editor.commands.pageLink",
    keywords: "page link wiki backlink",
    snippet: "[[Page Title]]",
    icon: Link2,
  },
  {
    id: "toggle",
    labelKey: "editor.commands.toggle",
    keywords: "toggle details collapse",
    snippet: "<details>\n<summary>Details</summary>\n\n\n</details>\n",
    icon: ChevronRight,
  },
];

export interface SlashMarkdownEditorProps {
  value: string;
  onChange: (next: string) => void;
  readOnly?: boolean;
  showToc?: boolean;
  ariaLabel?: string;
  placeholder?: string;
  textareaRef?: RefObject<HTMLTextAreaElement | null>;
  onCreateIssueFromSelection?: (selectedText: string) => void;
  onPageLinkTrigger?: (query: string) => void;
  onIssueRefTrigger?: (token: string) => void;
  className?: string;
}

export function SlashMarkdownEditor({
  value,
  onChange,
  readOnly = false,
  showToc = true,
  ariaLabel,
  placeholder,
  textareaRef: externalTextareaRef,
  onCreateIssueFromSelection,
  onPageLinkTrigger,
  onIssueRefTrigger,
  className,
}: SlashMarkdownEditorProps) {
  const t = usePageExtT();
  const internalRef = useRef<HTMLTextAreaElement>(null);
  const textareaRef = externalTextareaRef ?? internalRef;

  const [slashQuery, setSlashQuery] = useState<string | null>(null);
  const [slashStart, setSlashStart] = useState<number>(0);
  const [activeIndex, setActiveIndex] = useState(0);
  const [selectionText, setSelectionText] = useState("");

  const toc = useMemo(() => extractToc(value), [value]);

  const filteredCommands = useMemo(() => {
    if (slashQuery === null) return [];
    const q = slashQuery.trim().toLowerCase();
    if (!q) return SLASH_COMMANDS;
    return SLASH_COMMANDS.filter(
      (cmd) =>
        cmd.keywords.includes(q) || t(cmd.labelKey).toLowerCase().includes(q)
    );
  }, [slashQuery, t]);

  const detectTriggers = (text: string, caret: number) => {
    const before = text.slice(0, caret);

    const slashMatch = /(?:^|\n)\/([^\s/]*)$/.exec(before);
    if (slashMatch) {
      setSlashQuery(slashMatch[1]);
      setSlashStart(caret - slashMatch[1].length - 1);
      setActiveIndex(0);
    } else {
      setSlashQuery(null);
    }

    if (onPageLinkTrigger) {
      const linkMatch = /\[\[([^\[\]\n]*)$/.exec(before);
      if (linkMatch) {
        onPageLinkTrigger(linkMatch[1]);
      }
    }

    if (onIssueRefTrigger) {
      const issueMatch = /\b([A-Z][A-Z0-9_]{1,15}-[0-9]{1,8})$/.exec(before);
      if (issueMatch) {
        onIssueRefTrigger(issueMatch[1]);
      }
    }
  };

  const applyCommand = (cmd: SlashCommand) => {
    const el = textareaRef.current;
    const caret = el?.selectionStart ?? value.length;
    const before = value.slice(0, slashStart);
    const after = value.slice(caret);
    const next = `${before}${cmd.snippet}${after}`;
    onChange(next);
    setSlashQuery(null);
    window.requestAnimationFrame(() => {
      if (textareaRef.current) {
        const pos = before.length + cmd.snippet.length;
        textareaRef.current.focus();
        textareaRef.current.setSelectionRange(pos, pos);
      }
    });
  };

  const handleChange = (e: ChangeEvent<HTMLTextAreaElement>) => {
    const next = e.target.value;
    onChange(next);
    detectTriggers(next, e.target.selectionStart ?? next.length);
  };

  const handleKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (slashQuery === null || filteredCommands.length === 0) return;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setActiveIndex((i) => (i + 1) % filteredCommands.length);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActiveIndex((i) => (i - 1 + filteredCommands.length) % filteredCommands.length);
    } else if (e.key === "Enter" || e.key === "Tab") {
      e.preventDefault();
      applyCommand(filteredCommands[activeIndex]);
    } else if (e.key === "Escape") {
      e.preventDefault();
      setSlashQuery(null);
    }
  };

  const handleSelect = () => {
    const el = textareaRef.current;
    if (!el || readOnly) {
      setSelectionText("");
      return;
    }
    const sel = el.value.slice(el.selectionStart, el.selectionEnd).trim();
    setSelectionText(sel);
  };

  const jumpToLine = (line: number) => {
    const el = textareaRef.current;
    if (!el) return;
    const lines = value.split(/\r?\n/);
    let offset = 0;
    for (let i = 0; i < line && i < lines.length; i++) {
      offset += lines[i].length + 1;
    }
    el.focus();
    el.setSelectionRange(offset, offset);
  };

  return (
    <div className={cn("flex gap-4", className)}>
      <div className="relative flex-1 min-w-0">
        {selectionText && onCreateIssueFromSelection && (
          <div className="mb-2 flex items-center justify-end">
            <Button
              variant="secondary"
              size="xs"
              onClick={() => {
                onCreateIssueFromSelection(selectionText);
                setSelectionText("");
              }}
            >
              <PlusSquare className="h-3.5 w-3.5" />
              <span>{t("editor.createIssueFromSelection")}</span>
            </Button>
          </div>
        )}

        <textarea
          ref={textareaRef}
          value={value}
          readOnly={readOnly}
          onChange={handleChange}
          onKeyDown={handleKeyDown}
          onSelect={handleSelect}
          aria-label={ariaLabel}
          placeholder={placeholder ?? t("editor.placeholder")}
          rows={18}
          className={cn(
            "w-full rounded-xl border border-subtle bg-surface-1 p-4 font-mono text-13 leading-relaxed text-primary",
            "placeholder:text-placeholder outline-none focus:border-accent-strong focus:ring-2 focus:ring-accent-subtle",
            readOnly && "bg-layer-1"
          )}
        />

        {slashQuery !== null && filteredCommands.length > 0 && !readOnly && (
          <div
            role="listbox"
            aria-label={t("editor.slashTitle")}
            className="mt-1 max-h-64 w-64 overflow-y-auto rounded-lg border border-subtle bg-surface-1 p-1 shadow-overlay-200"
          >
            {filteredCommands.map((cmd, idx) => {
              const Icon = cmd.icon;
              return (
                <button
                  key={cmd.id}
                  type="button"
                  role="option"
                  aria-selected={idx === activeIndex}
                  onMouseDown={(e) => {
                    e.preventDefault();
                    applyCommand(cmd);
                  }}
                  className={cn(
                    "flex w-full items-center gap-2 rounded-md px-2.5 py-1.5 text-left text-12 transition-colors",
                    idx === activeIndex
                      ? "bg-accent-subtle text-accent-primary"
                      : "text-primary hover:bg-layer-transparent-hover"
                  )}
                >
                  <Icon className="h-3.5 w-3.5 shrink-0" />
                  <span className="truncate">{t(cmd.labelKey)}</span>
                </button>
              );
            })}
          </div>
        )}
      </div>

      {showToc && (
        <aside className="hidden w-48 shrink-0 lg:block">
          <div className="sticky top-4 rounded-xl border border-subtle bg-surface-1 p-3">
            <h4 className="mb-2 text-11 font-semibold uppercase tracking-wide text-tertiary">
              {t("editor.toc")}
            </h4>
            {toc.length === 0 ? (
              <p className="text-11 text-tertiary">{t("editor.tocEmpty")}</p>
            ) : (
              <ul className="flex flex-col gap-1">
                {toc.map((h) => (
                  <li key={`${h.line}-${h.text}`}>
                    <button
                      type="button"
                      onClick={() => jumpToLine(h.line)}
                      style={{ paddingLeft: `${Math.max(0, h.level - 1) * 10}px` }}
                      className="w-full truncate text-left text-12 text-secondary hover:text-primary"
                    >
                      {h.text}
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </aside>
      )}
    </div>
  );
}
