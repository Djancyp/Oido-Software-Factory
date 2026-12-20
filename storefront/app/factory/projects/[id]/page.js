import { ArrowRightIcon, LockIcon } from "lucide-react";
import Link from "next/link";
import { notFound, redirect } from "next/navigation";

import { PRIORITY, isOverdue, toView } from "@/components/factory/board/model";
import { RepoMeta } from "@/components/factory/repo-stats";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { factory } from "@/lib/auth";

export const metadata = { title: "Project | Oido Software Factory" };

const fmtDate = (d) =>
  new Date(`${d}T00:00:00Z`).toLocaleDateString(undefined, { month: "short", day: "numeric", timeZone: "UTC" });

function Stat({ label, value, hint }) {
  return (
    <Card size="sm">
      <CardHeader>
        <CardDescription>{label}</CardDescription>
        <CardTitle className="text-3xl tabular-nums">{value}</CardTitle>
        {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
      </CardHeader>
    </Card>
  );
}

// Horizontal bar rows; width relative to the largest row.
function Bars({ rows, label }) {
  const max = Math.max(1, ...rows.map((r) => r.count));
  return (
    <ul aria-label={label} className="flex flex-col gap-2">
      {rows.map((r) => (
        <li key={r.key} className="grid grid-cols-[8rem_1fr_2.5rem] items-center gap-3 text-sm">
          <span className="inline-flex min-w-0 items-center gap-2">
            {r.color && <span className="size-2.5 shrink-0 rounded-full" style={{ background: r.color }} aria-hidden />}
            <span className={`truncate ${r.className ?? ""}`}>{r.label}</span>
          </span>
          <span className="h-2 overflow-hidden rounded-full bg-muted" aria-hidden>
            <span
              className="block h-full rounded-full bg-primary"
              style={{ width: `${(r.count / max) * 100}%`, ...(r.color && { background: r.color }) }}
            />
          </span>
          <span className="text-right tabular-nums text-muted-foreground">{r.count}</span>
        </li>
      ))}
    </ul>
  );
}

export default async function ProjectPage({ params }) {
  const { id } = await params;
  const base = `/projects/${encodeURIComponent(id)}`;
  const [proj, board] = await Promise.all([factory(base), factory(`${base}/board`)]);
  if (proj.status === 401 || board.status === 401) redirect("/");
  if (proj.status === 404) notFound();
  const { project, repos } = proj.data;
  const href = (p) => `/factory/projects/${project.id}${p}`;

  const header = (
    <div className="flex flex-wrap items-start justify-between gap-4">
      <h1 className="min-w-0 break-words text-3xl font-semibold tracking-tight">{project.name}</h1>
      <Button render={<Link href={href("/board")} />} nativeButton={false}>
        Open board
        <ArrowRightIcon data-icon="inline-end" />
      </Button>
    </div>
  );

  if (board.status !== 200) {
    return (
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-8">
        {header}
        <Empty className="border">
          <EmptyHeader>
            <EmptyTitle>Board stats aren&apos;t available</EmptyTitle>
            <EmptyDescription>
              {board.status === 409 ? "The board has more than 5,000 open tasks." : "Try again in a moment."}
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      </div>
    );
  }

  const { statuses, tasks, github, triage } = board.data;
  const category = Object.fromEntries(statuses.map((s) => [s.id, s.category]));
  const open = tasks.filter((t) => category[t.status_id] !== "done");
  const active = open.filter((t) => category[t.status_id] === "active");
  const done = tasks.length - open.length;
  const overdue = open.filter((t) => isOverdue(t));
  const today = new Date().toISOString().slice(0, 10);
  const upcoming = open
    .filter((t) => t.due_at)
    .sort((a, b) => (a.due_at < b.due_at ? -1 : a.due_at > b.due_at ? 1 : 0))
    .slice(0, 6);
  const synced = Object.keys(github ?? {}).length;
  const suggestions = Object.values(triage?.tasks ?? {}).reduce((n, c) => n + c, 0);

  const view = toView(board.data);
  const byStatus = view.statuses.map((s) => ({ key: s.id, label: s.name, color: s.color, count: view.columns[s.id].length }));
  const byPriority = Object.entries(PRIORITY).map(([p, { label, className }]) => ({
    key: p,
    label,
    className,
    count: open.filter((t) => t.priority === p).length,
  }));

  return (
    <div className="mx-auto flex w-full max-w-5xl flex-col gap-8">
      {header}

      <section aria-label="Summary" className="grid grid-cols-2 gap-4 md:grid-cols-4">
        <Stat label="Open tasks" value={open.length} />
        <Stat label="In progress" value={active.length} />
        <Stat label="Done" value={done} hint={tasks.length ? `${Math.round((done / tasks.length) * 100)}% of all tasks` : null} />
        <Stat label="Overdue" value={overdue.length} />
      </section>

      <div className="grid gap-4 md:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle>Tasks by column</CardTitle>
          </CardHeader>
          <CardContent>
            {byStatus.length ? <Bars rows={byStatus} label="Tasks by column" /> : <p className="text-muted-foreground">No columns yet.</p>}
          </CardContent>
        </Card>
        <Card>
          <CardHeader>
            <CardTitle>Open tasks by priority</CardTitle>
          </CardHeader>
          <CardContent>
            <Bars rows={byPriority} label="Open tasks by priority" />
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Due next</CardTitle>
          </CardHeader>
          <CardContent>
            {upcoming.length === 0 ? (
              <p className="text-muted-foreground">No open tasks have a due date.</p>
            ) : (
              <ul className="flex flex-col gap-2">
                {upcoming.map((t) => (
                  <li key={t.id} className="flex items-baseline gap-3">
                    <span className="font-mono text-xs text-muted-foreground">
                      {project.key}-{t.number}
                    </span>
                    <Link href={href(`/board?task=${project.key}-${t.number}`)} className="min-w-0 flex-1 truncate hover:underline">
                      {t.title}
                    </Link>
                    <span className={`shrink-0 text-xs ${t.due_at < today ? "text-destructive" : "text-muted-foreground"}`}>
                      {fmtDate(t.due_at)}
                    </span>
                  </li>
                ))}
              </ul>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Repositories</CardTitle>
            <CardDescription>
              {synced} task{synced === 1 ? "" : "s"} linked to GitHub issues
              {triage?.enabled && ` · ${suggestions} triage suggestion${suggestions === 1 ? "" : "s"} open`}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            {repos.length === 0 ? (
              <p className="text-muted-foreground">No repositories yet.</p>
            ) : (
              <ul className="flex flex-col gap-3">
                {repos.map((r) => (
                  <li key={r.repo_id} className="flex flex-col gap-1">
                    <a href={`https://github.com/${r.full_name}`} className="inline-flex items-center gap-1.5 font-medium hover:underline">
                      {r.full_name}
                      {r.private && <LockIcon className="size-3.5 text-muted-foreground" aria-label="Private" />}
                    </a>
                    <RepoMeta repo={r} />
                  </li>
                ))}
              </ul>
            )}
            <Link href={href("/settings")} className="text-sm text-muted-foreground hover:underline">
              Manage repositories in settings
            </Link>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
