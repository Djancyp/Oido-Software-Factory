"use client";

import { useSortable } from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { ArchiveIcon, ArchiveRestoreIcon, BanIcon, BotIcon, CalendarIcon, CheckIcon, GitMergeIcon, GitPullRequestIcon, ClockIcon, EllipsisIcon, FlagIcon, CircleDotIcon, HourglassIcon, ListChecksIcon, SparklesIcon, Trash2Icon, TriangleAlertIcon } from "lucide-react";

import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@/components/ui/alert-dialog";
import { Avatar, AvatarFallback, AvatarGroup, AvatarImage } from "@/components/ui/avatar";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { cn } from "cn";

import { useState, type ComponentProps } from "react";
import type { Member } from "@/lib/types";

import { flagText, type TaskFlag } from "../flags";
import { shouldOpenTaskCard } from "./task-card-events";
import { PRIORITY, holdText, isOverdue, releaseChips, subtaskProgress, type ChecklistCount, type Claim, type Deploy, type IssueLink, type PullRequest, type Ready, type ReleaseChip, type Status, type Tag, type Task } from "./model";

const CHIP_TONE: Record<ReleaseChip["kind"], string> = {
  pr_open: "border-green-600/40 text-green-700 dark:text-green-400",
  merged: "border-purple-600/40 text-purple-700 dark:text-purple-400",
  released: "border-transparent bg-muted text-muted-foreground",
  deployed: "border-sky-600/40 text-sky-700 dark:text-sky-400",
  deploy_failed: "border-destructive/50 text-destructive",
};

// Column header marks: the on_merge column and the deploy environment a column receives.
export function ColumnMarks({ status }: { status: Pick<Status, "on_merge" | "qa" | "deploy_env"> }) {
  if (!status.on_merge && !status.qa && !status.deploy_env) return null;
  return (
    <span className="inline-flex items-center gap-1">
      {status.on_merge && (
        <Badge variant="outline" className="font-normal text-purple-700 dark:text-purple-400" title="Merged PRs move their task here">
          <GitMergeIcon aria-hidden />
          on merge
        </Badge>
      )}
      {status.qa && (
        <Badge variant="outline" className="font-normal text-teal-700 dark:text-teal-400" title="Tasks that pass QA move here">
          <CheckIcon aria-hidden />
          QA
        </Badge>
      )}
      {status.deploy_env && (
        <Badge variant="outline" className="font-normal text-sky-700 dark:text-sky-400" title={`Successful deploys to ${status.deploy_env} move their tasks here`}>
          <span className="sr-only">deploys to </span>
          {status.deploy_env}
        </Badge>
      )}
    </span>
  );
}

// Release lifecycle chips (board.md ADR-B09/B10): PR open / merged / <env> ✓ / deploy failed.
export function ReleaseChips({ prs, deploys, done, className }: { prs?: PullRequest[]; deploys?: Deploy[]; done: boolean; className?: string }) {
  const chips = releaseChips(prs, deploys, done);
  if (!chips.length) return null;
  return (
    <ul className={cn("flex flex-wrap gap-1", className)} aria-label="Release">
      {chips.map((c) => (
        <li key={`${c.kind}:${c.label}`}>
          <Badge variant="outline" className={CHIP_TONE[c.kind]} title={c.title}>
            <span aria-hidden>{c.label}</span>
            <span className="sr-only">{c.title}</span>
          </Badge>
        </li>
      ))}
    </ul>
  );
}

// Why the ticket is stuck, from the factory's watchdog (agent-queue.md ADR-Q10).
export function FlagChips({ flags, className }: { flags?: TaskFlag[]; className?: string }) {
  if (!flags?.length) return null;
  return (
    <ul className={cn("flex flex-wrap gap-1", className)} aria-label="Needs attention">
      {flags.map((f) => {
        const { label, title } = flagText(f.kind);
        return (
          <li key={f.kind}>
            <Badge variant="outline" className="border-amber-600/50 text-amber-700 dark:text-amber-400" title={title}>
              <HourglassIcon aria-hidden />
              {label}
              <span className="sr-only">: {title}</span>
            </Badge>
          </li>
        );
      })}
    </ul>
  );
}

export const fmtDate =(d: string) =>
  new Date(`${d}T00:00:00Z`).toLocaleDateString(undefined, { month: "short", day: "numeric", timeZone: "UTC" });

