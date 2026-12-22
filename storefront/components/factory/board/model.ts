import type { Usage } from "@/components/factory/activity/model";
import type { AgentClient, Attachment, ChecklistItem } from "@/lib/types";

// Pure board state: server payload → ordered view, and the optimistic
// reducer. Positions compare bytewise, like the DB's COLLATE "C".

// ---- GET /projects/{id}/board (factory api/board.go getBoard)

export type Priority = "urgent" | "high" | "normal" | "low" | "none";
export type StatusCategory = "todo" | "active" | "done";
export type AgentRole = "refine" | "code";

export type Status = {
  id: string;
  project_id: string;
  name: string;
  color: string;
  category: StatusCategory;
  wip_limit: number | null;
  position: string;
  triage_hint: string | null;
  agent_role: AgentRole | null;
};

export type Tag = { id: string; project_id: string; name: string; color: string; triage_hint: string | null };

export type Task = {
  id: string;
  number: number;
  status_id: string;
  position: string;
  title: string;
  priority: Priority;
  actionable: boolean | null;
  blast_radius: "low" | "medium" | "high" | null;
  awaiting_approval: boolean;
  start_at: string | null; // YYYY-MM-DD
  due_at: string | null; // YYYY-MM-DD
  estimate_min: number | null;
  archived_at: string | null;
  completed_at: string | null; // "pending" while an optimistic move to done is in flight
  created_at: string;
  updated_at: string;
  tag_ids: string[];
  assignee_ids: string[]; // member user ids
  parent_id: string | null;
  subtask_total: number;
  subtask_done: number;
};

export type Subtask = {
  id: string;
  number: number;
  title: string;
  status_id: string;
  completed_at: string | null;
};

export type ParentRef = { number: number; title: string };

export type IssueLink = { repo: string; number: number; url: string; push_error?: string };
export type Dependency = { task_id: string; blocker_id: string };
export type Ready = { role: AgentRole; rank: number; reasons: string[] | null };
export type Claim = {
  agent: string;
  user: string;
  role: AgentRole;
  lease_until: string;
  claimed_at: string;
  client: AgentClient | null; // as the agent reports itself; unverified
  note: string;
  note_at: string | null;
};
export type PullRequest = {
  task_id: string;
  number: number;
  title: string;
  url: string;
  state: string;
  review_state: string;
  // CI on the newest push (pipeline.md section 5): success | failure | pending, "" = no runs.
  checks: string; // every check, "other" ones included
  static_checks: string; // lint, typecheck, SAST
  static_url: string; // the worst static run
  dynamic_checks: string; // tests, coverage, DAST
  dynamic_url: string;
};

export type ChecklistCount = { done: number; total: number };

export type Board = {
  project: { id: string; name: string; key: string };
  statuses: Status[];
  tags: Tag[];
  tasks: Task[];
  github: Record<string, IssueLink>; // task id →
  deps: Dependency[];
  ready: Record<string, Ready>; // task id →, agent columns only
  claims: Record<string, Claim>; // task id →
  prs: Record<string, PullRequest[]>; // task id →
  checklist: Record<string, ChecklistCount>; // task id →, tasks with items only
  triage: { enabled: boolean; tasks: Record<string, number> }; // task id → open suggestions
  // tasks holds the first page of every status (board.md ADR-B08). Absent on older servers.
  task_counts: Record<string, TaskCount>; // status id →
  task_pages: Record<string, PageState>; // status id →
};

export type TaskCount = { total: number };
export type PageState = { next_cursor: string | null; has_more: boolean }; // next_cursor is opaque

// GET /projects/{id}/tasks?status_id=&cursor=&limit=&archived=: one status' next page.
export type TaskPage = { tasks: Task[] } & PageState;

// GET /projects/{id}/ready .tasks (factory internal/queue Entry); rank absent = held back.
export type QueueEntry = {
  id: string;
  number: number;
  title: string;
  priority: Priority;
  role: AgentRole;
  rank?: number;
  reasons: string[] | null;
};

export type Columns = Record<string, Task[]>; // status id → ordered tasks
export type View = Pick<Board, "project" | "statuses" | "tags"> & { columns: Columns };

