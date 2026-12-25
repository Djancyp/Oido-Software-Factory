import {
  BotIcon,
  CircleCheckIcon,
  CircleDashedIcon,
  CircleDotIcon,
  CircleXIcon,
  ClockIcon,
  FolderGit2Icon,
  FolderXIcon,
  GitBranchIcon,
  GitMergeIcon,
  GitPullRequestClosedIcon,
  GitPullRequestIcon,
  HourglassIcon,
  RefreshCwIcon,
  TimerOffIcon,
  TriangleAlertIcon,
  UnlinkIcon,
  type LucideIcon,
} from "lucide-react";
import Link from "next/link";
import { notFound, redirect } from "next/navigation";
import type { ReactNode } from "react";

import { When } from "@/components/factory/activity/activity-row";
import { LiveRefresh } from "@/components/factory/activity/live-refresh";
import type { PullRequest } from "@/components/factory/board/model";
import { CopyButton } from "@/components/factory/copy-button";
import { flagText } from "@/components/factory/flags";
import { MinuteRefresh } from "@/components/factory/work/minute-refresh";
import { MAX_FEEDBACK_ROUNDS, cleanupCommand, groupWork, type Work, type WorkFlag, type WorkOrphan, type WorkRow } from "@/components/factory/work/model";
import { Badge } from "@/components/ui/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from "@/components/ui/empty";
import { factory } from "@/lib/auth";
import { cn } from "@/lib/utils";

export const metadata = { title: "Work | Oido Software Factory" };

// min-h-6: 24px targets (WCAG 2.5.8)
const LINK = "inline-flex min-h-6 items-center text-primary underline-offset-4 hover:underline";

const ticketHref = (projectId: string, key: string) => `/factory/projects/${projectId}/board?task=${encodeURIComponent(key)}`;

export default async function WorkPage({ params }: PageProps<"/factory/projects/[id]/work">) {
  const { id } = await params;
  const res = await factory<Work>(`/projects/${encodeURIComponent(id)}/work`);
  if (res.status === 401) redirect("/");
  if (res.status === 404) notFound();
  const work = res.status === 200 ? res.data : null;
  const groups = work ? groupWork(work, Date.now()) : [];

  return (
    <div className="mx-auto flex w-full max-w-5xl flex-col gap-6">
      <LiveRefresh projectId={id} />
      <MinuteRefresh />
      <div className="flex flex-col gap-1">
        <h1 className="min-w-0 break-words text-3xl font-semibold tracking-tight">Work</h1>
        <p className="text-muted-foreground">Who is changing what, and where: the tickets in flight by repo and developer.</p>
      </div>
      {!work ? (
        <p className="text-destructive">Couldn&apos;t load the work in flight. Try again in a moment.</p>
      ) : groups.length === 0 ? (
        <Empty className="border">
          <EmptyHeader>
            <EmptyMedia variant="icon">
              <BotIcon />
            </EmptyMedia>
            <EmptyTitle>Nothing in flight</EmptyTitle>
            <EmptyDescription>
              Work appears here when an agent claims a ticket from the <Link href={`/factory/projects/${id}/board`}>board</Link>.
            </EmptyDescription>
          </EmptyHeader>
        </Empty>
      ) : (
        groups.map((g) => (
          <Card key={g.key}>
            <CardHeader>
              <CardTitle>
                <h2 className="break-words">{g.label}</h2>
              </CardTitle>
            </CardHeader>
            <CardContent className="flex flex-col gap-6">
              {g.developers.map((d) => (
                <section key={d.key} className="flex flex-col gap-1">
                  <h3 className="flex items-center gap-2 text-sm font-medium">
                    <BotIcon className="size-4 shrink-0 text-muted-foreground" aria-hidden />
                    <span className="min-w-0 break-words">{d.label}</span>
                  </h3>
                  <ul className="flex flex-col divide-y" aria-label={`${d.label}, tickets`}>
                    {d.rows.map((r) => (
                      <TicketRow key={r.item.task_id} projectId={id} row={r} />
                    ))}
                  </ul>
                </section>
              ))}
            </CardContent>
          </Card>
        ))
      )}
      {work && work.orphans.length > 0 && <Orphans projectId={id} orphans={work.orphans} />}
    </div>
  );
}