export const fmtEstimate =(m: number) => (m >= 60 ? `${Math.floor(m / 60)}h${m % 60 ? ` ${m % 60}m` : ""}` : `${m}m`);

// owner/repo#12 with a warning when the last push to GitHub failed. Not a
// link on the card (the card itself is the click/drag target); the panel links.
export function IssueRef({ github }: { github: IssueLink }) {
  return (
    <span className={cn("inline-flex items-center gap-1", github.push_error && "text-destructive")}>
      {github.push_error ? <TriangleAlertIcon className="size-3" aria-hidden /> : <CircleDotIcon className="size-3" aria-hidden />}
      <span>
        <span className="sr-only">GitHub issue </span>
        {github.repo.split("/")[1]}#{github.number}
        {github.push_error && <span className="sr-only"> (not synced: {github.push_error})</span>}
      </span>
    </span>
  );
}

// Open PR first, else merged, else the latest closed one.
// CI state of a PR (pipeline.md section 5): failing checks send the task back to coding agents.
const CI: Record<string, { mark: string; label: string; tone: string }> = {
  success: { mark: "✓", label: "passed", tone: "text-green-600 dark:text-green-400" },
  failure: { mark: "✗", label: "failed", tone: "text-destructive" },
  pending: { mark: "…", label: "running", tone: "text-muted-foreground" },
  "": { mark: "–", label: "none", tone: "text-muted-foreground" },
};

// One mark per check category; "" = the repo's CI runs none of that kind.
function CheckMark({ letter, kind, state }: { letter: string; kind: string; state: string }) {
  const ci = CI[state] ?? CI.success;
  const label = state ? `${kind} checks ${ci.label}` : `no ${kind} checks`;
  return (
    <span className={ci.tone} title={label}>
      <span aria-hidden>
        {letter}
        {ci.mark}
      </span>
      <span className="sr-only">, {label}</span>
    </span>
  );
}

function PullRequestRef({ prs }: { prs: PullRequest[] }) {
  const pr = prs.find((p) => p.state === "open") ?? prs.find((p) => p.state === "merged") ?? prs[0];
  const Icon = pr.state === "merged" ? GitMergeIcon : GitPullRequestIcon;
  const tone = ({ open: "text-green-600 dark:text-green-400", merged: "text-purple-600 dark:text-purple-400" } as Record<string, string>)[pr.state];
  const ci = pr.state === "open" && pr.checks !== "" && CI[pr.checks];
  const changes = pr.state === "open" && pr.review_state === "changes_requested";
  return (
    <span className={cn("inline-flex items-center gap-1", tone)}>
      <Icon className="size-3" aria-hidden />
      <span>
        <span className="sr-only">Pull request, {pr.state}: </span>#{pr.number}
      </span>
      {ci && (
        <>
          <span className={ci.tone} title={`checks ${ci.label}`}>
            <span aria-hidden>{ci.mark}</span>
            <span className="sr-only">, checks {ci.label}</span>
          </span>
          <CheckMark letter="S" kind="static" state={pr.static_checks} />
          <CheckMark letter="D" kind="dynamic" state={pr.dynamic_checks} />
        </>
      )}
      {changes && <span className="font-medium text-orange-600 dark:text-orange-400">changes requested</span>}
      {pr.state === "open" && pr.auto_merge_blocker && (
        <span className="max-w-40 truncate text-muted-foreground" title={`auto-merge: ${pr.auto_merge_blocker}`}>
          auto-merge: {pr.auto_merge_blocker}
        </span>
      )}
    </span>
  );
}

export function TaskKey({ projectKey, number }: { projectKey: string; number: number | null | undefined }) {
  return <span className="font-mono text-xs text-muted-foreground">{number ? `${projectKey}-${number}` : "…"}</span>;
}

// Avatar stack of a task's assignees; ids of former members are skipped.
export function Assignees({ ids, members }: { ids: string[] | undefined; members: Record<string, Member> }) {
  const people = (ids ?? []).map((id) => members[id]).filter(Boolean);
  if (!people.length) return null;
  return (
    <AvatarGroup aria-label={`Assigned to ${people.map((m) => m.name).join(", ")}`}>
      {people.map((m) => (
        <Avatar key={m.id} size="sm" title={m.name}>
          {m.avatar_url && <AvatarImage src={m.avatar_url} alt="" />}
          <AvatarFallback>{m.name.slice(0, 1).toUpperCase()}</AvatarFallback>
        </Avatar>
      ))}
    </AvatarGroup>
  );
}