export type Action =
  | { type: "move"; taskId: string; statusId: string; afterId: string | null }
  | { type: "create"; task: Task }
  | { type: "archive"; taskId: string }
  | { type: "addStatus"; status: Status }
  | { type: "updateStatus"; statusId: string; patch: Partial<Status> }
  | { type: "renameStatus"; statusId: string; name: string }
  | { type: "moveStatus"; statusId: string; afterId: string | null }
  | { type: "deleteStatus"; statusId: string };

export type Filters = { q: string; priority: string[]; tag: string[]; assignee: string[]; due: string }; // assignee: user ids, "none" = unassigned

export const PRIORITY: Record<string, { label: string; className: string }> = {
  urgent: { label: "Urgent", className: "text-destructive" },
  high: { label: "High", className: "text-orange-500" },
  normal: { label: "Normal", className: "text-blue-500" },
  low: { label: "Low", className: "text-muted-foreground" },
};

// Every priority value in order, "none" (which cards don't show) included.
export const PRIORITY_LABELS: Record<string, string> = {
  ...Object.fromEntries(Object.entries(PRIORITY).map(([k, v]) => [k, v.label])),
  none: "No priority",
};

const byPos =(a: { position: string }, b: { position: string }) => (a.position < b.position ? -1 : a.position > b.position ? 1 : 0);

export function toView(board: Pick<Board, "project" | "statuses" | "tags" | "tasks">): View {
  const statuses = [...board.statuses].sort(byPos);
  const columns: Columns = Object.fromEntries(statuses.map((s) => [s.id, []]));
  for (const t of [...board.tasks].sort(byPos)) columns[t.status_id]?.push(t);
  return { project: board.project, statuses, columns, tags: board.tags };
}

// ---- paged columns (GET /board first pages, then GET /tasks per status)

const time = (s: string | null | undefined) => {
  const n = Date.parse(s ?? "");
  return Number.isNaN(n) ? -Infinity : n;
};

// Dedupes by id; the row with the later updated_at wins, incoming on a tie.
// Returned in position order (bytewise). The cursor is a position key, so a
// column rebalance between pages can skip rows; this only handles duplicates.
export function mergeTaskPages(current: Task[], incoming: Task[]): Task[] {
  const byId = new Map<string, Task>();
  for (const t of current) byId.set(t.id, t);
  for (const t of incoming) {
    const had = byId.get(t.id);
    if (!had || time(t.updated_at) >= time(had.updated_at)) byId.set(t.id, t);
  }
  return [...byId.values()].sort(byPos);
}

const NO_PAGE: PageState = { next_cursor: null, has_more: false };

// A status missing from task_pages (older servers) has nothing more to load.
export function pageStateOf(board: Partial<Pick<Board, "task_pages">>, statusId: string): PageState {
  const s = board.task_pages?.[statusId];
  return s ? { next_cursor: s.next_cursor ?? null, has_more: Boolean(s.has_more) } : NO_PAGE;
}

// The column's paging state after a page arrived.
export function applyTaskPage(_state: PageState, page: Pick<TaskPage, "next_cursor" | "has_more">): PageState {
  return { next_cursor: page.next_cursor ?? null, has_more: Boolean(page.has_more) };
}

// status id → total tasks in the column (server count, not just loaded rows).
export function statusTotals(board: Partial<Pick<Board, "task_counts">>): Record<string, number> {
  return Object.fromEntries(Object.entries(board.task_counts ?? {}).map(([id, c]) => [id, Math.max(0, c?.total ?? 0)]));
}

export const remainingCount = (total: number, loaded: number) => Math.max(0, (total || 0) - (loaded || 0));

// Client-side paging on top of /board's first pages. extra: rows from later
// pages (any status; merged with board.tasks by id, newest wins). pages: a
// column's cursor once it has loaded past the first page. load: per-column
// request state; cursor = the page being (or last) requested.
export type ColumnLoad = { state: "idle" | "loading" | "error"; cursor: string | null; error?: string; loaded?: boolean };
export type Paging = { extra: Task[]; pages: Record<string, PageState>; load: Record<string, ColumnLoad> };
export const NO_PAGING: Paging = { extra: [], pages: {}, load: {} };

