"use client";

import { BotIcon } from "lucide-react";
import Link from "next/link";
import { useEffect, useState } from "react";

import { Badge } from "@/components/ui/badge";
import { Item, ItemContent, ItemDescription, ItemTitle } from "@/components/ui/item";
import { cn } from "@/lib/utils";

// GET /projects/stats, one row per project the user is a member of.
export type ProjectStats = {
  id: string;
  name: string;
  key: string;
  updated_at: string;
  open_tasks: number;
  active_tasks: number;
  todo_tasks: number;
  done_tasks: number;
  blocked_tasks: number;
  not_actionable: number;
  awaiting_approval: number;
  overdue_tasks: number;
  agents_working: number;
  repos: number;
  last_activity_at: string;
};

const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

// What waits on a person, in the order a person should look at it.
export const ATTENTION = [
  { field: "awaiting_approval", label: (n: number) => `${n} awaiting approval` },
  { field: "not_actionable", label: (n: number) => `${n} needs info` },
  { field: "blocked_tasks", label: (n: number) => `${n} blocked` },
  { field: "overdue_tasks", label: (n: number) => `${n} overdue` },
] as const;

// "3 h ago", in the browser only: the server's clock and locale would
// render a different string and break hydration. The full time is the title.
const UNITS: [Intl.RelativeTimeFormatUnit, number][] = [
  ["year", 31536000],
  ["month", 2592000],
  ["week", 604800],
  ["day", 86400],
  ["hour", 3600],
  ["minute", 60],
];
function Ago({ iso }: { iso: string }) {
  const [text, setText] = useState({ rel: "", full: "" });
  useEffect(() => {
    const d = new Date(iso);
    const s = (d.getTime() - Date.now()) / 1000;
    const [unit, size] = UNITS.find(([, n]) => Math.abs(s) >= n) ?? ["second", 1];
    const rel = Math.abs(s) < 60 ? "just now" : new Intl.RelativeTimeFormat(undefined, { numeric: "auto" }).format(Math.round(s / size), unit);
    setText({ rel, full: d.toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" }) });
  }, [iso]);
  return (
    <time dateTime={iso} title={text.full} className="tabular-nums">
      {text.rel}
    </time>
  );
}

// To do / in progress / done as one bar, the row's only strong element.
// Shapes only: the counts are in the row's text.
function Progress({ p }: { p: ProjectStats }) {
  const total = p.todo_tasks + p.active_tasks + p.done_tasks;
  if (total === 0) return null;
  const seg = [
    { n: p.done_tasks, className: "bg-foreground" },
    { n: p.active_tasks, className: "bg-chart-2" },
    { n: p.todo_tasks, className: "bg-chart-1" },
  ];
  return (
    <div aria-hidden className="flex h-1.5 w-full gap-px overflow-hidden rounded-full bg-muted">
      {seg.map((s, i) => s.n > 0 && <span key={i} className={s.className} style={{ flexGrow: s.n }} />)}
    </div>
  );
}

export function ProjectRow({ p }: { p: ProjectStats }) {
  const flags = ATTENTION.filter((a) => p[a.field] > 0);
  const counts = `${p.todo_tasks} to do, ${p.active_tasks} in progress, ${p.done_tasks} done`;
  return (
    <div role="listitem">
      <Item variant="outline" render={<Link href={`/factory/projects/${p.id}`} />} className="items-start gap-x-6 gap-y-3">
        <ItemContent className="min-w-48 flex-1 basis-56">
          <ItemTitle className="line-clamp-none flex-wrap gap-x-2 break-words">
            {p.name}
            <span className="font-normal text-muted-foreground">{p.key}</span>
          </ItemTitle>
          <ItemDescription>
            Active <Ago iso={p.last_activity_at} />, {plural(p.repos, "repository", "repositories")}
          </ItemDescription>
        </ItemContent>
        <div className="flex min-w-48 flex-[2] basis-72 flex-col gap-2">
          <Progress p={p} />
          <p className="text-xs text-muted-foreground tabular-nums">{p.todo_tasks + p.active_tasks + p.done_tasks ? counts : "No tasks yet"}</p>
          {(p.agents_working > 0 || flags.length > 0) && (
            <div className="flex flex-wrap items-center gap-1.5">
              {p.agents_working > 0 && (
                <Badge variant="secondary">
                  <BotIcon data-icon="inline-start" />
                  {plural(p.agents_working, "agent")} working
                </Badge>
              )}
              {flags.map((a) => (
                <Badge key={a.field} variant="outline" className={cn(a.field === "overdue_tasks" && "border-destructive/40 text-destructive")}>
                  {a.label(p[a.field])}
                </Badge>
              ))}
            </div>
          )}
        </div>
      </Item>
    </div>
  );
}
