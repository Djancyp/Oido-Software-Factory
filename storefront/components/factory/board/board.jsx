"use client";

import {
  closestCenter,
  closestCorners,
  DndContext,
  DragOverlay,
  KeyboardSensor,
  PointerSensor,
  TouchSensor,
  useSensor,
  useSensors,
} from "@dnd-kit/core";
import {
  arrayMove,
  horizontalListSortingStrategy,
  SortableContext,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import { ArrowLeftIcon, ArrowRightIcon, BotIcon, ChevronsLeftRightIcon, ChevronsRightLeftIcon, CircleAlertIcon, EllipsisIcon, PencilIcon, PlusIcon, Settings2Icon, SparklesIcon, Trash2Icon, XIcon } from "lucide-react";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import { startTransition, useEffect, useMemo, useOptimistic, useRef, useState } from "react";

import {
  archiveTask,
  createStatus,
  createTask,
  deleteStatus,
  moveStatus,
  moveTask,
  renameStatus,
  triageStatus,
  triageUntriaged,
  updateStatus,
} from "@/app/factory/projects/[id]/board/actions";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { cn } from "cn";

import { FilterBar } from "./filter-bar";
import { afterIdOf, dependencyIndex, findColumn, hasFilters, matches, parseFilters, reduce, toView } from "./model";
import { StatusDialog } from "./status-dialog";
import { SortableTaskCard, TaskCard } from "./task-card";
import { TaskSheet } from "./task-sheet";

const COL = "col:"; // column sortable ids; task ids are bare uuids
const colId = (sid) => COL + sid;
const isCol = (id) => String(id).startsWith(COL);
const tmpId = () => `tmp-${crypto.randomUUID()}`;

// Columns of tasks with drag-and-drop. Server state comes in as `board`;
// every mutation is applied optimistically, then the server action runs and
// refresh() brings back the truth (ADR-B05). During a drag, `drag` holds a
// working copy of the columns so cards can preview across columns.
export function Board({ board, openTask, syncedRepos = [] }) {
  const router = useRouter();
  const pathname = usePathname();
  const params = useSearchParams();
  const filters = parseFilters(params);
  const filtering = hasFilters(filters);
  const [editing, setEditing] = useState(null); // status id in the settings dialog
  const base = useMemo(() => toView(board), [board]);
  const [view, apply] = useOptimistic(base, reduce);
  const [drag, setDrag] = useState(null); // { activeId, columns }
  const [error, setError] = useState(null);
  const [notice, setNotice] = useState(null);
  const triageOn = Boolean(board.triage?.enabled);
  const deps = useMemo(() => dependencyIndex(board.deps, board.tasks), [board.deps, board.tasks]);
  const collapsed = useCollapsed(board.project.id);
  useLiveBoard(board.project.id, router);

  const pid = board.project.id;
  const allColumns = drag?.columns ?? view.columns;
  // Filters only hide cards; drops still compute after_id from the visible
  // neighbour, which is a valid position in the full column too.
  const columns = useMemo(
    () =>
      filtering
        ? Object.fromEntries(
            Object.entries(allColumns).map(([sid, ts]) => [sid, ts.filter((t) => t.id === drag?.activeId || matches(t, filters))]),
          )
        : allColumns,
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [allColumns, params, drag?.activeId],
  );
  const counts = (sid) => allColumns[sid]?.length ?? 0;

  // URL state: ?task opens the sheet (server loads it); filters are client-only (replaceState).
  const withParams = (patch) => {
    const next = new URLSearchParams(params);
    for (const [k, v] of Object.entries(patch)) (v ? next.set(k, v) : next.delete(k));
    const qs = next.toString();
    return qs ? `${pathname}?${qs}` : pathname;
  };
  const openTaskKey = (t) => router.push(withParams({ task: `${view.project.key}-${t.number}` }), { scroll: false });
  const closeTask = () => router.push(withParams({ task: null }), { scroll: false });
  const setFilter = (patch) => window.history.replaceState(null, "", withParams(patch));
  const setArchived = (on) => router.replace(withParams({ archived: on ? "1" : null }), { scroll: false });
  const tags = useMemo(() => Object.fromEntries(view.tags.map((t) => [t.id, t])), [view.tags]);
  const taskById = (id) => Object.values(columns).flat().find((t) => t.id === id);
  const statusName = (sid) => view.statuses.find((s) => s.id === sid)?.name ?? "column";

  const mutate = (action, call) =>
    startTransition(async () => {
      setError(null);
      apply(action);
      const res = await call();
      if (res?.error) setError(res.error);
    });

  const queueTriage = (call, empty) =>
    startTransition(async () => {
      setError(null);
      setNotice(null);
      const res = await call();
      if (res.error) setError(res.error);
      else setNotice(res.queued ? `${res.queued} ${res.queued === 1 ? "task" : "tasks"} queued for triage.` : empty);
    });

  const move = (taskId, statusId, afterId) =>
    mutate({ type: "move", taskId, statusId, afterId }, () => moveTask(pid, taskId, statusId, afterId));
  const moveToEnd = (taskId, statusId) => move(taskId, statusId, view.columns[statusId].at(-1)?.id ?? null);

  // ---- drag and drop
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 200, tolerance: 8 } }),
    useSensor(KeyboardSensor, {
      coordinateGetter: boardKeyboardCoordinates,
      // Enter opens a card's details instead of picking it up
      keyboardCodes: { start: ["Space"], cancel: ["Escape"], end: ["Space", "Enter"] },
    }),
  );

  // Columns only collide with columns; cards with cards and columns (empty ones).
  const collision = (args) => {
    const isColumnDrag = isCol(args.active.id);
    const droppableContainers = args.droppableContainers.filter((c) => !isColumnDrag || isCol(c.id));
    return (isColumnDrag ? closestCenter : closestCorners)({ ...args, droppableContainers });
  };

  const onDragStart = ({ active }) => setDrag({ activeId: active.id, columns: view.columns });
  // dnd-kit works on the full columns; `columns` above is only what's rendered.

  const onDragOver = ({ active, over }) => {
    if (!over || isCol(active.id)) return;
    setDrag((d) => {
      const from = findColumn(d.columns, active.id);
      const to = isCol(over.id) ? over.id.slice(COL.length) : findColumn(d.columns, over.id);
      if (!from || !to || from === to) return d;
      const task = d.columns[from].find((t) => t.id === active.id);
      const target = d.columns[to].filter((t) => t.id !== active.id);
      const i = isCol(over.id) ? target.length : Math.max(0, target.findIndex((t) => t.id === over.id));
      return {
        ...d,
        columns: {
          ...d.columns,
          [from]: d.columns[from].filter((t) => t.id !== active.id),
          [to]: [...target.slice(0, i), { ...task, status_id: to }, ...target.slice(i)],
        },
      };
    });
  };

  const onDragEnd = ({ active, over }) => {
    const d = drag;
    setDrag(null);
    if (!over || !d) return;

    if (isCol(active.id)) {
      const ids = view.statuses.map((s) => colId(s.id));
      const from = ids.indexOf(active.id);
      const to = ids.indexOf(over.id);
      if (from < 0 || to < 0 || from === to) return;
      const sid = active.id.slice(COL.length);
      const afterId = afterIdOf(arrayMove(ids, from, to), active.id)?.slice(COL.length) ?? null;
      mutate({ type: "moveStatus", statusId: sid, afterId }, () => moveStatus(pid, sid, afterId));
      return;
    }

    const statusId = findColumn(d.columns, active.id);
    let ids = d.columns[statusId].filter((t) => t.id === active.id || !filtering || matches(t, filters)).map((t) => t.id);
    if (!isCol(over.id) && ids.includes(over.id)) ids = arrayMove(ids, ids.indexOf(active.id), ids.indexOf(over.id));
    const afterId = afterIdOf(ids, active.id);
    const origin = findColumn(view.columns, active.id);
    const unchanged = origin === statusId && afterIdOf(view.columns[origin].map((t) => t.id), active.id) === afterId;
    if (!unchanged) move(active.id, statusId, afterId);
  };

  const announcements = {
    onDragStart: ({ active }) =>
      isCol(active.id)
        ? `Picked up column ${statusName(active.id.slice(COL.length))}.`
        : `Picked up task ${taskById(active.id)?.title}.`,
    onDragOver: ({ active, over }) =>
      over && !isCol(active.id)
        ? `Task is over ${isCol(over.id) ? `column ${statusName(over.id.slice(COL.length))}` : `task ${taskById(over.id)?.title}`}.`
        : undefined,
    onDragEnd: ({ active, over }) =>
      over
        ? isCol(active.id)
          ? `Column ${statusName(active.id.slice(COL.length))} dropped.`
          : `Task ${taskById(active.id)?.title} dropped in ${statusName(findColumn(columns, active.id))}.`
        : "Dropped outside the board. Nothing changed.",
    onDragCancel: () => "Drag cancelled. Nothing changed.",
  };

  const activeTask = drag && !isCol(drag.activeId) ? taskById(drag.activeId) : null;
  const activeStatus = drag && isCol(drag.activeId) ? view.statuses.find((s) => colId(s.id) === drag.activeId) : null;

  const cardProps = (t) => ({
    github: board.github?.[t.id],
    suggestions: board.triage?.tasks?.[t.id],
    blocked: deps[t.id]?.open ?? 0,
    queue: board.ready?.[t.id],
    claim: board.claims?.[t.id],
    prs: board.prs?.[t.id],
    projectKey: view.project.key,
    tags,
    statuses: view.statuses,
    onMove: (sid) => moveToEnd(t.id, sid),
    onOpen: () => !t.id.startsWith("tmp-") && openTaskKey(t),
    onArchive: () => mutate({ type: "archive", taskId: t.id }, () => archiveTask(pid, t.id)),
  });

  return (
    <div className="flex h-[calc(100svh-6rem)] min-h-80 min-w-0 flex-col gap-4 sm:h-[calc(100svh-7rem)]">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-2xl font-semibold tracking-tight">{view.project.name} board</h1>
        <div className="flex flex-wrap items-center gap-2">
          {notice && (
            <p role="status" className="text-sm text-muted-foreground">
              {notice}
            </p>
          )}
          {triageOn && (
            <Button
              variant="outline"
              size="sm"
              onClick={() => queueTriage(() => triageUntriaged(pid), "Every open task is already triaged.")}
            >
              <SparklesIcon data-icon="inline-start" />
              Triage untriaged
            </Button>
          )}
          <FilterBar
            filters={filters}
            tags={view.tags}
            archived={params.get("archived") === "1"}
            onChange={setFilter}
            onArchived={setArchived}
          />
        </div>
      </div>

      {/* default variant: some themes (e.g. solitude) set --destructive to a low-contrast grey */}
      {error && (
        <Alert className="relative pr-10">
          <CircleAlertIcon />
          <AlertDescription className="text-foreground">{error}</AlertDescription>
          <Button
            variant="ghost"
            size="icon-xs"
            className="absolute top-2 right-2"
            aria-label="Dismiss"
            onClick={() => setError(null)}
          >
            <XIcon />
          </Button>
        </Alert>
      )}

      <DndContext
        id="board-dnd" // stable ids for SSR hydration
        sensors={sensors}
        collisionDetection={collision}
        onDragStart={onDragStart}
        onDragOver={onDragOver}
        onDragEnd={onDragEnd}
        onDragCancel={() => setDrag(null)}
        accessibility={{
          announcements,
          screenReaderInstructions: {
            draggable:
              "Press space to pick up, enter to open details. Use arrow keys to move, space or enter to drop, escape to cancel. The actions menu offers the same moves.",
          },
        }}
      >
        <div className="-mx-4 flex min-h-0 flex-1 items-start gap-3 overflow-x-auto px-4 pb-4 sm:-mx-6 sm:px-6">
          <SortableContext items={view.statuses.map((s) => colId(s.id))} strategy={horizontalListSortingStrategy}>
            {view.statuses.map((s, i) => (
              <Column
                key={s.id}
                status={s}
                tasks={columns[s.id] ?? []}
                total={counts(s.id)}
                onEdit={() => setEditing(s.id)}
                collapsed={collapsed.has(s.id)}
                onToggleCollapse={() => collapsed.toggle(s.id)}
                isFirst={i === 0}
                isLast={i === view.statuses.length - 1}
                onMoveColumn={(dir) => {
                  const ids = view.statuses.map((x) => x.id);
                  const moved = arrayMove(ids, i, i + dir);
                  const afterId = afterIdOf(moved, s.id);
                  mutate({ type: "moveStatus", statusId: s.id, afterId }, () => moveStatus(pid, s.id, afterId));
                }}
                onRename={(name) =>
                  mutate({ type: "renameStatus", statusId: s.id, name }, () => renameStatus(pid, s.id, name))
                }
                onTriage={
                  triageOn && s.category !== "done"
                    ? () => queueTriage(() => triageStatus(pid, s.id), `No open tasks in “${s.name}”.`)
                    : null
                }
                onDelete={() =>
                  (columns[s.id] ?? []).length > 0
                    ? setError(`Move the tasks out of “${s.name}” before deleting it.`)
                    : mutate({ type: "deleteStatus", statusId: s.id }, () => deleteStatus(pid, s.id))
                }
                onCreate={(title) =>
                  mutate(
                    {
                      type: "create",
                      task: { id: tmpId(), status_id: s.id, title, priority: "none", tag_ids: [], number: null },
                    },
                    () => createTask(pid, s.id, title),
                  )
                }
              >
                {(columns[s.id] ?? []).map((t) => (
                  <SortableTaskCard key={t.id} task={t} {...cardProps(t)} />
                ))}
              </Column>
            ))}
          </SortableContext>
          <AddColumn
            onAdd={(name) =>
              mutate(
                { type: "addStatus", status: { id: tmpId(), name, color: "#87909e", category: "active" } },
                () => createStatus(pid, name),
              )
            }
          />
        </div>

        <DragOverlay>
          {activeTask && <TaskCard task={activeTask} overlay {...cardProps(activeTask)} />}
          {activeStatus && (
            <div className="w-72 rounded-xl border bg-muted/80 p-3 text-sm font-medium shadow-lg">
              {activeStatus.name}
            </div>
          )}
        </DragOverlay>
      </DndContext>

      <TaskSheet
        open={Boolean(params.get("task"))}
        task={openTask}
        projectId={pid}
        projectKey={view.project.key}
        statuses={view.statuses}
        tags={view.tags}
        syncedRepos={syncedRepos}
        triageEnabled={triageOn}
        deps={openTask?.id ? deps[openTask.id] : undefined}
        queue={openTask?.id ? board.ready?.[openTask.id] : undefined}
        prs={openTask?.id ? board.prs?.[openTask.id] : undefined}
        allTasks={board.tasks}
        onMove={(sid) => openTask?.id && moveToEnd(openTask.id, sid)}
        onClose={closeTask}
      />
      <StatusDialog
        status={view.statuses.find((s) => s.id === editing)}
        onClose={() => setEditing(null)}
        onSave={(s, patch) => {
          setEditing(null);
          mutate({ type: "updateStatus", statusId: s.id, patch }, () => updateStatus(pid, s.id, patch));
        }}
      />
    </div>
  );
}