export type PagingAction =
  | { type: "start"; statusId: string; cursor: string }
  | { type: "loaded"; statusId: string; cursor: string; page: TaskPage }
  | { type: "failed"; statusId: string; cursor: string; error: string }
  | { type: "moved"; task: Task } // the server's copy after a move
  | { type: "drop"; taskIds: string[] } // archived, deleted
  | { type: "reset"; statusIds: string[] }; // back to the first page from /board

export const pageOf = (paging: Paging, board: Partial<Pick<Board, "task_pages">>, statusId: string) =>
  paging.pages[statusId] ?? pageStateOf(board, statusId);

// The cursor a load would request now; null = nothing to load or already loading.
export function nextCursor(paging: Paging, board: Partial<Pick<Board, "task_pages">>, statusId: string): string | null {
  const page = pageOf(paging, board, statusId);
  if (!page.has_more || !page.next_cursor || paging.load[statusId]?.state === "loading") return null;
  return page.next_cursor;
}

export function reducePaging(p: Paging, a: PagingAction): Paging {
  switch (a.type) {
    case "start": {
      const cur = p.load[a.statusId];
      if (cur?.state === "loading" && cur.cursor === a.cursor) return p;
      return { ...p, load: { ...p.load, [a.statusId]: { ...cur, state: "loading", cursor: a.cursor, error: undefined } } };
    }
    case "loaded":
    case "failed": {
      const cur = p.load[a.statusId];
      if (cur?.state !== "loading" || cur.cursor !== a.cursor) return p; // reset or superseded meanwhile
      if (a.type === "failed") return { ...p, load: { ...p.load, [a.statusId]: { ...cur, state: "error", error: a.error } } };
      const page = applyTaskPage(pageOf(p, {}, a.statusId), a.page);
      // a page row that has since moved elsewhere still merges by id; toView files it by status_id
      return {
        extra: mergeTaskPages(p.extra, a.page.tasks ?? []),
        pages: { ...p.pages, [a.statusId]: page },
        load: { ...p.load, [a.statusId]: { state: "idle", cursor: a.cursor, loaded: true } },
      };
    }
    case "moved": // only kept where the first pages alone could lose it
      if (!p.pages[a.task.status_id] && !p.extra.some((t) => t.id === a.task.id)) return p;
      return { ...p, extra: mergeTaskPages(p.extra, [a.task]) };
    case "drop": {
      const ids = new Set(a.taskIds);
      const extra = p.extra.filter((t) => !ids.has(t.id));
      return extra.length === p.extra.length ? p : { ...p, extra };
    }
    case "reset": {
      const ids = new Set(a.statusIds);
      const pages = Object.fromEntries(Object.entries(p.pages).filter(([k]) => !ids.has(k)));
      const load = Object.fromEntries(Object.entries(p.load).filter(([k]) => !ids.has(k)));
      return { extra: p.extra.filter((t) => !ids.has(t.status_id)), pages, load };
    }
    default:
      return p;
  }
}

// board.tasks plus the later pages, deduped by id.
export const pagedTasks = (boardTasks: Task[], paging: Paging) =>
  paging.extra.length ? mergeTaskPages(boardTasks, paging.extra) : boardTasks;

// The column header count: the server total when it sent one, else what's loaded.
export const columnTotal = (totals: Record<string, number>, statusId: string, loaded: number) =>
  statusId in totals ? Math.max(totals[statusId], 0) : loaded;

// The column's polite live-region text.
export function loadStatusText(name: string, load: ColumnLoad | undefined, page: PageState, total: number) {
  if (load?.state === "loading") return `Loading more ${name} tasks…`;
  if (load?.state === "error") return `Couldn't load more ${name} tasks. ${load.error ?? ""}`.trim();
  if (load?.loaded && !page.has_more) return `All ${total} ${name} tasks loaded.`;
  return "";
}

export function findColumn(columns: Columns, taskId: string) {
  return Object.keys(columns).find((sid) => columns[sid].some((t) => t.id === taskId));
}

// after = id of the item it lands after; null = first.
function insertAfter<T extends { id: string }>(list: T[], item: T, afterId: string | null) {
  const rest = list.filter((x) => x.id !== item.id);
  const i = afterId ? rest.findIndex((x) => x.id === afterId) + 1 : 0;
  return [...rest.slice(0, i), item, ...rest.slice(i)];
}