// Presentational card; SortableTaskCard adds drag behaviour, DragOverlay uses it bare.
export type CardProps = {
  github?: IssueLink;
  suggestions?: number;
  blocked: number;
  queue?: Ready;
  claim?: Claim;
  prs?: PullRequest[];
  deploys?: Deploy[];
  flags?: TaskFlag[];
  regressed?: boolean; // blamed by an open regression ticket (pipeline.md stage 5)
  checklist?: ChecklistCount;
  projectKey: string;
  tags: Record<string, Tag>; // id →
  members: Record<string, Member>; // user id →
  statuses: Status[];
  noRoom?: (statusId: string) => boolean; // a full column this task can't move to
  onMove: (statusId: string) => void;
  onArchive: () => void;
  onRestore: () => void; // archived cards
  onDelete: () => void; // archived cards, permanent
  onOpen: () => void;
  // multi-select for bulk actions
  selected?: boolean;
  selecting?: boolean; // something is selected: a plain click toggles instead of opening
  onSelect?: (e: { shiftKey: boolean }) => void;
};

type TaskCardProps = CardProps & { task: Task; overlay?: boolean } & Omit<ComponentProps<"div">, keyof CardProps>;

export function TaskCard({ task, github, suggestions, blocked, queue, claim, prs, deploys, flags, regressed, checklist, projectKey, tags, members, statuses, noRoom, onMove, onArchive, onRestore, onDelete, onOpen, selected, selecting, onSelect, overlay, className, ...props }: TaskCardProps) {
  const pending = task.id.startsWith("tmp-");
  const prio = PRIORITY[task.priority];
  const overdue = isOverdue(task);
  const taskTags = (task.tag_ids ?? []).map((id) => tags[id]).filter(Boolean);
  const subtasks = subtaskProgress(task);
  const [confirmDelete, setConfirmDelete] = useState(false);

  return (
    <div
      className={cn(
        "group/task flex flex-col gap-2 rounded-lg border bg-card p-3 text-sm text-card-foreground shadow-xs outline-none",
        "focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50",
        selected && "border-primary bg-primary/5 ring-1 ring-primary",
        overlay && "rotate-1 cursor-grabbing shadow-lg",
        pending && "opacity-60",
        className,
      )}
      {...props}
    >
      <div className="flex items-start gap-2">
        {onSelect && !overlay && !pending && (
          // keeps the checkbox's clicks and keys away from the card (open, drag)
          <span
            className="flex pt-0.5"
            onClick={(e) => e.stopPropagation()}
            onPointerDown={(e) => e.stopPropagation()}
            onKeyDown={(e) => e.stopPropagation()}
          >
            <Checkbox
              checked={Boolean(selected)}
              aria-label={`Select ${task.title}`}
              className={cn(
                !selecting && "opacity-0 group-hover/task:opacity-100 focus-visible:opacity-100 pointer-coarse:opacity-100",
              )}
              onClick={onSelect}
            />
          </span>
        )}
        <p className={cn("min-w-0 flex-1 break-words", task.completed_at && "text-muted-foreground line-through")}>
          {task.title}
        </p>
        {!overlay && !pending && (
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <Button
                  variant="ghost"
                  size="icon-xs"
                  className="-mt-0.5 -mr-1 opacity-0 group-hover/task:opacity-100 focus-visible:opacity-100 aria-expanded:opacity-100"
                />
              }
              aria-label={`Actions for ${task.title}`}
              data-task-card-actions=""
              onPointerDown={(e) => e.stopPropagation()} // don't start a drag
              onKeyDown={(e) => e.stopPropagation()}
            >
              <EllipsisIcon />
            </DropdownMenuTrigger>
            <DropdownMenuContent
              align="end"
              className="min-w-44"
              data-task-card-actions=""
              onPointerDown={(e) => e.stopPropagation()}
            >
              <DropdownMenuSub>
                <DropdownMenuSubTrigger>Move to</DropdownMenuSubTrigger>
                <DropdownMenuSubContent
                  data-task-card-actions=""
                  onPointerDown={(e) => e.stopPropagation()}
                >
                  <DropdownMenuGroup>
                    <DropdownMenuLabel>Status</DropdownMenuLabel>
                    {statuses.map((s) => (
                      <DropdownMenuItem key={s.id} disabled={s.id === task.status_id || noRoom?.(s.id)} onClick={() => onMove(s.id)}>
                        <span className="size-2 rounded-full" style={{ backgroundColor: s.color }} aria-hidden />
                        {s.name}
                        {noRoom?.(s.id) && " (full)"}
                      </DropdownMenuItem>
                    ))}
                  </DropdownMenuGroup>
                </DropdownMenuSubContent>
              </DropdownMenuSub>
              <DropdownMenuSeparator />
              {task.archived_at ? (
                <>
                  <DropdownMenuItem onClick={onRestore}>
                    <ArchiveRestoreIcon />
                    Restore
                  </DropdownMenuItem>
                  <DropdownMenuItem variant="destructive" onClick={() => setConfirmDelete(true)}>
                    <Trash2Icon />
                    Delete permanently
                  </DropdownMenuItem>
                </>
              ) : (
                <DropdownMenuItem onClick={onArchive}>
                  <ArchiveIcon />
                  Archive
                </DropdownMenuItem>
              )}
            </DropdownMenuContent>
          </DropdownMenu>
        )}
        {confirmDelete && (
          <AlertDialog open onOpenChange={setConfirmDelete}>
            {/* portalled, but React events still bubble to the card: keep clicks, drags and keys off it */}
            <AlertDialogContent
              data-task-card-actions=""
              onPointerDown={(e) => e.stopPropagation()}
              onKeyDown={(e) => e.stopPropagation()}
            >
              <AlertDialogHeader>
                <AlertDialogTitle>
                  Delete {projectKey}-{task.number} permanently?
                </AlertDialogTitle>
                <AlertDialogDescription>
                  This can&apos;t be undone.{github && " The GitHub issue stays open and is no longer synced."}
                </AlertDialogDescription>
              </AlertDialogHeader>
              <AlertDialogFooter>
                <AlertDialogCancel>Cancel</AlertDialogCancel>
                <AlertDialogAction variant="destructive" onClick={() => { setConfirmDelete(false); onDelete(); }}>
                  Delete
                </AlertDialogAction>
              </AlertDialogFooter>
            </AlertDialogContent>
          </AlertDialog>
        )}
      </div>

      {taskTags.length > 0 && (
        <ul className="flex flex-wrap gap-1" aria-label="Tags">
          {taskTags.map((t) => (
            <li key={t.id}>
              <Badge variant="outline">
                <span className="size-1.5 rounded-full" style={{ backgroundColor: t.color }} aria-hidden />
                {t.name}
              </Badge>
            </li>
          ))}
        </ul>
      )}

      <FlagChips flags={flags} />
      {regressed && (
        <Badge variant="outline" className="w-fit border-red-600/50 text-red-700 dark:text-red-400" title="Its merge turned main red or broke a deploy; a regression ticket is open. A person decides revert or fix.">
          Regressed
        </Badge>
      )}
      <ReleaseChips prs={prs} deploys={deploys} done={Boolean(task.completed_at)} />

      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
        <TaskKey projectKey={projectKey} number={task.number} />
        <Assignees ids={task.assignee_ids} members={members} />
        {subtasks.total > 0 && (
          <span className="inline-flex items-center gap-1" title={`${subtasks.done} of ${subtasks.total} subtasks done`}>
            <CheckIcon className="size-3" aria-hidden />
            <span>
              {subtasks.label}
              <span className="sr-only"> subtasks done</span>
            </span>
          </span>
        )}
        {github && <IssueRef github={github} />}
        {(suggestions ?? 0) > 0 && (
          <span className="inline-flex items-center gap-1 text-primary">
            <SparklesIcon className="size-3" aria-hidden />
            <span>
              {suggestions}
              <span className="sr-only"> triage suggestion{suggestions === 1 ? "" : "s"} to review</span>
            </span>
          </span>
        )}
        {prs && prs.length > 0 && <PullRequestRef prs={prs} />}
        {claim && (
          <span className="inline-flex items-center gap-1 font-medium text-primary">
            <BotIcon className="size-3" aria-hidden />
            <span>
              <span className="sr-only">Being worked on by agent </span>
              {claim.agent}
              {claim.user && <span className="font-normal text-muted-foreground"> · {claim.user}</span>}
            </span>
          </span>
        )}
        {claim?.note && (
          <span className="w-full truncate text-muted-foreground" title={claim.note}>
            <span className="sr-only">Agent progress: </span>
            {claim.note}
          </span>
        )}
        {queue && queue.rank > 0 && (
          <span className="inline-flex items-center gap-1 font-medium text-primary">
            <BotIcon className="size-3" aria-hidden />
            <span>
              <span className="sr-only">{queue.role === "refine" ? "Refine" : "Agent"} queue position </span>
              {queue.role === "refine" ? "Refine " : ""}#{queue.rank}
            </span>
          </span>
        )}
        {queue && !queue.rank && (
          <span className="inline-flex items-center gap-1" title={`Agents skip it: ${holdText(queue.reasons)}`}>
            <BotIcon className="size-3 opacity-50" aria-hidden />
            <span className="sr-only">Agents skip it: {holdText(queue.reasons)}</span>
            <span aria-hidden>Held</span>
          </span>
        )}
        {blocked > 0 && !task.completed_at && (
          <span className="inline-flex items-center gap-1 font-medium text-orange-600 dark:text-orange-400">
            <BanIcon className="size-3" aria-hidden />
            <span>
              Blocked<span className="sr-only"> by {blocked} open task{blocked === 1 ? "" : "s"}</span>
            </span>
          </span>
        )}
        {checklist && checklist.total > 0 && (
          <span className="inline-flex items-center gap-1 tabular-nums">
            <ListChecksIcon className="size-3" aria-hidden />
            <span>
              <span className="sr-only">Checklist items done: </span>
              {checklist.done}/{checklist.total}
            </span>
          </span>
        )}
        {prio && (
          <span className={cn("inline-flex items-center gap-1", prio.className)}>
            <FlagIcon className="size-3" aria-hidden />
            {prio.label}
          </span>
        )}
        {task.due_at && (
          <span className={cn("inline-flex items-center gap-1", overdue && "font-medium text-destructive")}>
            <CalendarIcon className="size-3" aria-hidden />
            <span>
              {overdue && <span className="sr-only">Overdue, </span>}
              Due {fmtDate(task.due_at)}
            </span>
          </span>
        )}
        {task.estimate_min && (
          <span className="inline-flex items-center gap-1">
            <ClockIcon className="size-3" aria-hidden />
            <span>
              <span className="sr-only">Estimate </span>
              {fmtEstimate(task.estimate_min)}
            </span>
          </span>
        )}
      </div>
    </div>
  );
}