// Up/Down: sortable default. Left/Right with a card: jump to the nearest
// column on that side (sortableKeyboardCoordinates only knows one list).
function boardKeyboardCoordinates(event, args) {
  const dir = { ArrowRight: 1, ArrowLeft: -1 }[event.code];
  const { active, droppableRects, collisionRect } = args.context;
  if (!dir || !active || isCol(active.id) || !collisionRect) return sortableKeyboardCoordinates(event, args);
  const x = collisionRect.left + collisionRect.width / 2;
  let best;
  for (const [id, r] of droppableRects) {
    if (!isCol(id)) continue;
    const cx = r.left + r.width / 2;
    if ((cx - x) * dir > r.width / 2 && (!best || Math.abs(cx - x) < Math.abs(best.left + best.width / 2 - x))) best = r;
  }
  if (!best) return undefined;
  event.preventDefault();
  return { x: best.left + (best.width - collisionRect.width) / 2, y: best.top + 40 };
}

function Column({
  status,
  tasks,
  total,
  onEdit,
  children,
  collapsed,
  onToggleCollapse,
  isFirst,
  isLast,
  onMoveColumn,
  onRename,
  onDelete,
  onTriage,
  onCreate,
}) {
  const pending = status.id.startsWith("tmp-");
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({
    id: colId(status.id),
    data: { type: "column" },
    disabled: pending,
  });
  const [renaming, setRenaming] = useState(false);
  const count = total;
  const over = status.wip_limit && count > status.wip_limit;
  const headingId = `col-${status.id}`;

  return (
    <section
      ref={setNodeRef}
      style={{ transform: CSS.Translate.toString(transform), transition }}
      aria-labelledby={headingId}
      className={cn(
        "flex max-h-full shrink-0 flex-col rounded-xl bg-muted/50",
        collapsed ? "w-11" : "w-72",
        over && "bg-destructive/5 ring-1 ring-destructive/30",
        isDragging && "opacity-40",
        pending && "opacity-60",
      )}
    >
      <header
        className={cn("flex items-center gap-2 p-2 pl-3", collapsed && "flex-col p-1.5")}
      >
        <div
          className={cn("flex min-w-0 flex-1 cursor-grab touch-manipulation items-center gap-2 rounded-md outline-none focus-visible:ring-3 focus-visible:ring-ring/50", collapsed && "flex-col")}
          {...attributes}
          {...listeners}
          aria-roledescription="Draggable column"
          aria-label={`Column ${status.name}`}
        >
          <span className="size-2.5 shrink-0 rounded-full" style={{ backgroundColor: status.color }} aria-hidden />
          {renaming ? (
            <InlineInput
              label="Column name"
              defaultValue={status.name}
              maxLength={50}
              onSubmit={(name) => {
                setRenaming(false);
                if (name !== status.name) onRename(name);
              }}
              onCancel={() => setRenaming(false)}
            />
          ) : (
            <h2
              id={headingId}
              className={cn("truncate text-sm font-medium", collapsed && "[writing-mode:vertical-rl]")}
            >
              {status.name}
              {status.agent_role && (
                <BotIcon
                  className="ml-1.5 inline size-3.5 align-[-2px] text-primary"
                  aria-label={status.agent_role === "refine" ? "(refining agents take tasks from here)" : "(coding agents take tasks from here)"}
                />
              )}
            </h2>
          )}
          <span className={cn("text-xs text-muted-foreground tabular-nums", over && "font-medium text-destructive")}>
            {status.wip_limit ? `${count}/${status.wip_limit}` : count}
            {over && <span className="sr-only"> (over the work-in-progress limit)</span>}
          </span>
        </div>
        {!pending && (
          <DropdownMenu>
            <DropdownMenuTrigger
              render={<Button variant="ghost" size="icon-xs" />}
              aria-label={`Actions for column ${status.name}`}
            >
              <EllipsisIcon />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="min-w-44">
              <DropdownMenuItem onClick={onToggleCollapse}>
                {collapsed ? <ChevronsLeftRightIcon /> : <ChevronsRightLeftIcon />}
                {collapsed ? "Expand" : "Collapse"}
              </DropdownMenuItem>
              <DropdownMenuItem onClick={() => setRenaming(true)} disabled={collapsed}>
                <PencilIcon />
                Rename
              </DropdownMenuItem>
              <DropdownMenuItem onClick={onEdit}>
                <Settings2Icon />
                Colour, type & limit…
              </DropdownMenuItem>
              <DropdownMenuItem onClick={() => onMoveColumn(-1)} disabled={isFirst}>
                <ArrowLeftIcon />
                Move left
              </DropdownMenuItem>
              <DropdownMenuItem onClick={() => onMoveColumn(1)} disabled={isLast}>
                <ArrowRightIcon />
                Move right
              </DropdownMenuItem>
              {onTriage && (
                <DropdownMenuItem onClick={onTriage}>
                  <SparklesIcon />
                  Triage column
                </DropdownMenuItem>
              )}
              <DropdownMenuSeparator />
              <DropdownMenuItem variant="destructive" onClick={onDelete}>
                <Trash2Icon />
                Delete column
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        )}
      </header>

      {!collapsed && (
        <>
          <SortableContext items={tasks.map((t) => t.id)} strategy={verticalListSortingStrategy}>
            <ul className="relative flex min-h-12 flex-col gap-2 overflow-y-auto px-2 pb-1" aria-label={`${status.name} tasks`}>
              {children}
            </ul>
          </SortableContext>
          <QuickAdd statusName={status.name} disabled={pending} onCreate={onCreate} />
        </>
      )}
    </section>
  );
}

