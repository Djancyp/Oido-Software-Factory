"use client";

import {
  ArchiveIcon,
  ArchiveRestoreIcon,
  CheckIcon,
  CircleDotIcon,
  ExternalLinkIcon,
  GitPullRequestIcon,
  EyeIcon,
  EyeOffIcon,
  PencilIcon,
  PlusIcon,
  SparklesIcon,
  Trash2Icon,
  Undo2Icon,
  TriangleAlertIcon,
  XIcon,
} from "lucide-react";
import Link from "next/link";
import { useRef, useState, useTransition } from "react";

import {
  answerSuggestion,
  approveTask,
  createIssue,
  createTagOnTask,
  createTask,
  deleteTask,
  setBlocker,
  setTaskAssignee,
  setTaskTag,
  setTaskWatcher,
  triageTask,
  undoTriage,
  updateTask,
} from "@/app/factory/projects/[id]/board/actions";
import { Said, When } from "@/components/factory/activity/activity-row";
import { sumUsage, usageLine, usageTotal } from "@/components/factory/activity/model";
import { TaskAttachments } from "@/components/factory/files/task-attachments";
import { shortSha } from "@/components/factory/releases/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Field, FieldDescription, FieldError, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { Sheet, SheetContent, SheetDescription, SheetFooter, SheetHeader, SheetTitle } from "@/components/ui/sheet";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "cn";

import type { ReactNode } from "react";

import type { Result } from "@/app/factory/projects/[id]/board/actions";
import type { Member } from "@/lib/types";

import { Comments } from "./comments";
import { markdown } from "./markdown";
import {
  PRIORITY,
  holdText,
  releaseStep,
  subtaskProgress,
  unpredicted,
  type AgentEvent,
  type CloseOn,
  type DepInfo,
  type DepRef,
  type IssueLink,
  type OpenTask,
  type PullRequest,
  type Ready,
  type Status,
  type Subtask,
  type SyncedRepo,
  type Tag,
  type Task,
  type TaskDetail,
  type TaskTriage,
  type TriageAction,
} from "./model";
import { Acceptance, QAGate } from "./qa-gate";
import { TaskChecklist } from "./task-checklist";

type SheetProps = {
  projectId: string;
  projectKey: string;
  closeOn: CloseOn;
  statuses: Status[];
  tags: Tag[];
  members: Member[];
  me: string; // current user id, for the watch toggle
  syncedRepos: SyncedRepo[];
  triageEnabled: boolean;
  deps?: DepInfo;
  queue?: Ready;
  prs?: PullRequest[];
  allTasks: Task[];
  taskHref: (number: number) => string;
  noRoom: (statusId: string) => boolean; // a full column this task can't move to
  onMove:(statusId: string) => void;
  onClose: () => void;
};

export const TAG_COLORS = ["#ef4444", "#f97316", "#eab308", "#22c55e", "#14b8a6", "#3b82f6", "#8b5cf6", "#ec4899", "#87909e"];

const RELEASE_DATE: Intl.DateTimeFormatOptions = { dateStyle: "medium" };

// Detail panel for ?task=KEY. Each field saves on its own (blur / change), so
// there is no Save button; the server answer replaces the shown values via
// refresh(). Inputs are uncontrolled, so a save never overwrites typing in another field.
export function TaskSheet({ open, task, projectId, projectKey, closeOn, statuses, tags, members, me, syncedRepos, triageEnabled, deps, queue, prs, allTasks, taskHref, noRoom, onMove, onClose }: SheetProps & { open: boolean; task: OpenTask }) {
  // focus the panel, not the title: opening a task is for reading first
  const panel = useRef<HTMLDivElement>(null);
  return (
    <Sheet open={open} onOpenChange={(o) => !o && onClose()}>
      <SheetContent ref={panel} initialFocus={panel} side="right" className="w-full gap-0 overflow-y-auto outline-none data-[side=right]:sm:max-w-xl">
        {task && "notFound" in task ? (
          <SheetHeader>
            <SheetTitle>Task not found</SheetTitle>
            <SheetDescription>{task.notFound} doesn&apos;t exist in this project, or it was deleted.</SheetDescription>
          </SheetHeader>
        ) : (
          task && (
            <TaskForm
              key={task.id} // not updated_at: a remount would drop text typed while another field saves
              task={task}
              projectId={projectId}
              projectKey={projectKey}
              closeOn={closeOn}
              statuses={statuses}
              tags={tags}
              members={members}
              me={me}
              syncedRepos={syncedRepos}
              triageEnabled={triageEnabled}
              deps={deps}
              queue={queue}
              prs={prs}
              allTasks={allTasks}
              taskHref={taskHref}
              noRoom={noRoom}
              onMove={onMove}
              onClose={onClose}
            />
          )
        )}
      </SheetContent>
    </Sheet>
  );
}