export function reduce(view: View, a: Action): View {
  switch (a.type) {
    case "move": {
      const from = findColumn(view.columns, a.taskId);
      const status = view.statuses.find((s) => s.id === a.statusId);
      if (!from || !status) return view;
      const task = view.columns[from].find((t) => t.id === a.taskId)!;
      const done = status.category === "done";
      const moved = { ...task, status_id: a.statusId, completed_at: done ? (task.completed_at ?? "pending") : null };
      const columns = { ...view.columns, [from]: view.columns[from].filter((t) => t.id !== a.taskId) };
      columns[a.statusId] = insertAfter(columns[a.statusId], moved, a.afterId);
      return { ...view, columns };
    }
    case "create":
      return { ...view, columns: { ...view.columns, [a.task.status_id]: [...view.columns[a.task.status_id], a.task] } };
    case "archive": {
      const from = findColumn(view.columns, a.taskId);
      if (!from) return view;
      return { ...view, columns: { ...view.columns, [from]: view.columns[from].filter((t) => t.id !== a.taskId) } };
    }
    case "addStatus":
      return { ...view, statuses: [...view.statuses, a.status], columns: { ...view.columns, [a.status.id]: [] } };
    case "updateStatus":
      return { ...view, statuses: view.statuses.map((s) => (s.id === a.statusId ? { ...s, ...a.patch } : s)) };
    case "renameStatus":
      return { ...view, statuses: view.statuses.map((s) => (s.id === a.statusId ? { ...s, name: a.name } : s)) };
    case "moveStatus": {
      const s = view.statuses.find((x) => x.id === a.statusId);
      return s ? { ...view, statuses: insertAfter(view.statuses, s, a.afterId) } : view;
    }
    case "deleteStatus": {
      if (view.columns[a.statusId]?.length) return view; // server answers 409
      const { [a.statusId]: _, ...columns } = view.columns;
      return { ...view, statuses: view.statuses.filter((s) => s.id !== a.statusId), columns };
    }
    default:
      return view;
  }
}

// ---- multi-select (bulk actions). A selection is task ids in the order picked,
// which is the order a bulk move appends them in.

// Drops ids no longer on screen (filtered out, archived, deleted). Returns the
// same array when nothing was dropped.
export function pruneSelection(selected: string[], visible: string[]) {
  const on = new Set(visible);
  const kept = selected.filter((id) => on.has(id));
  return kept.length === selected.length ? selected : kept;
}

export const toggleSelection = (selected: string[], id: string) =>
  selected.includes(id) ? selected.filter((x) => x !== id) : [...selected, id];

// Shift click: adds everything from the anchor to id, in on-screen order.
// No usable anchor: adds just id.
export function extendSelection(selected: string[], visible: string[], anchor: string | null, id: string) {
  const to = visible.indexOf(id);
  const from = anchor ? visible.indexOf(anchor) : -1;
  if (to < 0) return selected;
  const range = from < 0 ? [id] : visible.slice(Math.min(from, to), Math.max(from, to) + 1);
  return [...selected, ...range.filter((x) => !selected.includes(x))];
}

// Where an id sits in an ordered list, as the API wants it.
export const afterIdOf = (ids: string[], id: string) => ids[ids.indexOf(id) - 1] ?? null;

// after_id that moves ids[i] one place up (-1) or down (1); undefined = can't go further.
export function stepAfterId(ids: string[], i: number, dir: -1 | 1): string | null | undefined {
  if (i < 0 || i + dir < 0 || i + dir >= ids.length) return undefined;
  return dir === 1 ? ids[i + 1] : (ids[i - 2] ?? null);
}

export function isOverdue(task: Pick<Task, "due_at"> & Partial<Pick<Task, "completed_at">>, today = new Date().toISOString().slice(0, 10)) {
  return Boolean(task.due_at) && !task.completed_at && task.due_at! < today;
}

// done/total for the card chip and the task sheet; clamped to sane bounds.
export function subtaskProgress(task: { subtask_total?: number | null; subtask_done?: number | null }) {
  const total = Math.max(0, task.subtask_total ?? 0);
  const done = Math.min(total, Math.max(0, task.subtask_done ?? 0));
  return { done, total, label: `${done}/${total}` };
}