// "+ Add task": Enter creates and keeps the input open for the next one.
function QuickAdd({ statusName, disabled, onCreate }) {
  const [open, setOpen] = useState(false);
  if (!open) {
    return (
      <Button
        variant="ghost"
        size="sm"
        className="m-2 mt-1 justify-start text-muted-foreground"
        disabled={disabled}
        onClick={() => setOpen(true)}
      >
        <PlusIcon data-icon="inline-start" />
        Add task
      </Button>
    );
  }
  return (
    <div className="p-2 pt-1">
      <InlineInput
        label={`New task in ${statusName}`}
        placeholder="Task name, Enter to add"
        maxLength={500}
        keepOpen
        onSubmit={onCreate}
        onCancel={() => setOpen(false)}
      />
    </div>
  );
}

function AddColumn({ onAdd }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="w-72 shrink-0">
      {open ? (
        <InlineInput
          label="New column name"
          placeholder="Column name"
          maxLength={50}
          onSubmit={(name) => {
            setOpen(false);
            onAdd(name);
          }}
          onCancel={() => setOpen(false)}
        />
      ) : (
        <Button variant="outline" className="w-full justify-start border-dashed" onClick={() => setOpen(true)}>
          <PlusIcon data-icon="inline-start" />
          Add column
        </Button>
      )}
    </div>
  );
}

