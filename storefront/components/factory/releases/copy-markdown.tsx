import { CopyButton } from "@/components/factory/copy-button";

import { releaseMarkdown, type Release } from "./model";

export function CopyMarkdown({ release }: { release: Release }) {
  return <CopyButton text={releaseMarkdown(release)}>Copy as Markdown</CopyButton>;
}