// ---- filters (state lives in the URL: q, priority, tag, assignee, due; archived is server-side)

export const DUE_FILTERS: Record<string, string> = { overdue: "Overdue", week: "Due in 7 days", none: "No due date" };

const list = (v: string) => (v ? String(v).split(",").filter(Boolean) : []);

export function parseFilters(params: { get(k: string): string | null }): Filters {
  const get = (k: string) => params.get(k) ?? "";
  return {
    q: get("q").trim().toLowerCase(),
    priority: list(get("priority")),
    tag: list(get("tag")),
    assignee: list(get("assignee")),
    due: DUE_FILTERS[get("due")] ? get("due") : "",
  };
}

export const hasFilters = (f: Filters) => Boolean(f.q || f.priority.length || f.tag.length || f.assignee.length || f.due);

// today: YYYY-MM-DD (UTC, like due_at dates).
export function matches(
  task: Pick<Task, "title" | "number" | "priority" | "tag_ids" | "due_at"> & Partial<Pick<Task, "completed_at" | "assignee_ids">>,
  f: Filters,
  today = new Date().toISOString().slice(0, 10)) {
  if (f.q && !task.title.toLowerCase().includes(f.q) && !String(task.number ?? "").startsWith(f.q.replace(/^.*-/, "")))
    return false;
  if (f.priority.length && !f.priority.includes(task.priority)) return false;
  if (f.tag.length && !f.tag.some((t) => task.tag_ids?.includes(t))) return false;
  if (f.assignee.length) {
    const ids = task.assignee_ids ?? [];
    if (!f.assignee.some((a) => (a === "none" ? !ids.length : ids.includes(a)))) return false;
  }
  if (f.due === "none" && task.due_at) return false;
  if (f.due === "overdue" && !isOverdue(task, today)) return false;
  if (f.due === "week") {
    const end = new Date(Date.parse(`${today}T00:00:00Z`) + 7 * 864e5).toISOString().slice(0, 10);
    if (!task.due_at || task.due_at < today || task.due_at > end) return false;
  }
  return true;
}

// ---- list view (?view=list)

export type StatusGroup = { status: Status; tasks: Task[]; total: number }; // tasks: after filters; total: before

// One group per status, in the view's order; statuses with no (matching) tasks stay as empty groups.
export function groupByStatus(view: Pick<View, "statuses" | "columns">, f: Filters, today?: string): StatusGroup[] {
  return view.statuses.map((status) => {
    const all = view.columns[status.id] ?? [];
    return { status, tasks: all.filter((t) => matches(t, f, today)), total: all.length };
  });
}

// ---- group-by (URL: group; status is the default and has no param)

export const GROUP_BY = { status: "Status", priority: "Priority", tag: "Tag" };
export type GroupBy = keyof typeof GROUP_BY;
export type TaskGroup = { key: string; label: string; color?: string; tasks: Task[] };

export function parseGroup(params: { get(k: string): string | null }): GroupBy {
  const v = params.get("group") ?? "";
  return Object.keys(GROUP_BY).includes(v) ? (v as GroupBy) : "status";
}

// Ordered groups, empty ones included; tasks keep their given order. A task
// with several tags is in each of its tag groups. Status grouping is toView's.
export function groupTasks(tasks: Task[], by: Exclude<GroupBy, "status">, tags: Tag[]): TaskGroup[] {
  if (by === "priority") {
    return Object.entries(PRIORITY_LABELS).map(([key, label]) => ({ key, label, tasks: tasks.filter((t) => t.priority === key) }));
  }
  return [
    ...tags.map((g) => ({ key: g.id, label: g.name, color: g.color, tasks: tasks.filter((t) => t.tag_ids?.includes(g.id)) })),
    { key: "none", label: "No tag", tasks: tasks.filter((t) => !tags.some((g) => t.tag_ids?.includes(g.id))) },
  ];
}

// ---- dependencies (board.deps = [{task_id, blocker_id}])