// Text input that submits on Enter, cancels on Escape or blur-when-empty.
function InlineInput({ label, defaultValue = "", placeholder, maxLength, keepOpen, onSubmit, onCancel }) {
  const ref = useRef(null);
  useEffect(() => {
    ref.current?.focus();
    ref.current?.select();
  }, []);
  return (
    <Input
      ref={ref}
      aria-label={label}
      defaultValue={defaultValue}
      placeholder={placeholder}
      maxLength={maxLength}
      className="h-8 bg-background"
      onPointerDown={(e) => e.stopPropagation()}
      onKeyDown={(e) => {
        e.stopPropagation(); // keep space/arrows away from the drag sensors
        if (e.key === "Escape") onCancel();
        if (e.key !== "Enter" || e.nativeEvent.isComposing) return;
        e.preventDefault();
        const v = e.currentTarget.value.trim();
        if (!v) return;
        onSubmit(v);
        if (keepOpen) e.currentTarget.value = "";
      }}
      onBlur={(e) => {
        const v = e.currentTarget.value.trim();
        if (!keepOpen && v && v !== defaultValue) onSubmit(v);
        else onCancel();
      }}
    />
  );
}

// Live board: factory streams a `change` event whenever anything on this
// board changes (GitHub sync, agents, triage, another tab); re-read it then.
// A burst of changes is one refresh. The stream goes straight to factory
// through Traefik (cookie auth), not through a server action.
function useLiveBoard(projectId, router) {
  useEffect(() => {
    let timer;
    const refresh = () => {
      clearTimeout(timer);
      timer = setTimeout(() => router.refresh(), 300);
    };
    const es = new EventSource(`/api/factory/projects/${encodeURIComponent(projectId)}/events`);
    es.addEventListener("change", refresh);
    es.addEventListener("open", refresh); // reconnected: catch up on what was missed
    const onVisible = () => document.visibilityState === "visible" && refresh();
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      clearTimeout(timer);
      es.close();
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [projectId, router]);
}

// Collapsed columns: per-browser UI state (localStorage), not saved server-side.
function useCollapsed(projectId) {
  const key = `board-collapsed:${projectId}`;
  const [ids, setIds] = useState(() => new Set());
  useEffect(() => {
    try {
      setIds(new Set(JSON.parse(localStorage.getItem(key) ?? "[]")));
    } catch {}
  }, [key]);
  return {
    has: (id) => ids.has(id),
    toggle: (id) =>
      setIds((prev) => {
        const next = new Set(prev);
        next.has(id) ? next.delete(id) : next.add(id);
        try {
          localStorage.setItem(key, JSON.stringify([...next]));
        } catch {}
        return next;
      }),
  };
}