function TicketRow({ projectId, row: { item: it, pr, lease, flags } }: { projectId: string; row: WorkRow }) {
  return (
    <li className="flex flex-col gap-2 py-3 text-sm">
      <div className="flex flex-col items-start gap-x-3 gap-y-1 sm:flex-row sm:justify-between">
        <Link href={ticketHref(projectId, it.key)} className={cn(LINK, "min-w-0")}>
          <span className="min-w-0 break-words">
            <span className="font-mono">{it.key}</span> {it.title}
          </span>
        </Link>
        <Badge variant="secondary" className="max-w-full">
          <span className="sr-only">Status: </span>
          <span className="truncate">{it.status}</span>
        </Badge>
      </div>
      <div className="flex flex-col gap-x-4 gap-y-1 text-xs text-muted-foreground sm:flex-row sm:flex-wrap sm:items-center">
        {it.claim && (
          <Fact icon={BotIcon}>
            {it.claim.agent}, {it.claim.role === "refine" ? "refining" : "coding"}
          </Fact>
        )}
        {it.branch && (
          <Fact icon={GitBranchIcon}>
            <span className="sr-only">Branch </span>
            <span className="font-mono">{it.branch}</span>
          </Fact>
        )}
        {pr && <PRBadge pr={pr} />}
        {pr?.state === "open" && (
          <>
            <Check kind="Static" state={it.checks.static} />
            <Check kind="Dynamic" state={it.checks.dynamic} />
          </>
        )}
        {it.feedback_rounds > 0 && (
          <Fact icon={RefreshCwIcon}>
            feedback round {it.feedback_rounds}/{MAX_FEEDBACK_ROUNDS}
          </Fact>
        )}
        {lease && <Fact icon={ClockIcon}>{lease}</Fact>}
        {it.worktree && (
          <Fact icon={FolderGit2Icon}>
            <span className="sr-only">Worktree </span>
            <TreeState ahead={it.worktree.ahead} dirty={it.worktree.dirty} />
          </Fact>
        )}
      </div>
      {flags.length > 0 && (
        <ul className="flex flex-wrap gap-2" aria-label={`Flags of ${it.key}`}>
          {flags.map((f) => (
            <li key={f.kind === "overlap" ? `overlap ${f.key}` : f.kind === "stuck" ? `stuck ${f.flag}` : f.kind} className="max-w-full">
              <Flag flag={f} projectId={projectId} />
            </li>
          ))}
        </ul>
      )}
    </li>
  );
}

function Fact({ icon: Icon, className, children }: { icon: LucideIcon; className?: string; children: ReactNode }) {
  return (
    <span className={cn("inline-flex min-w-0 max-w-full items-center gap-1", className)}>
      <Icon className="size-3 shrink-0" aria-hidden />
      <span className="min-w-0 break-words">{children}</span>
    </span>
  );
}

const TreeState = ({ ahead, dirty }: { ahead: number; dirty: boolean }) => (
  <>
    ahead {ahead} · {dirty ? "dirty" : "clean"}
  </>
);

const PR_LOOK: Record<string, { icon: LucideIcon; tone: string }> = {
  open: { icon: GitPullRequestIcon, tone: "text-green-700 dark:text-green-400" },
  merged: { icon: GitMergeIcon, tone: "text-purple-700 dark:text-purple-400" },
};

function PRBadge({ pr }: { pr: PullRequest }) {
  const { icon: Icon, tone } = PR_LOOK[pr.state] ?? { icon: GitPullRequestClosedIcon, tone: "text-muted-foreground" };
  const body = (
    <>
      <Icon aria-hidden />
      PR #{pr.number} {pr.state}
    </>
  );
  const look = cn("h-6", tone);
  // the URL can come from an agent's hand-back: only web links are links
  return /^https?:\/\//.test(pr.url) ? (
    <Badge variant="outline" className={look} render={<a href={pr.url} target="_blank" rel="noreferrer noopener" />}>
      {body}
    </Badge>
  ) : (
    <Badge variant="outline" className={look}>
      {body}
    </Badge>
  );
}

const CHECK_LOOK: Record<string, { icon: LucideIcon; label: string; tone: string }> = {
  success: { icon: CircleCheckIcon, label: "passed", tone: "text-green-700 dark:text-green-400" },
  failure: { icon: CircleXIcon, label: "failed", tone: "text-destructive" },
  pending: { icon: CircleDotIcon, label: "running", tone: "text-amber-700 dark:text-amber-400" },
};