// Card without drag (grouped board): click, Enter or Space opens it.
export function StaticTaskCard({ task, ...props }: CardProps & { task: Task }) {
  return (
    <li>
      <TaskCard
        task={task}
        role="button"
        tabIndex={0}
        className="cursor-pointer"
        onClick={(e) => {
          // the actions menu's clicks bubble here too, from its trigger and through its portal
          const target = e.target as Element;
          if (e.currentTarget.contains(target) && !target.closest("button")) props.onOpen();
        }}
        onKeyDown={(e) => {
          if ((e.key !== "Enter" && e.key !== " ") || e.target !== e.currentTarget) return;
          e.preventDefault();
          props.onOpen();
        }}
        aria-label={`${task.number ? `${props.projectKey}-${task.number}: ` : ""}${task.title}`}
        {...props}
      />
    </li>
  );
}

export function SortableTaskCard({ task, ...props }: CardProps & { task: Task }) {
  const pending = task.id.startsWith("tmp-");
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({
    id: task.id,
    data: { type: "task" },
    disabled: pending,
  });
  return (
    <li ref={setNodeRef} style={{ transform: CSS.Translate.toString(transform), transition }}>
      <TaskCard
        task={task}
        className={cn("cursor-grab touch-manipulation select-none", isDragging && "opacity-40")}
        {...attributes}
        {...listeners}
        // click (a drag needs 5px of movement first) or Enter opens; space picks up.
        // Ctrl/Cmd or Shift click selects; so does a plain click once selecting.
        onClick={(e) => {
          if (!shouldOpenTaskCard(e.target as Element)) return;
          if (!pending && props.onSelect && (props.selecting || e.shiftKey || e.ctrlKey || e.metaKey)) props.onSelect(e);
          else props.onOpen();
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter" && !e.defaultPrevented && e.target === e.currentTarget) {
            e.preventDefault();
            props.onOpen?.();
            return;
          }
          listeners?.onKeyDown?.(e);
        }}
        aria-roledescription="Draggable task"
        aria-label={`${task.number ? `${props.projectKey}-${task.number}: ` : ""}${task.title}`}
        {...props}
      />
    </li>
  );
}