function TaskForm({ task, projectId, projectKey, closeOn, statuses, tags, members, me, syncedRepos, triageEnabled, deps, queue, prs, allTasks, taskHref, noRoom, onMove, onClose }: SheetProps & { task: TaskDetail }) {
  const [pending, startTransition] = useTransition();
  const [error, setError] = useState<string | null>(null);
  const run = (fn: () => Promise<Result | undefined>) =>
    startTransition(async () => {
      setError(null);
      const res = await fn();
      if (res?.error) setError(res.error);
    });
  const save = (field: keyof TaskDetail, value: string | number | boolean | null) => {
    if ((task[field] ?? null) === value) return;
    run(() => updateTask(projectId, task.id, { [field]: value }));
  };

  const key = `${projectKey}-${task.number}`;
  const tagIds = new Set(task.tag_ids);
  const assigned = new Set(task.assignee_ids ?? []);
  const watching = (task.watcher_ids ?? []).includes(me);
  const archived = Boolean(task.archived_at);
  const gh = task.github;
  const subtasks = task.subtasks ?? [];
  const progress = subtaskProgress({
    subtask_total: task.subtask_total ?? subtasks.length,
    subtask_done: task.subtask_done ?? subtasks.filter((s) => s.completed_at).length,
  });
  const statusName = (sid: string) => statuses.find((s) => s.id === sid)?.name ?? "…";

  return (
    <>
      <SheetHeader className="border-b pr-12">
        <SheetDescription className="font-mono">
          {key}
          {archived && " · archived"}
          {pending && " · saving…"}
        </SheetDescription>
        <SheetTitle className="sr-only">{task.title}</SheetTitle>
        <Input
          aria-label="Title"
          defaultValue={task.title}
          maxLength={gh ? 256 : 500}
          required
          className="h-auto border-transparent px-1 text-lg font-semibold shadow-none hover:border-input"
          onBlur={(e) => {
            const v = e.currentTarget.value.trim();
            if (v) save("title", v);
            else e.currentTarget.value = task.title;
          }}
          onKeyDown={(e) => e.key === "Enter" && e.currentTarget.blur()}
        />
      </SheetHeader>

      <FieldGroup className="gap-5 p-4">
        {error && <FieldError role="alert">{error}</FieldError>}

        <div className="grid grid-cols-6 gap-4">
          <Field className="col-span-3">
            <FieldLabel htmlFor="task-status">Status</FieldLabel>
            <NativeSelect
              id="task-status"
              className="w-full"
              value={task.status_id}
              onChange={(e) => onMove(e.currentTarget.value)} // board puts it on top of that column
            >
              {statuses.map((s) => (
                <NativeSelectOption key={s.id} value={s.id} disabled={noRoom(s.id)}>
                  {noRoom(s.id) ? `${s.name} (full)` : s.name}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </Field>
          <Field className="col-span-3">
            <FieldLabel htmlFor="task-priority">Priority</FieldLabel>
            <NativeSelect
              id="task-priority"
              className="w-full"
              value={task.priority}
              onChange={(e) => save("priority", e.currentTarget.value)}
            >
              {Object.entries(PRIORITY).map(([v, p]) => (
                <NativeSelectOption key={v} value={v}>
                  {p.label}
                </NativeSelectOption>
              ))}
              <NativeSelectOption value="none">No priority</NativeSelectOption>
            </NativeSelect>
          </Field>
          <Field className="col-span-2">
            <FieldLabel htmlFor="task-start">Start date</FieldLabel>
            <Input
              id="task-start"
              type="date"
              defaultValue={task.start_at ?? ""}
              max={task.due_at ?? undefined}
              onBlur={(e) => save("start_at", e.currentTarget.value || null)}
            />
          </Field>
          <Field className="col-span-2">
            <FieldLabel htmlFor="task-due">Due date</FieldLabel>
            <Input
              id="task-due"
              type="date"
              defaultValue={task.due_at ?? ""}
              min={task.start_at ?? undefined}
              onBlur={(e) => save("due_at", e.currentTarget.value || null)}
            />
          </Field>
          <Field className="col-span-2">
            <FieldLabel htmlFor="task-estimate">Estimate (min)</FieldLabel>
            <Input
              id="task-estimate"
              type="number"
              inputMode="numeric"
              min={1}
              step={5}
              defaultValue={task.estimate_min ?? ""}
              onBlur={(e) => {
                const n = parseInt(e.currentTarget.value, 10);
                save("estimate_min", n > 0 ? n : null);
              }}
            />
          </Field>
        </div>

        {task.release && (
          <p className="text-sm">
            <Link href={`/factory/projects/${projectId}/releases#${task.release.id}`} className="text-primary underline-offset-4 hover:underline">
              Released in <When iso={task.release.deployed_at} options={RELEASE_DATE} /> (<span className="font-mono">{shortSha(task.release.sha)}</span>)
            </Link>
          </p>
        )}

        <Field>
          <FieldLabel id="task-tags-label">Tags</FieldLabel>
          <div className="flex flex-wrap items-center gap-1.5" aria-labelledby="task-tags-label" role="group">
            {tags
              .filter((t) => tagIds.has(t.id))
              .map((t) => (
                <Badge key={t.id} variant="outline" className="h-6 pr-0.5">
                  <span className="size-1.5 rounded-full" style={{ backgroundColor: t.color }} aria-hidden />
                  {t.name}
                  <Button
                    variant="ghost"
                    size="icon-xs"
                    className="size-4"
                    aria-label={`Remove tag ${t.name}`}
                    onClick={() => run(() => setTaskTag(projectId, task.id, t.id, false))}
                  >
                    <XIcon />
                  </Button>
                </Badge>
              ))}
            <TagPicker
              tags={tags}
              selected={tagIds}
              onToggle={(t, on) => run(() => setTaskTag(projectId, task.id, t.id, on))}
              onCreate={(name, color) => run(() => createTagOnTask(projectId, task.id, name, color))}
            />
          </div>
        </Field>

        <Field>
          <FieldLabel id="task-assignees-label">Assignees</FieldLabel>
          <div className="flex flex-wrap items-center gap-1.5" aria-labelledby="task-assignees-label" role="group">
            {members
              .filter((m) => assigned.has(m.id))
              .map((m) => (
                <Badge key={m.id} variant="outline" className="h-6 pr-0.5">
                  {m.name}
                  <Button
                    variant="ghost"
                    size="icon-xs"
                    className="size-4"
                    aria-label={`Unassign ${m.name}`}
                    onClick={() => run(() => setTaskAssignee(projectId, task.id, m.id, false))}
                  >
                    <XIcon />
                  </Button>
                </Badge>
              ))}
            <DropdownMenu>
              <DropdownMenuTrigger render={<Button variant="outline" size="xs" />}>
                <PlusIcon data-icon="inline-start" />
                Assign
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" className="w-56">
                <DropdownMenuGroup>
                  <DropdownMenuLabel>Project members</DropdownMenuLabel>
                  {members.map((m) => (
                    <DropdownMenuCheckboxItem
                      key={m.id}
                      checked={assigned.has(m.id)}
                      onCheckedChange={(on) => run(() => setTaskAssignee(projectId, task.id, m.id, on))}
                      closeOnClick={false}
                    >
                      {m.name}
                      {m.id === me && <span className="text-muted-foreground">(you)</span>}
                    </DropdownMenuCheckboxItem>
                  ))}
                </DropdownMenuGroup>
              </DropdownMenuContent>
            </DropdownMenu>
            {me && (
              <Button
                variant={watching ? "secondary" : "outline"}
                size="xs"
                className="ml-auto"
                aria-pressed={watching}
                onClick={() => run(() => setTaskWatcher(projectId, task.id, me, !watching))}
              >
                {watching ? <EyeIcon data-icon="inline-start" /> : <EyeOffIcon data-icon="inline-start" />}
                {watching ? "Watching" : "Watch"}
                {(task.watcher_ids?.length ?? 0) > 0 && <span className="text-muted-foreground">· {task.watcher_ids!.length}</span>}
              </Button>
            )}
          </div>
        </Field>

        <DescriptionField description={task.description} maxLength={gh ? 65536 : 100000} onSave={(v) => save("description", v)} />

        <SubtasksSection
          task={task}
          projectKey={projectKey}
          subtasks={subtasks}
          progress={progress}
          statusName={statusName}
          taskHref={taskHref}
          disabled={pending}
          onAdd={(title) => run(() => createTask(projectId, task.status_id, title, task.id))}
          onClearParent={() => run(() => updateTask(projectId, task.id, { parent_id: null }))}
        />

        <Acceptance projectId={projectId} taskId={task.id} items={task.acceptance ?? []} disabled={pending} run={run} />
        <QAGate
          projectId={projectId}
          taskId={task.id}
          step={archived ? null : releaseStep(statuses, task.status_id, closeOn)}
          unticked={(task.acceptance ?? []).filter((a) => !a.done).length}
          owner={members.some((m) => m.id === me && m.owner)}
          statusName={statusName}
          disabled={pending}
          run={run}
        />

        <TaskChecklist projectId={projectId} taskId={task.id} items={task.checklist ?? []} disabled={pending} run={run} />

        {task.attachments && (
          <TaskAttachments
            projectId={projectId}
            taskId={task.id}
            taskKey={key}
            attachments={task.attachments}
            disabled={pending}
            run={run}
          />
        )}

        <Section title="Agents">
          <Field>
            <FieldLabel htmlFor="task-actionable">Ready for an agent</FieldLabel>
            <NativeSelect
              id="task-actionable"
              className="w-full"
              value={task.actionable == null ? "" : String(task.actionable)}
              onChange={(e) => save("actionable", e.currentTarget.value === "" ? null : e.currentTarget.value === "true")}
              aria-describedby="task-actionable-desc"
            >
              <NativeSelectOption value="">Not judged yet</NativeSelectOption>
              <NativeSelectOption value="true">Actionable: clear scope and done criteria</NativeSelectOption>
              <NativeSelectOption value="false">Not actionable: needs more detail</NativeSelectOption>
            </NativeSelect>
            <FieldDescription id="task-actionable-desc">
              {!queue
                ? "Agents only take tasks from a column marked for agents."
                : queue.rank
                  ? `${queue.role === "refine" ? "Refine" : "Agent"} queue position #${queue.rank}.`
                  : `Agents skip it: ${holdText(queue.reasons)}.`}
            </FieldDescription>
          </Field>

          {task.blast_radius && (
            <Field>
              <FieldLabel id="task-refined-label">Refinement</FieldLabel>
              <p className="text-sm" aria-labelledby="task-refined-label">
                Blast radius: <span className="font-medium">{task.blast_radius}</span>
                {task.refined_at && (
                  <span className="text-muted-foreground">
                    {" "}
                    · refined {new Date(task.refined_at).toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}
                  </span>
                )}
              </p>
              {!!task.touches?.length && (
                <ul className="flex flex-wrap gap-1 text-xs" aria-label="Paths it changes">
                  {task.touches.map((p) => (
                    <li key={p} className="rounded bg-muted px-1.5 py-0.5 font-mono">
                      {p}
                    </li>
                  ))}
                </ul>
              )}
              {(() => {
                const cmp = unpredicted(task.touches, task.agent_events);
                if (!cmp) return null;
                return cmp.extra.length === 0 ? (
                  <FieldDescription>The coding agent changed {cmp.touched.length} file(s), all within these paths.</FieldDescription>
                ) : (
                  <div className="flex flex-col gap-1">
                    <FieldDescription>
                      The coding agent also changed {cmp.extra.length} file(s) the refinement didn&apos;t predict:
                    </FieldDescription>
                    <ul className="flex flex-wrap gap-1 text-xs" aria-label="Changed outside the predicted paths">
                      {cmp.extra.map((p) => (
                        <li key={p} className="rounded bg-orange-100 px-1.5 py-0.5 font-mono text-orange-800 dark:bg-orange-950 dark:text-orange-300">
                          {p}
                        </li>
                      ))}
                    </ul>
                  </div>
                );
              })()}
              {task.approval_required &&
                (task.approved_at ? (
                  <FieldDescription>Approved for coding agents.</FieldDescription>
                ) : (
                  <div className="flex flex-wrap items-center gap-2">
                    <FieldDescription className="flex-1">
                      Held for approval: high blast radius or a protected path. Coding agents skip it until a member
                      approves.
                    </FieldDescription>
                    <Button size="sm" disabled={pending} onClick={() => run(() => approveTask(projectId, task.id))}>
                      <CheckIcon data-icon="inline-start" />
                      Approve
                    </Button>
                  </div>
                ))}
            </Field>
          )}

          {!!prs?.length && (
            <Field>
              <FieldLabel id="task-prs-label">Pull requests</FieldLabel>
              <ul className="flex flex-col gap-1 text-sm" aria-labelledby="task-prs-label">
                {prs.map((p) => (
                  <li key={p.url}>
                    <a href={p.url} target="_blank" rel="noreferrer noopener" className="text-primary underline-offset-4 hover:underline">
                      #{p.number} {p.title}
                    </a>{" "}
                    <span className="text-muted-foreground">
                      ({[p.state, p.checks ? `checks ${p.checks}` : p.state === "open" && "no CI", p.review_state && p.review_state.replace("_", " ")].filter(Boolean).join(", ")})
                      {p.checks && (
                        <>
                          {" "}
                          <CheckCategory kind="static" state={p.static_checks} url={p.static_url} />,{" "}
                          <CheckCategory kind="dynamic" state={p.dynamic_checks} url={p.dynamic_url} />
                        </>
                      )}
                    </span>
                    {p.state === "open" && p.auto_merge_blocker && <div className="text-xs text-muted-foreground">auto-merge waits: {p.auto_merge_blocker}</div>}
                  </li>
                ))}
              </ul>
              <FieldDescription>Linked because the title or branch names {projectKey}-{task.number}. Merging moves the task to{" "}
                {(closeOn !== "merge" && statuses.find((s) => s.on_merge)?.name) || "Done"}.</FieldDescription>
            </Field>
          )}

          {!!task.agent_events?.length && <AgentActivity events={task.agent_events} />}

          {triageEnabled && (
            <TriageSection
              triage={task.triage}
              disabled={pending}
              onRun={() => run(() => triageTask(projectId, task.id))}
              onAnswer={(i, accept) => run(() => answerSuggestion(projectId, task.triage!.run!.id, i, accept))}
              onUndo={() => run(() => undoTriage(projectId, task.triage!.run!.id))}
            />
          )}
        </Section>

        <Section title="Links">
          <DependencySection
            task={task}
            projectKey={projectKey}
            // the sheet's own GET carries blocker_ids even when a blocker is off the board (archived)
            blockers={task.blocker_ids ?? deps?.blockers ?? []}
            blocks={deps?.blocks ?? []}
            refs={deps?.refs ?? {}}
            allTasks={allTasks ?? []}
            disabled={pending}
            onSet={(blockerId, on) => run(() => setBlocker(projectId, task.id, blockerId, on))}
          />

          <GitHubSection
            github={gh}
            repos={syncedRepos}
            disabled={pending || archived}
            onCreate={(repoId) => run(() => createIssue(projectId, task.id, repoId))}
          />
        </Section>

        <Section>
          <Comments projectId={projectId} taskId={task.id} comments={task.comments ?? []} />
        </Section>
      </FieldGroup>

      <SheetFooter className="mt-auto flex-row justify-between border-t">
        <Button
          variant="outline"
          disabled={pending}
          onClick={() => run(() => updateTask(projectId, task.id, { archived: !archived }))}
        >
          {archived ? <ArchiveRestoreIcon data-icon="inline-start" /> : <ArchiveIcon data-icon="inline-start" />}
          {archived ? "Restore" : "Archive"}
        </Button>
        <DeleteButton
          disabled={pending}
          note={gh ? "The GitHub issue stays open and is no longer synced." : undefined}
          label={key}
          onConfirm={() =>
            run(async () => {
              const res = await deleteTask(projectId, task.id);
              if (!res?.error) onClose();
              return res;
            })
          }
        />
      </SheetFooter>
    </>
  );
}

// A divider and heading between groups of fields.
function Section({ title, children }: { title?: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-5 border-t pt-5" aria-label={title}>
      {title && <h3 className="text-base font-semibold">{title}</h3>}
      {children}
    </section>
  );
}

const PROSE = "text-sm [&_a]:font-medium [&_a]:text-primary [&_a]:underline [&_a]:underline-offset-4 hover:[&_a]:no-underline [&_blockquote]:border-l-2 [&_blockquote]:pl-3 [&_blockquote]:text-muted-foreground [&_code]:rounded [&_code]:bg-muted [&_code]:px-1 [&_code]:py-0.5 [&_code]:font-mono [&_code]:text-xs [&_h1]:mt-3 [&_h1]:mb-1 [&_h1]:text-base [&_h1]:font-semibold [&_h2]:mt-3 [&_h2]:mb-1 [&_h2]:text-sm [&_h2]:font-semibold [&_h3]:mt-2 [&_h3]:mb-1 [&_h3]:text-sm [&_h3]:font-semibold [&_hr]:my-3 [&_li]:my-0.5 [&_ol]:my-2 [&_ol]:list-decimal [&_ol]:pl-5 [&_p]:my-2 [&_p]:leading-relaxed [&_p]:first:mt-0 [&_p]:last:mb-0 [&_pre]:my-2 [&_pre]:overflow-x-auto [&_pre]:rounded-md [&_pre]:bg-muted [&_pre]:p-2 [&_pre]:font-mono [&_pre]:text-xs [&_pre_code]:bg-transparent [&_pre_code]:p-0 [&_table]:my-2 [&_table]:w-full [&_table]:border-collapse [&_table]:text-xs [&_td]:border [&_td]:px-2 [&_td]:py-1 [&_th]:border [&_th]:bg-muted [&_th]:px-2 [&_th]:py-1 [&_th]:text-left [&_th]:font-medium [&_ul]:my-2 [&_ul]:list-disc [&_ul]:pl-5 [&_ul.contains-task-list]:list-none [&_ul.contains-task-list]:pl-0 [&_li.task-list-item_input]:mr-1 [&_li.task-list-item_input]:align-middle";

// Rendered Markdown; "Edit" swaps in the textarea, leaving it saves.
function DescriptionField({ description, maxLength, onSave }: { description: string; maxLength: number; onSave: (v: string) => void }) {
  const [editing, setEditing] = useState(false);
  const empty = !description.trim();
  return (
    <Field>
      <div className="flex items-center justify-between">
        <FieldLabel htmlFor="task-description">Description</FieldLabel>
        {!editing && !empty && (
          <Button variant="ghost" size="xs" onClick={() => setEditing(true)}>
            <PencilIcon data-icon="inline-start" />
            Edit
          </Button>
        )}
      </div>
      {editing ? (
        <Textarea
          id="task-description"
          autoFocus
          defaultValue={description}
          maxLength={maxLength}
          rows={10}
          placeholder="Add details, acceptance criteria, links… (Markdown)"
          className="min-h-40 font-mono text-sm"
          onBlur={(e) => {
            onSave(e.currentTarget.value);
            setEditing(false);
          }}
        />
      ) : empty ? (
        <Button id="task-description" variant="outline" className="h-16 justify-start border-dashed text-muted-foreground" onClick={() => setEditing(true)}>
          Add a description: what to change and how to tell it&apos;s done
        </Button>
      ) : (
        <div role="region" aria-label="Description" className={PROSE}>
          {markdown(description)}
        </div>
      )}
    </Field>
  );
}

// Two-step delete inside the sheet: no modal on top of a modal.
function DeleteButton({
  label,
  disabled,
  note,
  onConfirm,
}: {
  label: string;
  disabled: boolean;
  note?: string; // shown with the confirm
  onConfirm: () => void;
}) {
  const [armed, setArmed] = useState(false);
  if (!armed) {
    return (
      <Button variant="ghost" className="text-destructive" disabled={disabled} onClick={() => setArmed(true)}>
        <Trash2Icon data-icon="inline-start" />
        Delete
      </Button>
    );
  }
  return (
    <div className="flex items-center gap-2" role="group" aria-label={`Confirm deleting ${label}`}>
      <span className="text-sm text-muted-foreground">
        Delete permanently?{note && <span className="block text-xs">{note}</span>}
      </span>
      <Button variant="ghost" onClick={() => setArmed(false)}>
        Cancel
      </Button>
      <Button variant="destructive" disabled={disabled} onClick={onConfirm} autoFocus>
        Delete {label}
      </Button>
    </div>
  );
}

function TagPicker({
  tags,
  selected,
  onToggle,
  onCreate,
}: {
  tags: Tag[];
  selected: Set<string>;
  onToggle: (tag: Tag, on: boolean) => void;
  onCreate: (name: string, color: string) => void;
}) {
  const [name, setName] = useState("");
  const [color, setColor] = useState(TAG_COLORS[5]);
  const create = () => {
    const n = name.trim();
    if (!n) return;
    onCreate(n, color);
    setName("");
  };
  return (
    <DropdownMenu>
      <DropdownMenuTrigger render={<Button variant="outline" size="xs" />}>
        <PlusIcon data-icon="inline-start" />
        Tag
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" className="w-64">
        {tags.length > 0 && (
          <>
            <DropdownMenuGroup>
              <DropdownMenuLabel>Project tags</DropdownMenuLabel>
              {tags.map((t) => (
                <DropdownMenuCheckboxItem
                  key={t.id}
                  checked={selected.has(t.id)}
                  onCheckedChange={(on) => onToggle(t, on)}
                  closeOnClick={false}
                >
                  <span className="size-2 rounded-full" style={{ backgroundColor: t.color }} aria-hidden />
                  {t.name}
                </DropdownMenuCheckboxItem>
              ))}
            </DropdownMenuGroup>
            <DropdownMenuSeparator />
          </>
        )}
        <DropdownMenuGroup>
          <DropdownMenuLabel>New tag</DropdownMenuLabel>
          <div className="flex flex-col gap-2 p-1.5">
            <Input
              aria-label="New tag name"
              placeholder="Name"
              maxLength={30}
              value={name}
              onChange={(e) => setName(e.currentTarget.value)}
              onKeyDown={(e) => {
                e.stopPropagation(); // menu typeahead would steal letters
                if (e.key === "Enter") create();
              }}
            />
            <div className="flex flex-wrap gap-1" role="radiogroup" aria-label="Tag colour">
              {TAG_COLORS.map((c) => (
                <Button
                  key={c}
                  variant="outline"
                  size="icon-xs"
                  role="radio"
                  aria-checked={c === color}
                  aria-label={c}
                  className="rounded-full"
                  style={{ backgroundColor: c }}
                  onClick={() => setColor(c)}
                >
                  {c === color && <CheckIcon className="text-white" />}
                </Button>
              ))}
            </div>
            <Button size="sm" disabled={!name.trim()} onClick={create}>
              Create and add
            </Button>
          </div>
        </DropdownMenuGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

// One level of subtasks. A parent lists its subtasks and can add one (title
// only, in the parent's status); a subtask links back to its parent and has
// no add control.
function SubtasksSection({
  task,
  projectKey,
  subtasks,
  progress,
  statusName,
  taskHref,
  disabled,
  onAdd,
  onClearParent,
}: {
  task: TaskDetail;
  projectKey: string;
  subtasks: Subtask[];
  progress: { done: number; total: number; label: string };
  statusName: (statusId: string) => string;
  taskHref: (number: number) => string;
  disabled: boolean;
  onAdd: (title: string) => void;
  onClearParent: () => void;
}) {
  const [title, setTitle] = useState("");
  const submit = () => {
    const v = title.trim();
    if (!v) return;
    onAdd(v);
    setTitle("");
  };

  if (task.parent_id) {
    return (
      <Field>
        <FieldLabel>Parent task</FieldLabel>
        <div className="flex items-center gap-2 text-sm">
          {task.parent ? (
            <Link
              href={taskHref(task.parent.number)}
              className="min-w-0 flex-1 truncate text-primary underline-offset-4 hover:underline"
            >
              {projectKey}-{task.parent.number} {task.parent.title}
            </Link>
          ) : (
            <span className="min-w-0 flex-1 text-muted-foreground">Parent task</span>
          )}
          <Button variant="ghost" size="icon-xs" disabled={disabled} aria-label="Remove parent task" onClick={onClearParent}>
            <XIcon />
          </Button>
        </div>
        <FieldDescription>This is a subtask. Subtasks are one level deep.</FieldDescription>
      </Field>
    );
  }

  return (
    <Field>
      <FieldLabel id="task-subtasks-label">Subtasks</FieldLabel>
      <div role="group" aria-labelledby="task-subtasks-label" className="flex flex-col gap-2 text-sm">
        {subtasks.length > 0 ? (
          <>
            <p className="text-muted-foreground" role="status">
              {progress.label} done
            </p>
            <ul className="flex flex-col gap-1" aria-label="Subtasks">
              {subtasks.map((s) => (
                <li key={s.id} className="flex items-center gap-2">
                  <Link
                    href={taskHref(s.number)}
                    className={cn(
                      "min-w-0 flex-1 truncate text-primary underline-offset-4 hover:underline",
                      s.completed_at && "text-muted-foreground line-through",
                    )}
                  >
                    {projectKey}-{s.number} {s.title}
                  </Link>
                  <span className="shrink-0 text-xs text-muted-foreground">{statusName(s.status_id)}</span>
                </li>
              ))}
            </ul>
          </>
        ) : (
          <p className="text-muted-foreground">No subtasks yet.</p>
        )}
        <div className="flex items-center gap-2">
          <Input
            aria-label="Add subtask"
            placeholder="Add subtask, Enter to add"
            maxLength={500}
            value={title}
            disabled={disabled}
            onChange={(e) => setTitle(e.currentTarget.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.nativeEvent.isComposing) {
                e.preventDefault();
                submit();
              }
            }}
          />
          <Button size="sm" variant="outline" disabled={disabled || !title.trim()} onClick={submit}>
            <PlusIcon data-icon="inline-start" />
            Add
          </Button>
        </div>
      </div>
    </Field>
  );
}

const AGENT_EVENT: Record<string, string> = {
  claim: "took the task",
  progress: "reported progress",
  complete: "finished",
  release: "handed it back",
  expire: "stopped responding; task handed back",
  file: "filed this task as a follow-up",
  feedback: "sent it back to coding agents",
};
const RELEASE_REASON: Record<string, string> = { needs_info: "needs more information", blocked: "blocked", failed: "couldn't finish" };

// "Claude Code 2.1 · opus · laptop (osf 0.2.0), agent-reported" — or "".
function clientText(c: NonNullable<AgentEvent["detail"]>["client"]) {
  if (!c) return "";
  const parts = [c.runtime, c.model, c.host].filter(Boolean).join(" · ");
  return parts && `${parts}${c.osf ? ` (osf ${c.osf})` : ""}, as reported by the agent`;
}

// What agents did with this task, newest first (claims, hand-backs, results).
// ponytail: the total covers the events shown (the latest 10); a server sum if tickets run longer.
function AgentActivity({ events }: { events: AgentEvent[] }) {
  const usage = events.flatMap((e) => e.detail?.usage ?? []);
  return (
    <Field>
      <FieldLabel id="agent-activity-label">Agent activity</FieldLabel>
      {usage.length > 0 && <FieldDescription>Agent runs used {usageTotal(sumUsage(usage))}, as reported by the agent</FieldDescription>}
      <ul className="ml-1 flex flex-col gap-3 text-sm" aria-labelledby="agent-activity-label">
        {events.map((e, i) => (
          <li key={i} className="relative flex flex-col gap-1.5 border-l pb-1 pl-4 before:absolute before:top-1.5 before:-left-[4.5px] before:size-2 before:rounded-full before:bg-muted-foreground/60">
            <div className="flex items-baseline justify-between gap-3">
              <span>
                <span className="font-medium">
                  {e.kind === "feedback" && e.detail?.source !== "qa" ? (e.detail?.source === "review" ? "Review" : "CI") : e.agent || "A revoked agent"}
                </span>{" "}
                {AGENT_EVENT[e.kind] ?? e.kind}
                {e.kind === "release" && e.detail?.reason && `: ${RELEASE_REASON[e.detail.reason] ?? e.detail.reason}`}
              </span>
              <span className="shrink-0 text-xs tabular-nums text-muted-foreground">
                <When iso={e.created_at} />
              </span>
            </div>
            {(e.detail?.summary || e.detail?.note) && <Said text={(e.detail.summary || e.detail.note)!} />}
            {e.detail?.pr_url && (
              <Button variant="outline" size="xs" className="w-fit" render={<a href={e.detail.pr_url} target="_blank" rel="noreferrer noopener" />} nativeButton={false}>
                <GitPullRequestIcon aria-hidden />
                View pull request {e.detail.pr_url.match(/\/pull\/(\d+)/)?.[1]?.replace(/^/, "#")}
              </Button>
            )}
            {e.detail?.branch && <span className="font-mono text-xs text-muted-foreground">{e.detail.branch}</span>}
            {e.kind === "claim" && clientText(e.detail?.client) && (
              <span className="text-xs text-muted-foreground">{clientText(e.detail?.client)}</span>
            )}
            {!!e.detail?.commits?.length && (
              <span className="font-mono text-xs text-muted-foreground">
                {e.detail.commits.length} commit(s): {e.detail.commits.map((c) => c.slice(0, 7)).join(" ")}
              </span>
            )}
            {!!e.detail?.usage?.length && (
              <ul className="text-xs text-muted-foreground tabular-nums" aria-label="What each agent run used">
                {e.detail.usage.map((u, j) => (
                  <li key={j}>{usageLine(u)}</li>
                ))}
              </ul>
            )}
            {!!e.detail?.checks?.length && (
              <ul className="text-xs text-muted-foreground" aria-label="Checks the agent reports it ran">
                {e.detail.checks.map((c, j) => (
                  <li key={j}>✓ {c} <span className="sr-only">(reported by the agent)</span></li>
                ))}
              </ul>
            )}
          </li>
        ))}
      </ul>
    </Field>
  );
}

// Blocked by (editable) and Blocks (read-only, edit from the other task).
// Picker lists board tasks other than this one and those already blocking it.
function DependencySection({
  task,
  projectKey,
  blockers,
  blocks,
  refs,
  allTasks,
  disabled,
  onSet,
}: {
  task: Pick<Task, "id">;
  projectKey: string;
  blockers: string[];
  blocks: string[];
  refs: Record<string, DepRef>; // from the board's deps: labels for tasks that aren't loaded
  allTasks: Task[];
  disabled: boolean;
  onSet: (blockerId: string, on: boolean) => void;
}) {
  const byId = new Map(allTasks.map((t) => [t.id, t]));
  // the edge's ref first (it knows tasks on unloaded pages), then the loaded
  // task (an edge added since the board was fetched)
  const label = (id: string) => {
    const t = refs[id] ?? byId.get(id);
    if (!t) return "Task not on the board";
    return `${projectKey}-${t.number} ${t.title}${refs[id]?.archived ? " (archived)" : ""}`;
  };
  const done = (id: string) => (refs[id] ? refs[id].done : Boolean(byId.get(id)?.completed_at));
  const taken = new Set([task.id, ...blockers]);
  const options = allTasks.filter((t) => !taken.has(t.id) && !t.archived_at).sort((a, b) => a.number - b.number);
  return (
    <Field>
      <FieldLabel htmlFor="task-blocker">Blocked by</FieldLabel>
      {blockers.length > 0 && (
        <ul className="flex flex-col gap-1" aria-label="Blocking tasks">
          {blockers.map((id) => (
            <li key={id} className="flex items-center gap-2 text-sm">
              <span className={cn("min-w-0 flex-1 truncate", done(id) && "text-muted-foreground line-through")}>
                {label(id)}
              </span>
              <Button variant="ghost" size="icon-xs" disabled={disabled} aria-label={`Remove blocker ${label(id)}`} onClick={() => onSet(id, false)}>
                <XIcon />
              </Button>
            </li>
          ))}
        </ul>
      )}
      <NativeSelect
        id="task-blocker"
        className="w-full"
        value=""
        disabled={disabled || options.length === 0}
        onChange={(e) => e.currentTarget.value && onSet(e.currentTarget.value, true)}
      >
        <NativeSelectOption value="">{options.length ? "Add a blocking task…" : "No other tasks"}</NativeSelectOption>
        {options.map((t) => (
          <NativeSelectOption key={t.id} value={t.id}>
            {projectKey}-{t.number} {t.title}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      {blocks.length > 0 && (
        <FieldDescription>
          Blocks: {blocks.map(label).join(", ")}
        </FieldDescription>
      )}
    </Field>
  );
}

// Linked: owner/repo#n link (+ last push error). Not linked: "Create issue
// in…" for repos that sync issues into this project (opt-in per task).
function GitHubSection({
  github,
  repos,
  disabled,
  onCreate,
}: {
  github?: IssueLink;
  repos: SyncedRepo[];
  disabled: boolean;
  onCreate: (repoId: number) => void;
}) {
  if (github) {
    return (
      <Field>
        <FieldLabel>GitHub issue</FieldLabel>
        <a
          href={github.url}
          target="_blank"
          rel="noopener noreferrer"
          className="inline-flex w-fit items-center gap-1.5 text-sm hover:underline"
        >
          <CircleDotIcon className="size-4" aria-hidden />
          {github.repo}#{github.number}
          <ExternalLinkIcon className="size-3.5 text-muted-foreground" aria-label="(opens GitHub)" />
        </a>
        {github.push_error ? (
          <FieldError className="flex items-start gap-1.5">
            <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" aria-hidden />
            Not synced yet: {github.push_error} Retrying automatically.
          </FieldError>
        ) : (
          <FieldDescription>Title, description, tags and done/not done sync with the issue.</FieldDescription>
        )}
      </Field>
    );
  }
  if (!repos?.length) return null;
  return (
    <Field>
      <FieldLabel>GitHub issue</FieldLabel>
      <div>
        <DropdownMenu>
          <DropdownMenuTrigger render={<Button variant="outline" size="sm" disabled={disabled} />}>
            <CircleDotIcon data-icon="inline-start" />
            Create issue in…
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="w-64">
            <DropdownMenuGroup>
              <DropdownMenuLabel>Repositories syncing issues</DropdownMenuLabel>
              {repos.map((r) => (
                <DropdownMenuItem key={r.id} onClick={() => onCreate(r.id)}>
                  {r.name}
                </DropdownMenuItem>
              ))}
            </DropdownMenuGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
    </Field>
  );
}

const pct = (p: number) => `${Math.round(p * 100)}%`;

const describe = (a: TriageAction) =>
  (({
    status: `Move to ${a.value}`,
    tag: `Add tag ${a.value}`,
    priority: `Priority ${PRIORITY[a.value]?.label ?? a.value}`,
    duplicate: `Duplicate of ${a.value}: archive`,
    not_ticket: "Not a ticket: archive",
    actionable: a.value === "true" ? "Ready for an agent: actionable" : "Not actionable: needs more detail",
    dependency: `Blocked by ${a.value}`,
  }) as Record<string, string>)[a.kind] ?? a.kind;

const describeDone = (a: TriageAction) =>
  (({
    status: `Moved to ${a.value}`,
    tag: `Added tag ${a.value}`,
    priority: `Set priority ${PRIORITY[a.value]?.label ?? a.value}`,
    duplicate: `Archived as a duplicate of ${a.value}`,
    not_ticket: "Archived: not a ticket",
    actionable: a.value === "true" ? "Marked actionable" : "Marked not actionable: needs more detail",
    dependency: `Marked blocked by ${a.value}`,
  }) as Record<string, string>)[a.kind] ?? a.kind;

// Latest triage run: what it changed (undo), what it suggests (accept /
// dismiss), and the pending job or its error. p = Jev's probability.
function TriageSection({
  triage,
  disabled,
  onRun,
  onAnswer,
  onUndo,
}: {
  triage: TaskTriage | null;
  disabled: boolean;
  onRun: () => void;
  onAnswer: (index: number, accept: boolean) => void;
  onUndo: () => void;
}) {
  const run = triage?.run;
  const job = triage?.job;
  const applied = run?.applied ?? [];
  const open = (run?.suggested ?? []).map((a, i) => ({ ...a, i })).filter((a) => a.state === "open");
  const canUndo = applied.some((a) => a.state === "applied");
  return (
    <Field>
      <FieldLabel id="triage-label">Triage</FieldLabel>
      <div role="group" aria-labelledby="triage-label" className="flex flex-col gap-2 text-sm">
        {job ? (
          job.gave_up ? (
            <FieldError className="flex items-start gap-1.5">
              <TriangleAlertIcon className="mt-0.5 size-3.5 shrink-0" aria-hidden />
              Triage failed: {job.error}
            </FieldError>
          ) : (
            <p role="status" className="text-muted-foreground">
              {job.error ? `Retrying: ${job.error}` : "Queued, results appear in a few seconds."}
            </p>
          )
        ) : (
          !run && <p className="text-muted-foreground">Not triaged yet.</p>
        )}
        {applied.length > 0 && (
          <ul className="flex flex-col gap-1" aria-label="Changes triage made">
            {applied.map((a, i) => (
              <li key={i} className={a.state === "undone" ? "text-muted-foreground line-through" : undefined}>
                <SparklesIcon className="mr-1.5 inline size-3.5 text-primary" aria-hidden />
                {describeDone(a)} <span className="text-muted-foreground">({pct(a.p)})</span>
                {a.state === "undone" && <span className="sr-only"> (undone)</span>}
              </li>
            ))}
          </ul>
        )}
        {open.length > 0 && (
          <ul className="flex flex-col gap-1.5" aria-label="Triage suggestions">
            {open.map((a) => (
              <li key={a.i} className="flex flex-wrap items-center gap-2">
                <span className="min-w-0 flex-1">
                  {describe(a)} <span className="text-muted-foreground">({pct(a.p)})</span>
                </span>
                <Button size="xs" variant="outline" disabled={disabled} onClick={() => onAnswer(a.i, true)}>
                  <CheckIcon data-icon="inline-start" />
                  Accept
                </Button>
                <Button size="xs" variant="ghost" disabled={disabled} onClick={() => onAnswer(a.i, false)} aria-label={`Dismiss: ${describe(a)}`}>
                  <XIcon />
                </Button>
              </li>
            ))}
          </ul>
        )}
        {run && !applied.length && !open.length && <p className="text-muted-foreground">Triage found nothing to change.</p>}
        {triage?.refine_check && (
          <dl aria-label="Refinement check" className="grid grid-cols-[1fr_auto] gap-x-3 gap-y-0.5 text-muted-foreground">
            <dt className="col-span-2 font-medium text-foreground">Refinement check</dt>
            <dt>Spec matches the ticket</dt>
            <dd>{pct(triage.refine_check.spec_addresses_ticket)}</dd>
            <dt>Acceptance items checkable</dt>
            <dd>{pct(triage.refine_check.acceptance_observable)}</dd>
            <dt>Stays within the ticket</dt>
            <dd>{pct(triage.refine_check.no_scope_creep)}</dd>
            {triage.refine_check.touches_sensitive != null && (
              <>
                <dt>Touches auth, secrets, billing, data or CI</dt>
                <dd>{pct(triage.refine_check.touches_sensitive)}</dd>
              </>
            )}
          </dl>
        )}
        <div className="flex flex-wrap gap-2">
          <Button size="sm" variant="outline" disabled={disabled || Boolean(job && !job.gave_up)} onClick={onRun}>
            <SparklesIcon data-icon="inline-start" />
            {run ? "Triage again" : "Triage now"}
          </Button>
          {canUndo && (
            <Button size="sm" variant="ghost" disabled={disabled} onClick={onUndo}>
              <Undo2Icon data-icon="inline-start" />
              Undo triage changes
            </Button>
          )}
        </div>
      </div>
    </Field>
  );
}

// "static failure", linked to the worst run; "no static checks" when the CI runs none.
function CheckCategory({ kind, state, url }: { kind: string; state: string; url: string }) {
  if (!state) return <>no {kind} checks</>;
  const text = `${kind} ${state}`;
  return url ? (
    <a href={url} target="_blank" rel="noreferrer noopener" className="underline-offset-4 hover:underline">
      {text}
    </a>
  ) : (
    <>{text}</>
  );
}