function Check({ kind, state }: { kind: string; state: string }) {
  const { icon, label, tone } = CHECK_LOOK[state] ?? { icon: CircleDashedIcon, label: "no checks", tone: "" };
  return (
    <Fact icon={icon} className={tone}>
      {kind}: {label}
    </Fact>
  );
}

const WARN = "border-amber-600/50 text-amber-700 dark:text-amber-400";

function FlagBadge({ icon: Icon, className = WARN, children }: { icon: LucideIcon; className?: string; children: ReactNode }) {
  return (
    <Badge variant="outline" className={cn("h-auto min-h-6 max-w-full shrink whitespace-normal", className)}>
      <Icon className="shrink-0" aria-hidden />
      <span className="min-w-0 break-words">{children}</span>
    </Badge>
  );
}

function Flag({ flag: f, projectId }: { flag: WorkFlag; projectId: string }) {
  switch (f.kind) {
    case "stale":
      return (
        <FlagBadge icon={TimerOffIcon} className="border-destructive/50 text-destructive">
          Lease stale
        </FlagBadge>
      );
    case "overlap":
      return (
        <FlagBadge icon={TriangleAlertIcon}>
          Overlap with{" "}
          <Link href={ticketHref(projectId, f.key)} className="inline-flex min-h-6 items-center underline underline-offset-4">
            {f.key}
          </Link>
          {f.paths.length > 0 && `: ${f.paths.slice(0, 3).join(", ")}${f.paths.length > 3 ? ` and ${f.paths.length - 3} more` : ""}`}
        </FlagBadge>
      );
    case "orphan":
      return <FlagBadge icon={FolderXIcon}>Orphaned worktree</FlagBadge>;
    case "no_pr":
      return <FlagBadge icon={UnlinkIcon}>Branch with no PR</FlagBadge>;
    case "stuck":
      return (
        <FlagBadge icon={HourglassIcon}>
          {flagText(f.flag).label}, since <When iso={f.since} />
        </FlagBadge>
      );
  }
}

// Leftovers on developers' machines and on GitHub. The factory never touches
// either: the most it offers is a command to copy.
function Orphans({ projectId, orphans }: { projectId: string; orphans: WorkOrphan[] }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle>
          <h2>Orphans</h2>
        </CardTitle>
        <CardDescription>
          Worktrees and branches no agent is working on. Check a worktree for work worth keeping, then run its command in that repo on the
          developer&apos;s machine. Git refuses while there are uncommitted changes, and the branch stays.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <ul className="flex flex-col divide-y" aria-label="Orphans">
          {orphans.map((o) => (
            <li key={`${o.kind} ${o.task_id} ${o.branch} ${o.path} ${o.user} ${o.agent}`} className="flex flex-col gap-2 py-3 text-sm">
              <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
                <Link href={ticketHref(projectId, o.key)} className={cn(LINK, "font-mono")}>
                  {o.key}
                </Link>
                <Flag flag={{ kind: o.kind === "worktree" ? "orphan" : "no_pr" }} projectId={projectId} />
              </div>
              <div className="flex flex-col gap-x-4 gap-y-1 text-xs text-muted-foreground sm:flex-row sm:flex-wrap sm:items-center">
                <Fact icon={BotIcon}>{[o.user, o.agent].filter(Boolean).join(" · ") || "unknown agent"}</Fact>
                {o.branch && (
                  <Fact icon={GitBranchIcon}>
                    <span className="sr-only">Branch </span>
                    <span className="font-mono">{o.branch}</span>
                  </Fact>
                )}
                {o.ahead !== null && (
                  <Fact icon={FolderGit2Icon}>
                    <TreeState ahead={o.ahead} dirty={Boolean(o.dirty)} />
                  </Fact>
                )}
                <Fact icon={ClockIcon}>
                  reported <When iso={o.reported_at} />
                </Fact>
              </div>
              {o.reason && <p className="break-words text-muted-foreground">{o.reason}</p>}
              {o.path && (
                <div className="flex flex-col items-start gap-2 sm:flex-row sm:items-center">
                  <code className="min-w-0 max-w-full rounded-md bg-muted px-2 py-1 font-mono text-xs break-all">{cleanupCommand(o.path)}</code>
                  <CopyButton text={cleanupCommand(o.path)}>
                    Copy command<span className="sr-only"> for {o.key}</span>
                  </CopyButton>
                </div>
              )}
            </li>
          ))}
        </ul>
      </CardContent>
    </Card>
  );
}
