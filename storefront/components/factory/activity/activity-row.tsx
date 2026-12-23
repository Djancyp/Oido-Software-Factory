"use client";

import { Bot, GitBranch, GitPullRequest, Settings2, Sparkles, User } from "lucide-react";
import { useEffect, useRef, useState } from "react";

import { describe, quote, type ActivityEvent } from "@/components/factory/activity/model";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

const ACTOR_LABEL: Record<string, string> = { github: "GitHub", triage: "Triage", system: "Factory" };

// Who did it, at a glance: one icon and tint per kind of actor.
const ACTOR_ICON = {
  user: { icon: User, tint: "bg-sky-500/15 text-sky-600 dark:text-sky-400" },
  agent: { icon: Bot, tint: "bg-violet-500/15 text-violet-600 dark:text-violet-400" },
  github: { icon: GitBranch, tint: "bg-foreground/10 text-foreground" },
  triage: { icon: Sparkles, tint: "bg-amber-500/15 text-amber-600 dark:text-amber-400" },
  system: { icon: Settings2, tint: "bg-muted text-muted-foreground" },
} as const;

// Local time, formatted in the browser only: the server renders in its own
// time zone, so the first paint shows nothing rather than a wrong hour.
const SHORT: Intl.DateTimeFormatOptions = { dateStyle: "medium", timeStyle: "short" };
export const TIME: Intl.DateTimeFormatOptions = { timeStyle: "short" };
export function When({ iso, options = SHORT }: { iso: string; options?: Intl.DateTimeFormatOptions }) {
  const [text, setText] = useState("");
  useEffect(() => setText(new Date(iso).toLocaleString(undefined, options)), [iso, options]);
  return (
    <time dateTime={iso} title={iso}>
      {text}
    </time>
  );
}

// Agent notes run long: three lines, then "Show all" opens the rest.
export function Said({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const [long, setLong] = useState(false);
  const ref = useRef<HTMLParagraphElement>(null);
  // clamped text taller than its box: there is more to show
  useEffect(() => {
    const el = ref.current;
    if (el && !open) setLong(el.scrollHeight > el.clientHeight + 1);
  }, [text, open]);
  return (
    <div className="rounded-md bg-muted/50 px-3 py-2 text-muted-foreground">
      {/* agent-written text: shown as plain text, never as markup */}
      <p ref={ref} className={cn("whitespace-pre-wrap", !open && "line-clamp-3")}>{text}</p>
      {long && (
        <Button variant="link" size="xs" onClick={() => setOpen(!open)} aria-expanded={open} className="mt-0.5 h-auto px-0 text-foreground">
          {open ? "Show less" : "Show all"}
        </Button>
      )}
    </div>
  );
}

// One audit event: actor icon, linked description, time, quoted agent text and
// the PR link. Shared by the overview preview and the activity page; `time`
// lets a feed with day headings show the hour only.
export function ActivityRow({ e, projectId, time = SHORT }: { e: ActivityEvent; projectId: string; time?: Intl.DateTimeFormatOptions }) {
  const said = quote(e);
  const href = e.task_key && `/factory/projects/${projectId}/board?task=${encodeURIComponent(e.task_key)}`;
  const kind = ACTOR_ICON[e.actor_kind ?? "system"] ?? ACTOR_ICON.system;
  const Icon = kind.icon;
  const pr = e.detail?.pr_url && e.action === "agent.complete" ? e.detail.pr_url : "";
  return (
    <li className="relative flex gap-3 pb-4 text-sm last:pb-0 [&:not(:last-child)]:before:absolute [&:not(:last-child)]:before:top-8 [&:not(:last-child)]:before:bottom-1 [&:not(:last-child)]:before:left-3.5 [&:not(:last-child)]:before:w-px [&:not(:last-child)]:before:bg-border">
      <span aria-hidden className={cn("flex size-7 shrink-0 items-center justify-center rounded-full", kind.tint)}>
        <Icon className="size-3.5" />
      </span>
      <div className="flex min-w-0 flex-1 flex-col gap-1.5 pt-1">
        <div className="flex items-baseline justify-between gap-3">
          <p className="min-w-0">
            <span className="font-medium">{ACTOR_LABEL[e.actor_kind ?? ""] ?? e.actor_name}</span>{" "}
            {href ? (
              <a href={href} className="underline-offset-2 hover:underline">
                {describe(e)}
              </a>
            ) : (
              describe(e)
            )}
          </p>
          <span className="shrink-0 text-xs tabular-nums text-muted-foreground">
            <When iso={e.created_at} options={time} />
          </span>
        </div>
        {said && <Said text={said} />}
        {pr && (
          <Button variant="outline" size="xs" className="w-fit" render={<a href={pr} target="_blank" rel="noreferrer noopener" />} nativeButton={false}>
            <GitPullRequest aria-hidden />
            View pull request {pr.match(/\/pull\/(\d+)/)?.[1]?.replace(/^/, "#")}
          </Button>
        )}
      </div>
    </li>
  );
}
