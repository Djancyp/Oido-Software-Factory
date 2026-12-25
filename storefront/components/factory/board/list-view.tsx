"use client";

import { BanIcon, FlagIcon } from "lucide-react";

import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { cn } from "cn";

import { PRIORITY, isOverdue, type Deploy, type DepInfo, type PullRequest, type StatusGroup, type Tag, type Task } from "./model";
import type { TaskFlag } from "../flags";
import { ColumnMarks, FlagChips, ReleaseChips, TaskKey, fmtDate, fmtEstimate } from "./task-card";

const COLUMNS = ["Key", "Title", "Release", "Priority", "Tags", "Start", "Due", "Estimate"];

// Read-only table of the board, one <tbody> per status. Changes happen in the task sheet.
export function ListView({
  groups,
  filtering,
  label,
  projectKey,
  tags,
  deps,
  prs,
  deploys,
  flags,
  onOpen,
}: {
  groups:StatusGroup[];
  filtering: boolean;
  label: string;
  projectKey: string;
  tags: Record<string, Tag>; // id →
  deps: Record<string, DepInfo>; // task id →
  prs?: Record<string, PullRequest[]>; // task id →
  deploys?: Record<string, Deploy[]>; // task id →
  flags?: Record<string, TaskFlag[]>; // task id →
  onOpen: (task: Task) => void;
}) {
  return (
    <div className="min-h-0 flex-1 overflow-y-auto rounded-xl border">
      <Table aria-label={label}>
        <TableHeader>
          <TableRow>
            {COLUMNS.map((c) => (
              <TableHead key={c} scope="col">
                {c}
              </TableHead>
            ))}
          </TableRow>
        </TableHeader>
        {groups.map(({ status, tasks, total }) => (
          <TableBody key={status.id} className="border-b last:border-b-0">
            <TableRow className="bg-muted/50">
              <TableHead scope="rowgroup" colSpan={COLUMNS.length}>
                <span className="inline-flex items-center gap-2">
                  <span className="size-2.5 shrink-0 rounded-full" style={{ backgroundColor: status.color }} aria-hidden />
                  {status.name}
                  <ColumnMarks status={status} />
                  <span className="text-xs font-normal text-muted-foreground tabular-nums">
                    {filtering ? `${tasks.length} of ${total}` : total}
                    <span className="sr-only"> {total === 1 ? "task" : "tasks"}</span>
                  </span>
                </span>
              </TableHead>
            </TableRow>
            {tasks.map((t) => (
              <TaskRow
                key={t.id}
                task={t}
                projectKey={projectKey}
                tags={tags}
                blocked={deps[t.id]?.open ?? 0}
                prs={prs?.[t.id]}
                deploys={deploys?.[t.id]}
                flags={flags?.[t.id]}
                onOpen={() => onOpen(t)}
              />
            ))}
          </TableBody>
        ))}
      </Table>
    </div>
  );
}

function TaskRow({
  task,
  projectKey,
  tags,
  blocked,
  prs,
  deploys,
  flags,
  onOpen,
}: {
  task:Task;
  projectKey: string;
  tags: Record<string, Tag>;
  blocked: number;
  prs?: PullRequest[];
  deploys?: Deploy[];
  flags?: TaskFlag[];
  onOpen: () => void;
}) {
  const prio = PRIORITY[task.priority];
  const overdue = isOverdue(task);
  const taskTags = (task.tag_ids ?? []).map((id) => tags[id]).filter(Boolean);
  return (
    // The row is a larger click target; the title button (its click bubbles here) is the keyboard path.
    <TableRow className="cursor-pointer" onClick={onOpen}>
      <TableCell>
        <TaskKey projectKey={projectKey} number={task.number} />
      </TableCell>
      <TableCell className="min-w-56 whitespace-normal">
        <Button
          variant="link"
          className={cn(
            "h-auto min-h-6 shrink justify-start px-1 py-0 text-left font-normal break-words whitespace-normal text-foreground",
            task.completed_at && "text-muted-foreground line-through",
          )}
        >
          {task.title}
        </Button>
        {blocked > 0 && !task.completed_at && (
          <span className="ml-2 inline-flex items-center gap-1 text-xs font-medium text-orange-600 dark:text-orange-400">
            <BanIcon className="size-3" aria-hidden />
            <span>
              Blocked<span className="sr-only"> by {blocked} open task{blocked === 1 ? "" : "s"}</span>
            </span>
          </span>
        )}
        <FlagChips flags={flags} className="px-1 pt-1" />
      </TableCell>
      <TableCell className="whitespace-normal">
        <ReleaseChips prs={prs} deploys={deploys} done={Boolean(task.completed_at)} />
      </TableCell>
      <TableCell>
        {prio && (
          <span className={cn("inline-flex items-center gap-1", prio.className)}>
            <FlagIcon className="size-3" aria-hidden />
            {prio.label}
          </span>
        )}
      </TableCell>
      <TableCell className="whitespace-normal">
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
      </TableCell>
      <TableCell className="text-muted-foreground">{task.start_at && fmtDate(task.start_at)}</TableCell>
      <TableCell className={overdue ? "font-medium text-destructive" : "text-muted-foreground"}>
        {overdue && <span className="sr-only">Overdue, </span>}
        {task.due_at && fmtDate(task.due_at)}
      </TableCell>
      <TableCell className="text-muted-foreground tabular-nums">{task.estimate_min ? fmtEstimate(task.estimate_min) : null}</TableCell>
    </TableRow>
  );
}
