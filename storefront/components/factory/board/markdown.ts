// Markdown from people, agents and GitHub → React elements, for task
// descriptions and comments. Raw HTML stays off (board.md): no rehype-raw, and
// nothing here uses innerHTML. .ts, not .tsx, so node --test can run it.

import { createElement, type ReactNode } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";

// Only web and mail links, and footnote anchors: no javascript:, data: or app paths.
const safeURL = (url: unknown) => (typeof url === "string" && /^(https?:\/\/|mailto:|#)/i.test(url) ? url : undefined);

const link = (href: string | undefined, children: ReactNode) =>
  createElement("a", href?.startsWith("#") ? { href } : { href, target: "_blank", rel: "noreferrer noopener nofollow" }, children);

const components: Components = {
  a: ({ href, children }) => link(safeURL(href), children),
  // An image is shown as a link: loading it would tell its server who read the text.
  img: ({ src, alt }) => link(safeURL(src), alt || "image"),
};

export function markdown(source: string): ReactNode {
  return createElement(ReactMarkdown, { remarkPlugins: [remarkGfm], components }, source);
}
