import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";

const COMPONENTS: Components = {
  a: ({ node: _node, href, children, ...props }) => (
    <a {...props} href={href} target="_blank" rel="noopener noreferrer">
      {children}
    </a>
  ),
};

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
  return (
    <div className="if-prose min-w-0 break-words text-13 [&>*:first-child]:mt-0 [&>*:last-child]:mb-0">
      <ReactMarkdown remarkPlugins={[remarkGfm]} components={COMPONENTS}>
        {withHardBreaks(body)}
      </ReactMarkdown>
    </div>
  );
}
