import { Children, useMemo, useState, type ReactNode } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { ImageLightbox } from "../../components/ui";

const MENTION_TOKEN_RE = /(^|[\s([{"'“‘])(@(?:all|[\p{L}\p{N}_.-]{1,64}))/gu;

function renderWithMentions(children: ReactNode): ReactNode {
  return Children.map(children, (child) => {
    if (typeof child !== "string" || !child.includes("@")) return child;
    const parts: ReactNode[] = [];
    let lastIndex = 0;
    let match: RegExpExecArray | null;
    MENTION_TOKEN_RE.lastIndex = 0;
    while ((match = MENTION_TOKEN_RE.exec(child)) !== null) {
      const prefix = match[1] ?? "";
      const token = match[2] ?? "";
      const tokenStart = match.index + prefix.length;
      if (tokenStart > lastIndex) {
        parts.push(child.slice(lastIndex, tokenStart));
      }
      parts.push(
        <span
          key={`${tokenStart}-${token}`}
          className="rounded bg-accent-subtle px-1 py-0.5 font-medium text-accent-primary"
        >
          {token}
        </span>
      );
      lastIndex = tokenStart + token.length;
    }
    if (lastIndex === 0) return child;
    if (lastIndex < child.length) parts.push(child.slice(lastIndex));
    return parts;
  });
}

function buildComponents(onPreviewImage: (src: string, alt: string) => void): Components {
  return {
    a: ({ node: _node, href, children, ...props }) => (
      <a {...props} href={href} target="_blank" rel="noopener noreferrer">
        {children}
      </a>
    ),
    img: ({ node: _node, src, alt, ...props }) => {
      if (!src) return null;
      return (
        <img
          {...props}
          src={src}
          alt={alt ?? ""}
          onClick={() => onPreviewImage(src, alt ?? "")}
          className="max-h-80 cursor-zoom-in rounded-md border border-subtle object-contain"
        />
      );
    },
    p: ({ node: _node, children, ...props }) => <p {...props}>{renderWithMentions(children)}</p>,
    li: ({ node: _node, children, ...props }) => <li {...props}>{renderWithMentions(children)}</li>,
    blockquote: ({ node: _node, children, ...props }) => (
      <blockquote {...props}>{renderWithMentions(children)}</blockquote>
    ),
    td: ({ node: _node, children, ...props }) => <td {...props}>{renderWithMentions(children)}</td>,
  };
}

/** Turns single newlines outside fenced code blocks into Markdown hard breaks. */
export function withHardBreaks(body: string): string {
  let inFence = false;
  return body
    .split("\n")
    .map((line, i, lines) => {
      if (/^\s*(```|~~~)/.test(line)) inFence = !inFence;
      const next = lines[i + 1];
      const isBoundary =
        inFence || /^\s*(```|~~~)/.test(line) || line.trim() === "" || next === undefined || next.trim() === "";
      return isBoundary ? line : `${line}  `;
    })
    .join("\n");
}

export function ChannelMarkdown({ body }: { body: string }) {
  const [lightboxImg, setLightboxImg] = useState<{ src: string; alt: string } | null>(null);
  const components = useMemo(
    () => buildComponents((src, alt) => setLightboxImg({ src, alt })),
    []
  );
  return (
    <div className="if-prose min-w-0 break-words text-13 [&>*:first-child]:mt-0 [&>*:last-child]:mb-0">
      <ReactMarkdown remarkPlugins={[remarkGfm]} components={components}>
        {withHardBreaks(body)}
      </ReactMarkdown>
      <ImageLightbox
        src={lightboxImg?.src ?? null}
        alt={lightboxImg?.alt}
        onClose={() => setLightboxImg(null)}
      />
    </div>
  );
}
