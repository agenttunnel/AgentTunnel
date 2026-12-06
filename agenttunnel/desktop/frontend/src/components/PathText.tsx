import { useContext, useMemo } from "react";
import { DocLinkContext } from "./Markdown";
import { splitMarkdownPaths } from "../lib/markdownDocs";

/**
 * PathText renders plain text with its markdown file references as links. Most
 * agent output is markdown and goes through Markdown, where bare paths and
 * `[x](x.md)` links are already clickable; this covers the surfaces that stay
 * literal — tool cards, raw log lines, review notes, task titles. Outside the
 * app's DocLinkContext (no reader mounted) it renders plain text unchanged.
 */
export function PathText({ text, className }: { text: string; className?: string }) {
  const open = useContext(DocLinkContext);
  const parts = useMemo(() => splitMarkdownPaths(text), [text]);
  if (!open || parts.every((p) => !p.path)) {
    return className ? <span className={className}>{text}</span> : <>{text}</>;
  }
  return (
    <span className={className}>
      {parts.map((part, i) =>
        part.path ? (
          <button
            key={i}
            type="button"
            className="md-file-link"
            title={`Open ${part.path} in the reader`}
            onClick={(e) => {
              e.stopPropagation();
              open(part.path as string);
            }}
          >
            {part.text}
          </button>
        ) : (
          <span key={i}>{part.text}</span>
        ),
      )}
    </span>
  );
}