// task id → { blockers: [id], blocks: [id], open: n }. open counts blockers not
// done; a blocker missing from the payload (archived, hidden) counts as open,
// like the server's ready check (only a done column unblocks).
export function dependencyIndex(deps: Dependency[] | null | undefined, tasks: (Pick<Task, "id"> & Partial<Pick<Task, "completed_at">>)[]) {
  const done = new Map(tasks.map((t) => [t.id, Boolean(t.completed_at)]));
  const idx: Record<string, { blockers: string[]; blocks: string[]; open: number }> = {};
  const at = (id: string) => (idx[id] ??= { blockers: [], blocks: [], open: 0 });
  for (const d of deps ?? []) {
    at(d.task_id).blockers.push(d.blocker_id);
    at(d.blocker_id).blocks.push(d.task_id);
    if (!done.get(d.blocker_id)) at(d.task_id).open++;
  }
  return idx;
}

// ---- agent queue (board.ready = {task id: {role, rank, reasons}}, agent columns only)

export const HOLD_REASONS: Record<string, string> = {
  blocked: "blocked",
  no_priority: "no priority",
  unjudged: "not marked actionable yet",
  not_actionable: "not actionable",
  suggestions: "triage suggestions to review",
  approval: "needs approval",
  overlap: "changes files another agent is working on",
};

export const holdText = (reasons: string[] | null | undefined) => (reasons ?? []).map((r) => HOLD_REASONS[r] ?? r).join(", ");

// ---- refinement vs reality (pipeline.md step 7)

const inside = (path: string, prefix: string) => {
  const p = prefix.replace(/^\.\//, "").replace(/\/$/, "");
  return p !== "" && (path === p || path.startsWith(p + "/"));
};

// Files the last coding agent changed that the refiner's touches didn't
// predict. null when there's nothing to compare (not refined, or no report).
// GET /projects/{id}/tasks/{tid} .agent_events, newest first. detail is free-form per kind.
export type AgentEvent = {
  kind: string;
  agent: string;
  created_at: string;
  detail?: {
    role?: string;
    touched?: string[];
    source?: string;
    reason?: string;
    summary?: string;
    note?: string;
    pr_url?: string;
    branch?: string;
    client?: { osf?: string; runtime?: string; model?: string; host?: string };
    commits?: string[];
    checks?: string[];
    usage?: Usage[]; // osf run hand-backs: one per agent run
  } | null;
};

// GET /projects/{id}/tasks/{tid} .comments, oldest first. body is markdown.
export type Comment = { id: string; author_kind: "user" | "agent"; author_name: string; body: string; created_at: string };

// One triage decision (factory internal/triage Action). p = Jev's probability.
// ?task=KEY on the board: the task, "not found", or nothing open.
export type OpenTask = TaskDetail | { notFound: string } | null;

export type SyncedRepo = { id: number; name: string };

export type DepInfo = { blockers: string[]; blocks: string[]; open: number };

export type TriageAction = { kind: string; target_id?: string; value: string; from?: string; p: number; state: string };

// GET /projects/{id}/tasks/{tid}/triage.
export type TaskTriage = {
  run: { id: string; model: string; created_at: string; undone_at: string | null; applied: TriageAction[] | null; suggested: TriageAction[] | null } | null;
  job: { attempts: number; error: string; gave_up: boolean } | null;
};

// GET /projects/{id}/tasks/{tid} (factory api/board.go taskJSON over store.Task),
// plus the triage the board page adds.
export type TaskDetail = Task & {
  description: string;
  touches: string[] | null;
  refined_at: string | null;
  approval_required: boolean;
  approved_at: string | null;
  github?: IssueLink;
  blocker_ids?: string[];
  agent_events?: AgentEvent[];
  attachments: Attachment[] | null; // null = no file storage
  checklist?: ChecklistItem[];
  comments?: Comment[]; // absent = none
  watcher_ids?: string[];
  triage: TaskTriage | null;
  subtasks?: Subtask[];
  parent?: ParentRef | null;
};

export function unpredicted(touches: string[] | null | undefined, events: Pick<AgentEvent, "kind" | "detail">[] | null | undefined) {
  const done = (events ?? []).find((e) => e.kind === "complete" && e.detail?.role === "code" && e.detail?.touched?.length);
  if (!touches?.length || !done) return null;
  const touched = done.detail!.touched!;
  return { touched, extra: touched.filter((f) => !touches.some((p) => inside(f.replace(/^\.\//, ""), p))) };
}
