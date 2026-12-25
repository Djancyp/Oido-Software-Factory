"use client";

import { CheckIcon, CopyIcon } from "lucide-react";
import { useState } from "react";

import { Button } from "@/components/ui/button";

import { releaseMarkdown, type Release } from "./model";

export function CopyMarkdown({ release }: { release: Release }) {
  const [state, setState] = useState<"idle" | "copied" | "failed">("idle");
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(releaseMarkdown(release));
      setState("copied");
    } catch {
      setState("failed"); // no permission, or not a secure context
    }
  };
  return (
    <Button variant="outline" size="sm" onClick={copy}>
      {state === "copied" ? <CheckIcon data-icon="inline-start" /> : <CopyIcon data-icon="inline-start" />}
      <span aria-live="polite">{state === "copied" ? "Copied" : state === "failed" ? "Couldn't copy" : "Copy as Markdown"}</span>
    </Button>
  );
}
