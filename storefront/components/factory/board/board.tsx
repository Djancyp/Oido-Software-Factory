"use client";

import {
  closestCenter,
  closestCorners,
  DndContext,
  type Announcements,
  type CollisionDetection,
  type DragEndEvent,
  type DragOverEvent,
  type DragStartEvent,
  type KeyboardCoordinateGetter,
  type UniqueIdentifier,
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
import { ArrowLeftIcon, ArrowRightIcon, BotIcon, ChevronsLeftRightIcon, ChevronsRightLeftIcon, CircleAlertIcon, Columns3Icon, EllipsisIcon, ListIcon, Loader2Icon, LockIcon, PencilIcon, PlusIcon, RotateCcwIcon, Settings2Icon, SparklesIcon, Trash2Icon, XIcon } from "lucide-react";
import { usePathname, useRouter, useSearchParams } from "next/navigation";
import { startTransition, useEffect, useMemo, useOptimistic, useRef, useState, useTransition, type ReactNode } from "react";

import {
  archiveTask,
  bulkArchiveTasks,
  bulkDeleteTasks,
  bulkMoveTasks,
  bulkSetPriority,
  bulkTagTasks,
  createStatus,
  createTask,
  deleteStatus,
  deleteTask,
  loadTaskPage,
  moveStatus,
  moveTask,
  renameStatus,
  triageStatus,
  triageUntriaged,
  updateStatus,
  updateTask,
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
import { Label } from "@/components/ui/label";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import { cn } from "cn";

import type { Member } from "@/lib/types";

import { BulkBar } from "./bulk-bar";
import { FilterBar, type FilterPatch } from "./filter-bar";
import { ListView } from "./list-view";
import { MainRedBanner } from "./main-red-banner";
import {
  afterIdOf,
  applyTaskPage,
  archivedCount,
  dependencyIndex,
  dropAfterId,
  endAfterId,
  extendSelection,
  findColumn,
  GROUP_BY,
  groupByStatus,
  groupTasks,
  hasFilters,
  loadStatusText,
  matches,
  mergeLoaded,
  mergeTaskPages,
  moveColumnAfterId,
  parseFilters,
  parseGroup,
  pruneSelection,
  canBulkDelete,
  reduce,
  remainingCount,
  statusTotals,
  toggleSelection,
  toView,
  unloadedFlagColumns,
  unreleasedStatusIds,
  wipFull,
  wipFullText,
  type Action,
  type Board as BoardData,
  type ColumnLoad,
  type Columns,
  type Loaded,
  type LoadedColumns,
  type OpenTask,
  type PageState,
  type SyncedRepo,
  type Status,
  type Task,
  type TaskGroup,
} from "./model";
import { StatusDialog, type StatusPatch } from "./status-dialog";
import { ColumnMarks, SortableTaskCard, StaticTaskCard, TaskCard, type CardProps } from "./task-card";
import { TaskSheet } from "./task-sheet";

// The scrolling row of columns.
const LANES = "-mx-4 flex min-h-0 flex-1 items-start gap-3 overflow-x-auto px-4 pb-4 sm:-mx-6 sm:px-6";

const COL = "col:"; // column sortable ids; task ids are bare uuids
const colId = (sid: string) => COL + sid;
const isCol = (id: UniqueIdentifier) => String(id).startsWith(COL);
const sidOf = (colSortId: UniqueIdentifier) => String(colSortId).slice(COL.length);

type Result = { error?: string | null; queued?: number } | undefined;
const NONE: LoadedColumns = {};
const PAGE_LIMIT = 50; // the server's max: loading a column's rest in few requests
const tmpId = () => `tmp-${crypto.randomUUID()}`;

// Columns of tasks with drag-and-drop. Server state comes in as `board`;
// every mutation is applied optimistically, then the server action runs and
// refresh() brings back the truth (ADR-B05). During a drag, `drag` holds a
// working copy of the columns so cards can preview across columns.
export function Board({
  board,
  openTask,
  syncedRepos = [],
  members = [],
  me = "",
}: {
  board: BoardData;
  openTask: OpenTask;
  syncedRepos?: SyncedRepo[];
  members?: Member[];
  me?: string; // current user id
}) {
  const router = useRouter();
  const pathname = usePathname();
  const params = useSearchParams();
  const filters = parseFilters(params);
  const filtering = hasFilters(filters);
  const listView = params.get("view") === "list";
  const groupBy = parseGroup(params);
  const [editing, setEditing] = useState<string | null>(null); // status id in the settings dialog
  // Rows fetched past each column's first page (ADR-B08). `board` brings fresh
  // first pages on every refresh; mergeLoaded re-merges them with these.
  // The cursors encode the archived flag, so toggling it starts over.
  const archived = params.get("archived") === "1";
  const [fetched, setFetched] = useState<{ archived: boolean; cols: LoadedColumns }>({ archived, cols: {} });
  const loaded = fetched.archived === archived ? fetched.cols : NONE;
  const merged = useMemo(() => mergeLoaded(board, loaded), [board, loaded]);
  const totals = useMemo(() => statusTotals(board), [board]);
  const base = useMemo(() => toView({ ...board, tasks: merged.tasks }), [board, merged]);
  const [view, apply] = useOptimistic(base, reduce);
  const [drag, setDrag] = useState<{ activeId: UniqueIdentifier; columns: Columns } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [toast, setToast] = useState<{ text: string } | null>(null); // a refused move; an object, so a repeat restarts the timer
  useEffect(() => {
    if (!toast) return;
    const timer = setTimeout(() => setToast(null), 6000);
    return () => clearTimeout(timer);
  }, [toast]);
  const [load, setLoad] = useState<Record<string, ColumnLoad>>({}); // per-column next-page request
  const triageOn = Boolean(board.triage?.enabled);
  const deps = useMemo(() => dependencyIndex(board.deps), [board.deps]);
  const pageOf = (sid: string): PageState => merged.pages[sid] ?? { next_cursor: null, has_more: false };
  const collapsed = useCollapsed(`board-collapsed:${board.project.id}`);
  const collapsedGroups = useCollapsed(`board-group-collapsed:${board.project.id}`); // `${groupBy}:${group key}`
  useLiveBoard(board.project.id, router);

  const pid = board.project.id;
  const openId = openTask && "id" in openTask ? openTask.id : undefined;
  const allColumns = drag?.columns ?? view.columns;
  const unreleased = useMemo(() => unreleasedStatusIds(view.statuses), [view.statuses]);
  // Filters only hide cards; drops still compute after_id from the visible
  // neighbour, which is a valid position in the full column too.
  const columns: Columns = useMemo(
    () =>
      filtering
        ? Object.fromEntries(
            Object.entries(allColumns).map(([sid, ts]) => [
              sid,
              ts.filter((t) => t.id === drag?.activeId || matches(t, filters, undefined, unreleased, board.flags)),
            ]),
          )
        : allColumns,
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [allColumns, params, drag?.activeId, unreleased, board.flags],
  );
  // The server's total, adjusted by optimistic moves in or out of the column.
  const countIn = (cols: Columns, sid: string) => remainingCount(totals[sid] ?? 0, base.columns[sid]?.length ?? 0) + (cols[sid]?.length ?? 0);
  const counts = (sid: string) => countIn(allColumns, sid);
  // Against the WIP limit: archived tasks (shown or not) take no slot.
  const wipIn = (cols: Columns, sid: string) => Math.max(0, countIn(cols, sid) - archivedCount(board, sid));
  // Why task t can't go to column sid; undefined = it can. view.columns, not
  // the drag preview: the dragged card must not count against its own drop.
  const refusal = (t: Pick<Task, "status_id" | "archived_at"> | undefined, sid: string | undefined) => {
    const s = view.statuses.find((x) => x.id === sid);
    if (!t || !s || t.status_id === s.id || t.archived_at) return undefined;
    const n = wipIn(view.columns, s.id);
    return wipFull(s, n) ? wipFullText(s, n) : undefined;
  };
  // null = by status, the normal board. Groups hold the filtered tasks, in board order.
  const groups = useMemo(
    () => (groupBy === "status" ? null : groupTasks(view.statuses.flatMap((s) => columns[s.id] ?? []), groupBy, view.tags)),
    [groupBy, view.statuses, view.tags, columns],
  );

  // ---- multi-select: only cards on screen stay selected (filters, refetch, collapse, list view)
  const [selected, setSelected] = useState<string[]>([]);
  const anchor = useRef<string | null>(null); // where a Shift click extends from
  const [bulkPending, startBulk] = useTransition();
  // grouped: the open groups, in screen order (a task in two tag groups counts once)
  const visibleIds = listView
    ? []
    : groups
      ? [...new Set(groups.filter((g) => !collapsedGroups.has(`${groupBy}:${g.key}`)).flatMap((g) => g.tasks.map((t) => t.id)))]
      : view.statuses.filter((s) => !collapsed.has(s.id)).flatMap((s) => (columns[s.id] ?? []).map((t) => t.id));
  const selection = pruneSelection(selected, visibleIds);
  if (selection !== selected) setSelected(selection);
  const selecting = selection.length > 0;

  const select = (id: string, e: { shiftKey: boolean }) => {
    const from = anchor.current;
    anchor.current = id;
    setSelected((s) => (e.shiftKey ? extendSelection(s, visibleIds, from, id) : toggleSelection(s, id)));
  };

  // Esc clears, unless it is busy cancelling a drag or closing a menu or dialog
  // (capture phase: those are still open when we look).
  const dragging = drag !== null;
  useEffect(() => {
    if (!selecting || dragging) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape" && !document.querySelector('[role="menu"],[role="dialog"],[role="alertdialog"]')) setSelected([]);
    };
    window.addEventListener("keydown", onKey, true);
    return () => window.removeEventListener("keydown", onKey, true);
  }, [selecting, dragging]);

  // One request for the whole selection; refresh() then brings the result back.
  const runBulk = (call: () => Promise<Result>, thenClear = false) =>
    startBulk(async () => {
      setError(null);
      const res = await call();
      if (res?.error) return setError(res.error);
      if (thenClear) setSelected([]);
      await resync(null); // bulk moves and archives can reach deeper rows anywhere
    });

  // URL state: ?task opens the sheet (server loads it); filters, view and group are client-only (replaceState).
  // Event handlers only. Reads the live URL: the debounced search calls an older closure,
  // whose `params` would undo a view switch made in the meantime.
  const withParams = (patch: Record<string, string | null | undefined>) => {
    const next = new URLSearchParams(window.location.search);
    for (const [k, v] of Object.entries(patch)) (v ? next.set(k, v) : next.delete(k));
    const qs = next.toString();
    return qs ? `${pathname}?${qs}` : pathname;
  };
  const taskHref = (number: number) => withParams({ task: `${view.project.key}-${number}` });
  const openTaskKey = (t: Pick<Task, "number">) => router.push(taskHref(t.number), { scroll: false });
  const closeTask = () => router.push(withParams({ task: null }), { scroll: false });
  const setFilter = (patch: FilterPatch) => window.history.replaceState(null, "", withParams(patch));
  const setListView = (on: boolean) => window.history.replaceState(null, "", withParams({ view: on ? "list" : null }));
  const setGroup = (by: string) => {
    setDrag(null); // a keyboard drag may still be on; grouping unmounts its DndContext
    window.history.replaceState(null, "", withParams({ group: by === "status" ? null : by }));
  };
  const setArchived = (on: boolean) => {
    fetchedRef.current = { archived: on, cols: {} }; // other cursors: start over
    setFetched(fetchedRef.current);
    setLoad({});
    router.replace(withParams({ archived: on ? "1" : null }), { scroll: false });
  };
  const tags = useMemo(() => Object.fromEntries(view.tags.map((t) => [t.id, t])), [view.tags]);
  const memberById = useMemo(() => Object.fromEntries(members.map((m) => [m.id, m])), [members]);
  const taskById = (id: UniqueIdentifier) => Object.values(columns).flat().find((t) => t.id === id);
  const statusName = (sid: string | undefined) => view.statuses.find((s) => s.id === sid)?.name ?? "column";

  // ---- paging. fetchedRef is the latest copy of `fetched`: code after an
  // await still sees what an earlier await just loaded.
  const fetchedRef = useRef(fetched);
  const heldCols = () => (fetchedRef.current.archived === archived ? fetchedRef.current.cols : NONE);
  const keep = (sid: string, l: Loaded, replace = false) => {
    const cols = heldCols();
    const prev = replace ? undefined : cols[sid];
    const next = prev ? { tasks: mergeTaskPages(prev.tasks, l.tasks), ...applyTaskPage(prev, l) } : l;
    fetchedRef.current = { archived, cols: { ...cols, [sid]: next } };
    setFetched(fetchedRef.current);
  };

  // Pages from cursor `start` (null = the first) until the column ends or,
  // with `until`, until a page reaches that position.
  const fetchPages = async (sid: string, start: string | null, until?: string): Promise<Loaded | { error: string }> => {
    let tasks: Task[] = [];
    let state: PageState = { next_cursor: start, has_more: true };
    while (state.has_more) {
      const page = await loadTaskPage(pid, sid, state.next_cursor, { limit: PAGE_LIMIT, archived });
      if ("error" in page) return page;
      tasks = mergeTaskPages(tasks, page.tasks);
      state = applyTaskPage(state, page);
      const last = page.tasks.at(-1)?.position;
      if (!last || !state.next_cursor || (until !== undefined && last >= until)) break;
    }
    return { tasks, ...state };
  };

  // One page request per column at a time; undefined = one was already out.
  // A ref, not state: the scroll observer can fire again before state lands.
  const busy = useRef(new Set<string>());
  const withPaging = async <T,>(sid: string, run: () => Promise<T>): Promise<T | undefined> => {
    if (busy.current.has(sid)) return undefined;
    busy.current.add(sid);
    try {
      return await run();
    } finally {
      busy.current.delete(sid);
    }
  };
  const setColLoad = (sid: string, l: ColumnLoad) => setLoad((m) => ({ ...m, [sid]: l }));
  const FAILED = { error: "The server had a problem. Try again." };

  // Next page of one column. A failed page doesn't advance the cursor, so
  // Retry asks for the same one again.
  const loadMore = (sid: string) =>
    withPaging(sid, async () => {
      const cursor = pageOf(sid).next_cursor;
      if (!pageOf(sid).has_more || !cursor) return;
      setColLoad(sid, { state: "loading", cursor });
      const page = await loadTaskPage(pid, sid, cursor, { archived }).catch(() => FAILED);
      if ("error" in page) return setColLoad(sid, { state: "error", cursor, error: page.error });
      keep(sid, page);
      setColLoad(sid, { state: "idle", cursor, loaded: true });
    });

  // The whole column, its remaining pages loaded first (server order). null = failed.
  const loadRest = (sid: string): Promise<Task[] | null | undefined> =>
    withPaging(sid, async () => {
      const s = pageOf(sid);
      if (!s.has_more) return view.columns[sid] ?? [];
      setColLoad(sid, { state: "loading", cursor: s.next_cursor });
      const rest = await fetchPages(sid, s.next_cursor).catch(() => FAILED);
      if ("error" in rest) {
        setError(rest.error);
        setColLoad(sid, { state: "error", cursor: s.next_cursor, error: rest.error });
        return null;
      }
      keep(sid, rest);
      setColLoad(sid, { state: "idle", cursor: s.next_cursor, loaded: true });
      return mergeTaskPages(base.columns[sid] ?? [], rest.tasks);
    });

  // "Needs attention" must list every flagged task, also ones past a column's
  // loaded pages. A failed column waits for its Retry.
  useEffect(() => {
    if (!filters.attention) return;
    for (const sid of unloadedFlagColumns(board.flags, merged.tasks)) {
      if (pageOf(sid).has_more && load[sid]?.state !== "error") void loadRest(sid);
    }
  }, [filters.attention, board.flags, merged]); // eslint-disable-line react-hooks/exhaustive-deps

  // After our own write, re-read the deeper rows of the columns it touched
  // (null = every column), as deep as they were loaded: the refreshed first
  // page can't show a card that landed further down, or drop one that left.
  // Changes from elsewhere only re-merge the first page (mergeLoaded).
  const resync = async (sids: (string | undefined)[] | null) => {
    const cols = heldCols();
    for (const sid of new Set(sids ?? Object.keys(cols))) {
      const held = sid ? cols[sid] : undefined;
      if (!sid || !held?.tasks.length) continue;
      // A rejected call (network drop, deploy) skips the column: it keeps
      // what it holds until the next refresh.
      const rows = await fetchPages(sid, null, held.has_more ? held.tasks.at(-1)!.position : undefined).catch(
        () => FAILED,
      );
      if (!("error" in rows)) keep(sid, rows, true);
    }
  };

  const mutate = (action: Action, call: () => Promise<Result>, sync: (string | undefined)[] | null = []) =>
    startTransition(async () => {
      setError(null);
      apply(action);
      const res: Result = await call().catch(() => FAILED);
      if (res?.error) setError(res.error);
      else await resync(sync);
    });

  const queueTriage = (call: () => Promise<Result>, empty: string) =>
    startTransition(async () => {
      setError(null);
      setNotice(null);
      const res = await call();
      if (res?.error) setError(res.error);
      else setNotice(res?.queued ? `${res.queued} ${res.queued === 1 ? "task" : "tasks"} queued for triage.` : empty);
    });

  // The task as it is on the board, without the drag preview.
  const settled = (id: UniqueIdentifier) => Object.values(view.columns).flat().find((t) => t.id === id);
  const move = (taskId: string, statusId: string, afterId: string | null) => {
    const refused = refusal(settled(taskId), statusId);
    if (refused) return setToast({ text: refused });
    mutate({ type: "move", taskId, statusId, afterId }, () => moveTask(pid, taskId, statusId, afterId), [
      findColumn(view.columns, taskId),
      statusId,
    ]);
  };
  // The loaded last row isn't the end of a column with more pages: load the
  // rest first (board.md ADR-B08). Fully loaded columns move at once.
  const moveToEnd = async (taskId: string, statusId: string) => {
    const rows = pageOf(statusId).has_more ? await loadRest(statusId) : (view.columns[statusId] ?? []);
    if (rows) move(taskId, statusId, endAfterId(rows, taskId));
  };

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
  const collision: CollisionDetection = (args) => {
    const isColumnDrag = isCol(args.active.id);
    const droppableContainers = args.droppableContainers.filter((c) => !isColumnDrag || isCol(c.id));
    return (isColumnDrag ? closestCenter : closestCorners)({ ...args, droppableContainers });
  };

  const onDragStart = ({ active }: DragStartEvent) => setDrag({ activeId: active.id, columns: view.columns });
  // dnd-kit works on the full columns; `columns` above is only what's rendered.

  // The dragged card is over a column with no room (WIP limit): why it can't land there.
  const dropRefusal = ({ active, over }: Pick<DragOverEvent, "active" | "over">) =>
    over && !isCol(active.id)
      ? refusal(settled(active.id), isCol(over.id) ? sidOf(over.id) : findColumn(allColumns, String(over.id)))
      : undefined;

  const onDragOver = ({ active, over }: DragOverEvent) => {
    if (!over || isCol(active.id)) return;
    // no preview in a full column: the card shows where it would stay
    if (dropRefusal({ active, over })) return setDrag((d) => (d && d.columns !== view.columns ? { ...d, columns: view.columns } : d));
    setDrag((d) => {
      if (!d) return d;
      const from = findColumn(d.columns, String(active.id));
      const to = isCol(over.id) ? sidOf(over.id) : findColumn(d.columns, String(over.id));
      if (!from || !to || from === to) return d;
      const task = d.columns[from].find((t) => t.id === active.id)!;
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

  const onDragEnd = ({ active, over }: DragEndEvent) => {
    const d = drag;
    setDrag(null);
    if (!over || !d) return;

    if (isCol(active.id)) {
      const ids = view.statuses.map((s) => colId(s.id));
      const from = ids.indexOf(String(active.id));
      const to = ids.indexOf(String(over.id));
      if (from < 0 || to < 0 || from === to) return;
      const sid = sidOf(active.id);
      const after = afterIdOf(arrayMove(ids, from, to), String(active.id));
      const afterId = after ? sidOf(after) : null;
      mutate({ type: "moveStatus", statusId: sid, afterId }, () => moveStatus(pid, sid, afterId));
      return;
    }

    const refused = dropRefusal({ active, over });
    if (refused) return setToast({ text: refused });

    const taskId = String(active.id);
    const statusId = findColumn(d.columns, taskId);
    if (!statusId) return;
    let ids = d.columns[statusId].filter((t) => t.id === active.id || !filtering || matches(t, filters, undefined, unreleased, board.flags)).map((t) => t.id);
    const overId = String(over.id);
    if (!isCol(overId) && ids.includes(overId)) ids = arrayMove(ids, ids.indexOf(taskId), ids.indexOf(overId));
    const origin = findColumn(view.columns, taskId);
    const unchanged = origin === statusId && afterIdOf(view.columns[origin].map((t) => t.id), taskId) === afterIdOf(ids, taskId);
    if (unchanged) return;
    const afterId = dropAfterId(ids, taskId, pageOf(statusId), filtering);
    if (afterId !== undefined) move(taskId, statusId, afterId);
    else void moveToEnd(taskId, statusId); // after the last loaded row of a partial column
  };

  const announcements: Announcements = {
    onDragStart: ({ active }) =>
      isCol(active.id)
        ? `Picked up column ${statusName(sidOf(active.id))}.`
        : `Picked up task ${taskById(active.id)?.title}.`,
    onDragOver: ({ active, over }) => {
      if (!over || isCol(active.id)) return undefined;
      const refused = dropRefusal({ active, over });
      if (refused) return `The task can't be dropped here. ${refused}`;
      return `Task is over ${isCol(over.id) ? `column ${statusName(sidOf(over.id))}` : `task ${taskById(over.id)?.title}`}.`;
    },
    onDragEnd: ({ active, over }) =>
      dropRefusal({ active, over })
        ? `Not moved. ${dropRefusal({ active, over })}`
        : over
        ? isCol(active.id)
          ? `Column ${statusName(sidOf(active.id))} dropped.`
          : `Task ${taskById(active.id)?.title} dropped in ${statusName(findColumn(columns, String(active.id)))}.`
        : "Dropped outside the board. Nothing changed.",
    onDragCancel: () => "Drag cancelled. Nothing changed.",
  };

  const activeTask = drag && !isCol(drag.activeId) ? taskById(drag.activeId) : null;
  const activeStatus = drag && isCol(drag.activeId) ? view.statuses.find((s) => colId(s.id) === drag.activeId) : null;

  const cardProps = (t: Task): CardProps => ({
    github: board.github?.[t.id],
    suggestions: board.triage?.tasks?.[t.id],
    blocked: deps[t.id]?.open ?? 0,
    queue: board.ready?.[t.id],
    claim: board.claims?.[t.id],
    prs: board.prs?.[t.id],
    deploys: board.deploys?.[t.id],
    flags: board.flags?.[t.id],
    regressed: board.regressed?.includes(t.id),
    checklist: board.checklist?.[t.id],
    projectKey: view.project.key,
    tags,
    members: memberById,
    statuses: view.statuses,
    noRoom: (sid: string) => Boolean(refusal(t, sid)),
    onMove: (sid: string) => move(t.id, sid, null), // columns read newest first: on top (OSF-101)
    onOpen: () => {
      if (!t.id.startsWith("tmp-")) openTaskKey(t);
    },
    onArchive: () => mutate({ type: "archive", taskId: t.id }, () => archiveTask(pid, t.id), [t.status_id]),
    // "archive" just drops the card from its column
    onDelete: () => mutate({ type: "archive", taskId: t.id }, () => deleteTask(pid, t.id), [t.status_id]),
    // stays on screen (Show archived): a refresh, nothing optimistic
    onRestore: () => runBulk(() => updateTask(pid, t.id, { archived: false })),
    selected: selection.includes(t.id),
    selecting,
    onSelect: (e) => select(t.id, e),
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
          {triageOn && !groups && (
            <Button
              variant="outline"
              size="sm"
              onClick={() => queueTriage(() => triageUntriaged(pid), "Every open task is already triaged.")}
            >
              <SparklesIcon data-icon="inline-start" />
              Triage untriaged
            </Button>
          )}
          <div role="group" aria-label="View" className="flex rounded-lg border p-0.5">
            <Button size="sm" variant={listView ? "ghost" : "secondary"} aria-pressed={!listView} onClick={() => setListView(false)}>
              <Columns3Icon data-icon="inline-start" />
              Board
            </Button>
            <Button size="sm" variant={listView ? "secondary" : "ghost"} aria-pressed={listView} onClick={() => setListView(true)}>
              <ListIcon data-icon="inline-start" />
              List
            </Button>
          </div>
          {!listView && (
            <>
              <Label htmlFor="board-group" className="font-normal text-muted-foreground">
                Group by
              </Label>
              <NativeSelect id="board-group" value={groupBy} onChange={(e) => setGroup(e.target.value)}>
                {Object.entries(GROUP_BY).map(([v, label]) => (
                  <NativeSelectOption key={v} value={v}>
                    {label}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </>
          )}
          <FilterBar
            filters={filters}
            tags={view.tags}
            members={members}
            flagged={Object.keys(board.flags ?? {}).length}
            archived={params.get("archived") === "1"}
            onChange={setFilter}
            onArchived={setArchived}
          />
        </div>
      </div>

      <MainRedBanner repos={board.main_red ?? []} paused={board.main_gate ?? true} />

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

      {listView ? (
        <ListView
          groups={groupByStatus(view, filters, undefined, Object.fromEntries(view.statuses.map((s) => [s.id, counts(s.id)])), board.flags)}
          filtering={filtering}
          label={`${view.project.name} tasks by status`}
          projectKey={view.project.key}
          tags={tags}
          deps={deps}
          prs={board.prs}
          deploys={board.deploys}
          flags={board.flags}
          onOpen={(t) => cardProps(t).onOpen()}
        />
      ) : groups ? (
        <div className={LANES}>
          {groups.map((g) => (
            <GroupColumn
              key={`${groupBy}:${g.key}`}
              group={g}
              collapsed={collapsedGroups.has(`${groupBy}:${g.key}`)}
              onToggleCollapse={() => collapsedGroups.toggle(`${groupBy}:${g.key}`)}
            >
              {g.tasks.map((t) => (
                <StaticTaskCard key={t.id} task={t} {...cardProps(t)} />
              ))}
            </GroupColumn>
          ))}
        </div>
      ) : (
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
          <div className={LANES}>
            <SortableContext items={view.statuses.map((s) => colId(s.id))} strategy={horizontalListSortingStrategy}>
              {view.statuses.map((s, i) => (
                <Column
                  key={s.id}
                  status={s}
                  tasks={columns[s.id] ?? []}
                  total={counts(s.id)}
                  wip={wipIn(allColumns, s.id)}
                  full={wipFull(s, wipIn(view.columns, s.id))}
                  onEdit={() => setEditing(s.id)}
                  collapsed={collapsed.has(s.id)}
                  onToggleCollapse={() => collapsed.toggle(s.id)}
                  isFirst={i === 0}
                  isLast={i === view.statuses.length - 1}
                  page={pageOf(s.id)}
                  load={load[s.id]}
                  onLoadMore={() => void loadMore(s.id)}
                  paused={dragging}
                  onMoveColumn={(dir: number) => {
                    const afterId = moveColumnAfterId(view.statuses.map((x) => x.id), i, dir);
                    mutate({ type: "moveStatus", statusId: s.id, afterId }, () => moveStatus(pid, s.id, afterId));
                  }}
                  onRename={(name: string) =>
                    mutate({ type: "renameStatus", statusId: s.id, name }, () => renameStatus(pid, s.id, name))
                  }
                  onTriage={
                    triageOn && s.category !== "done"
                      ? () => queueTriage(() => triageStatus(pid, s.id), `No open tasks in “${s.name}”.`)
                      : null
                  }
                  onDelete={() =>
                    (columns[s.id] ?? []).length > 0 || counts(s.id) > 0
                      ? setError(`Move the tasks out of “${s.name}” before deleting it.`)
                      : mutate({ type: "deleteStatus", statusId: s.id }, () => deleteStatus(pid, s.id))
                  }
                  onCreate={(title: string) => {
                    const n = wipIn(view.columns, s.id);
                    if (wipFull(s, n)) {
                      setToast({ text: wipFullText(s, n) });
                      return false; // keep what was typed
                    }
                    mutate(
                      {
                        type: "create",
                        // optimistic placeholder until refresh() brings the real row
                        task: { id: tmpId(), status_id: s.id, title, priority: "none", tag_ids: [], assignee_ids: [], number: 0 } as unknown as Task,
                      },
                      () => createTask(pid, s.id, title),
                    );
                  }}
                >
                  {(columns[s.id] ?? []).map((t) => (
                    <SortableTaskCard key={t.id} task={t} {...cardProps(t)} />
                  ))}
                </Column>
              ))}
            </SortableContext>
            <AddColumn
              onAdd={(name: string) =>
                mutate(
                  { type: "addStatus", status: { id: tmpId(), name, color: "#87909e", category: "active" } as Status },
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
      )}

      {selecting && (
        <BulkBar
          count={selection.length}
          statuses={view.statuses}
          tags={view.tags}
          pending={bulkPending}
          onMove={(sid) => runBulk(() => bulkMoveTasks(pid, selection, sid), true)}
          onPriority={(priority) => runBulk(() => bulkSetPriority(pid, selection, priority))}
          onTag={(tagId) => runBulk(() => bulkTagTasks(pid, selection, tagId))}
          onArchive={() => runBulk(() => bulkArchiveTasks(pid, selection), true)}
          canDelete={canBulkDelete(selection, Object.values(view.columns).flat())}
          onDelete={() => runBulk(() => bulkDeleteTasks(pid, selection), true)}
          onClear={() => setSelected([])}
        />
      )}

      <TaskSheet
        open={Boolean(params.get("task"))}
        task={openTask}
        projectId={pid}
        projectKey={view.project.key}
        closeOn={view.project.close_on ?? "merge"}
        statuses={view.statuses}
        tags={view.tags}
        members={members}
        me={me}
        syncedRepos={syncedRepos}
        triageEnabled={triageOn}
        deps={openId ? deps[openId] : undefined}
        queue={openId ? board.ready?.[openId] : undefined}
        prs={openId ? board.prs?.[openId] : undefined}
        allTasks={merged.tasks}
        taskHref={taskHref}
        noRoom={(sid: string) => Boolean(openTask && "id" in openTask && refusal(openTask, sid))}
        onMove={(sid: string) => openId && move(openId, sid, null)}
        onClose={closeTask}
      />
      <StatusDialog
        status={view.statuses.find((s) => s.id === editing) ?? null}
        onClose={() => setEditing(null)}
        onSave={(s: Status, patch: StatusPatch) => {
          setEditing(null);
          mutate({ type: "updateStatus", statusId: s.id, patch }, () => updateStatus(pid, s.id, patch));
        }}
      />
      {/* always mounted, so screen readers hear it; above the bulk bar */}
      <div role="status" className="pointer-events-none fixed inset-x-4 bottom-20 z-50 flex justify-center">
        {toast && (
          <div className="pointer-events-auto flex max-w-md items-center gap-2 rounded-lg border bg-popover p-3 text-sm text-popover-foreground shadow-lg">
            <LockIcon className="size-4 shrink-0" aria-hidden />
            <p>{toast.text}</p>
            <Button variant="ghost" size="icon-xs" aria-label="Dismiss" onClick={() => setToast(null)}>
              <XIcon />
            </Button>
          </div>
        )}
      </div>
    </div>
  );
}

// Up/Down: sortable default. Left/Right with a card: jump to the nearest
// column on that side (sortableKeyboardCoordinates only knows one list).
const boardKeyboardCoordinates: KeyboardCoordinateGetter = (event, args) => {
  const dir = ({ ArrowRight: 1, ArrowLeft: -1 } as Record<string, number>)[event.code];
  const { active, droppableRects, collisionRect } = args.context;
  if (!dir || !active || isCol(active.id) || !collisionRect) return sortableKeyboardCoordinates(event, args);
  const x = collisionRect.left + collisionRect.width / 2;
  let best: { left: number; top: number; width: number } | undefined;
  for (const [id, r] of droppableRects) {
    if (!isCol(id)) continue;
    const cx = r.left + r.width / 2;
    if ((cx - x) * dir > r.width / 2 && (!best || Math.abs(cx - x) < Math.abs(best.left + best.width / 2 - x))) best = r;
  }
  if (!best) return undefined;
  event.preventDefault();
  return { x: best.left + (best.width - collisionRect.width) / 2, y: best.top + 40 };
};

function Column({
  status,
  tasks,
  total,
  wip,
  full,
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
  page,
  load,
  onLoadMore,
  paused,
}: {
  status: Status;
  tasks: Task[];
  total: number; // the server's count, past the loaded pages
  wip: number; // of those, the ones that count against the WIP limit (not archived)
  full: boolean; // the limit is enforced and reached: no more tasks from people
  page: PageState;
  load: ColumnLoad | undefined;
  onLoadMore: () => void;
  paused: boolean; // a drag is on: no auto-loading under it
  onEdit: () => void;
  children: ReactNode;
  collapsed: boolean;
  onToggleCollapse: () => void;
  isFirst: boolean;
  isLast: boolean;
  onMoveColumn: (dir: number) => void;
  onRename: (name: string) => void;
  onDelete: () => void;
  onTriage: (() => void) | null;
  onCreate: (title: string) => void | false; // false = refused
}) {
  const pending = status.id.startsWith("tmp-");
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({
    id: colId(status.id),
    data: { type: "column" },
    disabled: pending,
  });
  const [renaming, setRenaming] = useState(false);
  const over = Boolean(status.wip_limit && wip > status.wip_limit);
  const headingId = `col-${status.id}`;

  // ---- incremental loading: a sentinel near the list's end, plus a button
  const listRef = useRef<HTMLUListElement>(null);
  const sentinelRef = useRef<HTMLLIElement>(null);
  const loadRef = useRef(onLoadMore);
  useEffect(() => {
    loadRef.current = onLoadMore;
  });
  const loading = load?.state === "loading";
  const failed = load?.state === "error";
  const auto = page.has_more && !loading && !failed && !paused && !collapsed;
  // A fresh observer per cursor: it reports the sentinel's current state on
  // observe, so a page too short to scroll still loads the next one.
  useEffect(() => {
    const root = listRef.current;
    const el = sentinelRef.current;
    if (!auto || !root || !el || typeof IntersectionObserver === "undefined") return;
    const io = new IntersectionObserver(
      (es) => {
        if (es.some((e) => e.isIntersecting)) loadRef.current();
      },
      { root, rootMargin: "0px 0px 160px 0px" },
    );
    io.observe(el);
    return () => io.disconnect();
  }, [auto, page.next_cursor]);

  // The button goes once everything is loaded: hand its focus to the first new card.
  const buttonFocused = useRef(false);
  const loadedBefore = useRef(0);
  useEffect(() => {
    if (page.has_more || !buttonFocused.current) return;
    buttonFocused.current = false;
    if (document.activeElement && document.activeElement !== document.body) return;
    const items = listRef.current?.children;
    if (!items?.length) return;
    const li = (items[loadedBefore.current] ?? items[items.length - 1]) as HTMLElement;
    li.querySelector<HTMLElement>('[tabindex="0"], button, a[href]')?.focus();
  }, [page.has_more]);
  const statusText = loadStatusText(status.name, load, page, total);

  return (
    <section
      ref={setNodeRef}
      style={{ transform: CSS.Translate.toString(transform), transition }}
      aria-labelledby={headingId}
      className={cn(
        "flex max-h-full shrink-0 flex-col rounded-xl bg-muted/50",
        collapsed ? "w-11" : "w-72",
        full && "ring-1 ring-foreground/25",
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
          aria-label={`Column ${status.name}${full ? ", full" : ""}`}
        >
          <span className="size-2.5 shrink-0 rounded-full" style={{ backgroundColor: status.color }} aria-hidden />
          {renaming ? (
            <InlineInput
              label="Column name"
              defaultValue={status.name}
              maxLength={50}
              onSubmit={(name: string) => {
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
            {status.wip_limit ? `${wip}/${status.wip_limit}` : total}
            {over && <span className="sr-only"> (over the work-in-progress limit)</span>}
          </span>
          {full && (
            <span title="Full: the work-in-progress limit is enforced">
              <LockIcon className="size-3.5 text-muted-foreground" aria-hidden />
              <span className="sr-only">Full: takes no more tasks</span>
            </span>
          )}
          {!collapsed && <ColumnMarks status={status} />}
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
            <ul
              ref={listRef}
              className="relative flex min-h-12 flex-col gap-2 overflow-y-auto px-2 pb-1"
              aria-label={`${status.name} tasks`}
              aria-busy={loading || undefined}
            >
              {children}
              {page.has_more && <li ref={sentinelRef} aria-hidden className="h-px shrink-0" />}
            </ul>
          </SortableContext>
          {/* always mounted, so screen readers hear each change */}
          <p
            role="status"
            aria-live="polite"
            className={cn("px-3 pt-1 text-xs", failed ? "text-foreground" : "text-muted-foreground", !statusText && "sr-only")}
          >
            {statusText}
          </p>
          {page.has_more && (
            <div className="px-2 pt-1">
              {/* not `disabled` while loading: that would drop keyboard focus */}
              <Button
                variant="ghost"
                size="sm"
                className="w-full text-muted-foreground"
                aria-disabled={loading || undefined}
                aria-label={`${failed ? "Retry loading" : loading ? "Loading more" : "Load more"} ${status.name} tasks`}
                onFocus={() => (buttonFocused.current = true)}
                onBlur={() => (buttonFocused.current = false)}
                onClick={() => {
                  if (loading) return;
                  loadedBefore.current = tasks.length;
                  onLoadMore();
                }}
              >
                {loading ? (
                  <Loader2Icon data-icon="inline-start" className="animate-spin" aria-hidden />
                ) : failed ? (
                  <RotateCcwIcon data-icon="inline-start" aria-hidden />
                ) : null}
                {failed ? "Retry" : loading ? "Loading…" : "Load more"}
              </Button>
            </div>
          )}
          <QuickAdd statusName={status.name} disabled={pending} full={full} onCreate={onCreate} />
        </>
      )}
    </section>
  );
}

// Read-only column of a grouped board (priority or tag): collapse is its only control.
function GroupColumn({
  group,
  collapsed,
  onToggleCollapse,
  children,
}: {
  group: TaskGroup;
  collapsed: boolean;
  onToggleCollapse: () => void;
  children: ReactNode;
}) {
  const headingId = `group-${group.key}`;
  return (
    <section
      aria-labelledby={headingId}
      className={cn("flex max-h-full shrink-0 flex-col rounded-xl bg-muted/50", collapsed ? "w-11" : "w-72")}
    >
      <header className={cn("flex items-center gap-2 p-2 pl-3", collapsed && "flex-col p-1.5")}>
        <div className={cn("flex min-w-0 flex-1 items-center gap-2", collapsed && "flex-col")}>
          {group.color && <span className="size-2.5 shrink-0 rounded-full" style={{ backgroundColor: group.color }} aria-hidden />}
          <h2 id={headingId} className={cn("truncate text-sm font-medium", collapsed && "[writing-mode:vertical-rl]")}>
            {group.label}
          </h2>
          <span className="text-xs text-muted-foreground tabular-nums">{group.tasks.length}</span>
        </div>
        <Button
          variant="ghost"
          size="icon-xs"
          aria-expanded={!collapsed}
          aria-label={`${group.label} tasks`}
          title={collapsed ? "Expand" : "Collapse"}
          onClick={onToggleCollapse}
        >
          {collapsed ? <ChevronsLeftRightIcon /> : <ChevronsRightLeftIcon />}
        </Button>
      </header>
      {!collapsed && (
        <ul className="relative flex min-h-12 flex-col gap-2 overflow-y-auto px-2 pb-2" aria-label={`${group.label} tasks`}>
          {children}
        </ul>
      )}
    </section>
  );
}

// "+ Add task": Enter creates and keeps the input open for the next one.
// A full column has no button; an input already open stays, and refuses.
function QuickAdd({ statusName, disabled, full, onCreate }: { statusName: string; disabled: boolean; full: boolean; onCreate: (title: string) => void | false }) {
  const [open, setOpen] = useState(false);
  if (!open) {
    return (
      <Button
        variant="ghost"
        size="sm"
        className="m-2 mt-1 justify-start text-muted-foreground"
        disabled={disabled || full}
        onClick={() => setOpen(true)}
      >
        {full ? <LockIcon data-icon="inline-start" /> : <PlusIcon data-icon="inline-start" />}
        {full ? "Column is full" : "Add task"}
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

function AddColumn({ onAdd }: { onAdd: (name: string) => void }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="w-72 shrink-0">
      {open ? (
        <InlineInput
          label="New column name"
          placeholder="Column name"
          maxLength={50}
          onSubmit={(name: string) => {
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
function InlineInput({
  label,
  defaultValue = "",
  placeholder,
  maxLength,
  keepOpen,
  onSubmit,
  onCancel,
}: {
  label: string;
  defaultValue?: string;
  placeholder?: string;
  maxLength: number;
  keepOpen?: boolean;
  onSubmit: (value: string) => void | false; // false = refused: the text stays
  onCancel: () => void;
}) {
  const ref = useRef<HTMLInputElement>(null);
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
        if (onSubmit(v) !== false && keepOpen) e.currentTarget.value = "";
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
// A burst of changes is one refresh. The refresh brings fresh first pages
// only; Board re-merges them with the deeper pages it loaded (mergeLoaded),
// so scrolled-in rows survive. The stream goes straight to factory
// through Traefik (cookie auth), not through a server action.
function useLiveBoard(projectId: string, router: { refresh(): void }) {
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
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

// Collapsed columns: per-browser UI state (localStorage, under key), not saved server-side.
function useCollapsed(key: string) {
  const [ids, setIds] = useState(() => new Set<string>());
  useEffect(() => {
    try {
      setIds(new Set(JSON.parse(localStorage.getItem(key) ?? "[]")));
    } catch {}
  }, [key]);
  return {
    has: (id: string) => ids.has(id),
    toggle: (id: string) =>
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
