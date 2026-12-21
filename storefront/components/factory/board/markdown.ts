// Markdown from people, agents and GitHub → React elements, with raw HTML
// disabled (board.md): remark-rehype drops HTML nodes unless told otherwise,
// and nothing here uses innerHTML. .ts, not .tsx, so node --test can run it.

import { toJsxRuntime } from "hast-util-to-jsx-runtime";
import { createElement, type ReactNode } from "react";
import { Fragment, jsx, jsxs } from "react/jsx-runtime";
import remarkGfm from "remark-gfm";
import remarkParse from "remark-parse";
import remarkRehype from "remark-rehype";
import { unified } from "unified";

const processor = unified().use(remarkParse).use(remarkGfm).use(remarkRehype);

// Only web and mail links, and footnote anchors: no javascript:, data: or app paths.
const safeURL = (url: unknown) => (typeof url === "string" && /^(https?:\/\/|mailto:|#)/i.test(url) ? url : undefined);

const link = (href: string | undefined, children: ReactNode) =>
  createElement("a", href?.startsWith("#") ? { href } : { href, target: "_blank", rel: "noreferrer noopener nofollow" }, children);

const components = {
  a: ({ href, children }: { href?: string; children?: ReactNode }) => link(safeURL(href), children),
  // An image is shown as a link: loading it would tell its server who read the comment.
  img: ({ src, alt }: { src?: unknown; alt?: string }) => link(safeURL(src), alt || "image"),
};

export function markdown(source: string): ReactNode {
  try {
    return toJsxRuntime(processor.runSync(processor.parse(source)), { Fragment, jsx, jsxs, components });
  } catch {
    return source; // e.g. nesting deep enough to overflow the stack: show the text
  }
}
