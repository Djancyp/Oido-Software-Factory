import type { Usage } from "@/components/factory/activity/model";
import type { TaskFlag } from "@/components/factory/flags";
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
  wip_enforce?: boolean; // the limit holds (board.md "WIP limits"); absent on older servers
  position: string;
  triage_hint: string | null;
  agent_role: AgentRole | null;
  // release lifecycle (board.md ADR-B09/B10); absent on older servers
  on_merge?: boolean; // a merged PR moves its task here (close_on deploy / manual)
  deploy_env?: string | null; // a successful deployment to this environment moves its tasks here
  qa?: boolean; // a task that passes QA moves here (ADR-B12)
};

export type CloseOn = "merge" | "deploy" | "manual";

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
// One edge of board.deps, with what's needed to show it when either task
// isn't loaded (columns are paged). blocker_done: in a done column, the
// server's ready rule.
export type Dependency = {
  task_id: string;
  blocker_id: string;
  blocker_done: boolean;
  blocker_archived: boolean;
  blocker_number: number;
  blocker_title: string;
  task_number: number;
  task_title: string;
};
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
  // why auto-merge holds it (OSF-95); "" = nothing to say (auto-merge off, merged, or PR not open)
  auto_merge_blocker: string;
};

// board.deploys: the newest deploy event of a task per environment (OSF-130).
export type Deploy = { environment: string; state: "success" | "failure"; at: string };

// board.main_red: a repo whose base branch fails CI (pipeline.md ADR-P10); url = the failing run.
export type MainRed = { repo: string; branch: string; sha: string; url: string; since: string };

export type ChecklistCount ={ done: number; total: number };

export type Board = {
  project: { id: string; name: string; key: string; close_on?: CloseOn };
  statuses: Status[];
  tags: Tag[];
  tasks: Task[];
  github: Record<string, IssueLink>; // task id →
  deps: Dependency[];
  ready: Record<string, Ready>; // task id →, agent columns only
  claims: Record<string, Claim>; // task id →
  prs: Record<string, PullRequest[]>; // task id →
  deploys?: Record<string, Deploy[]>; // task id →; absent on older servers
  flags?: Record<string, TaskFlag[]>; // task id →, stuck tasks only; absent on older servers
  checklist: Record<string, ChecklistCount>; // task id →, tasks with items only
  regressed?: string[]; // task ids a still-open regression ticket blames (OSF-135); absent on older servers
  main_gate?: boolean; // code claims pause while main_red isn't empty; absent on older servers
  main_red?: MainRed[];
  triage: { enabled: boolean; tasks: Record<string, number> }; // task id → open suggestions
  // tasks holds the first page of every status (board.md ADR-B08). Absent on older servers.
  task_counts: Record<string, TaskCount>; // status id →
  task_pages: Record<string, PageState>; // status id →
};

export type TaskCount = { total: number; live?: number }; // live: not archived; absent on older servers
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

// assignee: user ids, "none" = unassigned; release: "" | "unreleased" (merged, not released);
// attention: only tasks the watchdog flagged
export type Filters = { q: string; priority: string[]; tag: string[]; assignee: string[]; due: string; release: string; attention: boolean };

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

// ---- WIP limits (board.md "WIP limits")

// Archived tasks in the column's total (0 unless archived ones are shown): they take no slot.
export function archivedCount(board: Partial<Pick<Board, "task_counts">>, statusId: string) {
  const c = board.task_counts?.[statusId];
  return c?.live == null ? 0 : Math.max(0, c.total - c.live);
}

// The column enforces its limit and has no room; count = its tasks, archived ones left out.
export const wipFull = (s: Pick<Status, "wip_limit" | "wip_enforce">, count: number) =>
  Boolean(s.wip_enforce && s.wip_limit && count >= s.wip_limit);

// What the board says when it refuses a task: the toast and the screen-reader announcement.
export const wipFullText = (s: Pick<Status, "name" | "wip_limit">, count: number) =>
  `“${s.name}” is full (${count} of ${s.wip_limit}). Move a task out of it first.`;

export const remainingCount = (total: number, loaded: number) => Math.max(0, (total || 0) - (loaded || 0));

// A column's next-page request: cursor = the page being (or last) requested;
// loaded = a page past the first one arrived.
export type ColumnLoad = { state: "idle" | "loading" | "error"; cursor: string | null; error?: string; loaded?: boolean };

// The column's polite live-region text.
export function loadStatusText(name: string, load: ColumnLoad | undefined, page: PageState, total: number) {
  if (load?.state === "loading") return `Loading more ${name} tasks…`;
  if (load?.state === "error") return `Couldn't load more ${name} tasks. ${load.error ?? ""}`.trim();
  if (load?.loaded && !page.has_more) return `All ${total} ${name} tasks loaded.`;
  return "";
}

// What the client fetched past a column's first page (GET /tasks), and the
// paging state after its last fetch. Kept across router.refresh().
export type Loaded = { tasks: Task[] } & PageState;
export type LoadedColumns = Record<string, Loaded>; // status id →

// A refresh (SSE, focus, after a mutation) brings a fresh first page per
// status; this re-merges it with the deeper rows already loaded instead of
// dropping them. Per status:
// - no more pages: the first page is the whole column, held rows go;
// - held rows at or before the first page's last position that it doesn't
//   have were deleted, archived or moved out: they go too (no ghosts);
// - a row in any fresh first page is fresh truth: its held copy goes, also
//   from other columns; between held copies the newer updated_at wins;
// - with deeper rows left, cursor and has_more stay those of the deepest
//   fetch, so the next scroll doesn't re-fetch pages already held.
// Pure and idempotent: merging the same board twice gives the same result.
export function mergeLoaded(
  board: Pick<Board, "statuses" | "tasks"> & Partial<Pick<Board, "task_pages">>,
  loaded: LoadedColumns,
): { tasks: Task[]; pages: Record<string, PageState> } {
  const fresh = new Map<string, Task[]>();
  for (const t of board.tasks) fresh.set(t.status_id, [...(fresh.get(t.status_id) ?? []), t]);
  const freshIds = new Set(board.tasks.map((t) => t.id));
  const newest = new Map<string, Task>(); // id → winning held copy
  for (const col of Object.values(loaded)) {
    for (const t of col?.tasks ?? []) {
      const had = newest.get(t.id);
      if (!had || time(t.updated_at) > time(had.updated_at)) newest.set(t.id, t);
    }
  }
  const tasks: Task[] = [];
  const pages: Record<string, PageState> = {};
  for (const s of board.statuses) {
    const first = [...(fresh.get(s.id) ?? [])].sort(byPos);
    const page = pageStateOf(board, s.id);
    const held = loaded[s.id];
    const last = first.at(-1)?.position ?? "";
    const deeper =
      page.has_more && held
        ? held.tasks.filter((t) => t.status_id === s.id && !freshIds.has(t.id) && newest.get(t.id) === t && t.position > last)
        : [];
    tasks.push(...mergeTaskPages(deeper, first));
    pages[s.id] = deeper.length ? applyTaskPage(page, held!) : page;
  }
  return { tasks, pages };
}

// The after_id that puts taskId at the very end of a fully loaded column
// (the task itself skipped, it may already be there). null = empty column.
export function endAfterId(column: Pick<Task, "id">[], taskId: string): string | null {
  return column.filter((t) => t.id !== taskId).at(-1)?.id ?? null;
}

// after_id for a card dropped into a column. ids: the column's loaded (or,
// when filtering, visible) ids in on-screen order with the card in place.
// undefined = it lands after the last loaded row of a column with more
// pages: that isn't the column's end, so load the rest and use endAfterId.
// A filtered drop keeps the visible-neighbour rule: the neighbour is a valid
// position in the full column too.
export function dropAfterId(ids: string[], taskId: string, page: PageState, filtered: boolean): string | null | undefined {
  const i = ids.indexOf(taskId);
  if (i >= 0 && i === ids.length - 1 && page.has_more && !filtered) return undefined;
  return afterIdOf(ids, taskId);
}

// after_id that moves status ids[i] dir places left (-1) or right (1).
// Statuses are never paged, so the loaded list is the whole board.
export function moveColumnAfterId(ids: string[], i: number, dir: number): string | null {
  const moved = [...ids];
  const [id] = moved.splice(i, 1);
  moved.splice(Math.max(0, Math.min(moved.length, i + dir)), 0, id);
  return afterIdOf(moved, id);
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
      return { ...view, columns: { ...view.columns, [a.task.status_id]: [a.task, ...(view.columns[a.task.status_id] ?? [])] } };
    case "archive": {
      const from = findColumn(view.columns, a.taskId);
      if (!from) return view;
      return { ...view, columns: { ...view.columns, [from]: view.columns[from].filter((t) => t.id !== a.taskId) } };
    }
    case "addStatus":
      return { ...view, statuses: [...view.statuses, a.status], columns: { ...view.columns, [a.status.id]: [] } };
    case "updateStatus": {
      // like the server: one on_merge column per project, one column per deploy env
      const env = a.patch.deploy_env?.trim().toLowerCase();
      const others = (s: Status): Status => ({
        ...s,
        ...(a.patch.on_merge ? { on_merge: false } : {}),
        ...(a.patch.qa ? { qa: false } : {}),
        ...(env && s.deploy_env?.trim().toLowerCase() === env ? { deploy_env: null } : {}),
      });
      return { ...view, statuses: view.statuses.map((s) => (s.id === a.statusId ? { ...s, ...a.patch } : others(s))) };
    }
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
// which is the order a bulk move puts them on top of the target column in.

// Drops ids no longer on screen (filtered out, archived, deleted). Returns the
// same array when nothing was dropped.
export function pruneSelection(selected: string[], visible: string[]) {
  const on = new Set(visible);
  const kept = selected.filter((id) => on.has(id));
  return kept.length === selected.length ? selected : kept;
}

// Bulk delete takes archived tasks only; an id not loaded counts as not archived.
export const canBulkDelete = (ids: string[], tasks: Pick<Task, "id" | "archived_at">[]) =>
  ids.length > 0 && ids.every((id) => Boolean(tasks.find((t) => t.id === id)?.archived_at));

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

// ---- filters (state lives in the URL: q, priority, tag, assignee, due, release, attention; archived is server-side)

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
    release: RELEASE_FILTERS[get("release")] ? get("release") : "",
    attention: get("attention") === "1",
  };
}

export const hasFilters = (f: Filters) =>
  Boolean(f.q || f.priority.length || f.tag.length || f.assignee.length || f.due || f.release || f.attention);

// Columns with a flagged task that isn't loaded yet: what "Needs attention"
// must page in, or it would hide the very tasks it is for.
export function unloadedFlagColumns(flags: Record<string, TaskFlag[]> | null | undefined, tasks: Pick<Task, "id">[]): string[] {
  const have = new Set(tasks.map((t) => t.id));
  const sids = Object.entries(flags ?? {}).flatMap(([id, fs]) => (have.has(id) || !fs[0]?.status_id ? [] : [fs[0].status_id]));
  return [...new Set(sids)];
}

// ---- release lifecycle (board.md ADR-B09/B10)

export const RELEASE_FILTERS: Record<string, string> = { unreleased: "Merged, not released" };

// Columns holding merged-but-not-released work: active columns from the
// on_merge column on (it included). Without an on_merge column, from the
// first active column that maps a deploy environment. Neither: none.
export function unreleasedStatusIds(statuses: Pick<Status, "id" | "position" | "category" | "on_merge" | "deploy_env">[]) {
  const sorted = [...statuses].sort(byPos);
  const active = sorted.filter((s) => s.category === "active");
  const start = active.find((s) => s.on_merge) ?? active.find((s) => s.deploy_env);
  return new Set(start ? active.filter((s) => s.position >= start.position).map((s) => s.id) : []);
}

// What a person can do with a task in this column (factory api/qa.go placeOf):
// null = it isn't merged yet, or already done. passTo: the column a QA pass
// moves it to (the qa column, else the next active one; undefined = it stays).
export type ReleaseStep = { canPass: boolean; passTo?: string; canRelease: boolean };

export function releaseStep(
  statuses: Pick<Status, "id" | "position" | "category" | "on_merge" | "deploy_env" | "qa">[],
  statusId: string,
  closeOn: CloseOn,
): ReleaseStep | null {
  if (!unreleasedStatusIds(statuses).has(statusId)) return null;
  const active = [...statuses].sort(byPos).filter((s) => s.category === "active");
  const at = active.findIndex((s) => s.id === statusId);
  const qa = active.findIndex((s) => s.qa);
  const passTo = (qa < 0 ? active[at + 1] : qa > at ? active[qa] : undefined)?.id;
  return { canPass: qa < 0 || qa > at, passTo, canRelease: !passTo && closeOn !== "merge" };
}

export type ReleaseChip = {
  kind: "pr_open" | "merged" | "released" | "deployed" | "deploy_failed";
  label: string; // what the card shows
  title: string; // the longer text (tooltip, screen readers)
};

// "production" / "prod" → "prod"; other environments by their own name.
export const envLabel = (env: string) => (/^prod(uction)?$/i.test(env.trim()) ? "prod" : env.trim().toLowerCase());

const isProd = (env: string) => envLabel(env) === "prod";

// A task's release chips, from its PRs and the newest deploy event per
// environment: PR open, else merged (released once the task is in a done
// column), then one "<env> ✓" per environment whose last deploy succeeded,
// prod last, then "deploy failed" when any environment's last deploy failed.
// An open PR wins over a merged one: there is still work in review.
export function releaseChips(
  prs: Pick<PullRequest, "state">[] | null | undefined,
  deploys: Deploy[] | null | undefined,
  done = false,
): ReleaseChip[] {
  const chips: ReleaseChip[] = [];
  if (prs?.some((p) => p.state === "open")) chips.push({ kind: "pr_open", label: "PR open", title: "Pull request open" });
  else if (prs?.some((p) => p.state === "merged")) {
    chips.push(
      done
        ? { kind: "released", label: "released", title: "Merged and released" }
        : { kind: "merged", label: "merged", title: "Merged, not released yet" },
    );
  }
  const latest = new Map<string, Deploy>(); // env label → newest
  for (const d of deploys ?? []) {
    const k = envLabel(d.environment);
    if (!k) continue;
    const had = latest.get(k);
    if (!had || time(d.at) >= time(had.at)) latest.set(k, d);
  }
  const envs = [...latest.keys()].sort((a, b) => Number(isProd(a)) - Number(isProd(b)) || (a < b ? -1 : a > b ? 1 : 0));
  for (const k of envs) {
    if (latest.get(k)!.state === "success") chips.push({ kind: "deployed", label: `${k} ✓`, title: `Deployed to ${latest.get(k)!.environment}` });
  }
  const failed = envs.filter((k) => latest.get(k)!.state === "failure");
  if (failed.length) {
    chips.push({ kind: "deploy_failed", label: "deploy failed", title: `Last deploy failed: ${failed.map((k) => latest.get(k)!.environment).join(", ")}` });
  }
  return chips;
}

// today: YYYY-MM-DD (UTC, like due_at dates). unreleased: unreleasedStatusIds
// of the board, needed by the release filter; flags: board.flags, needed by the
// attention filter (without them nothing matches those filters).
export function matches(
  task: Pick<Task, "title" | "number" | "priority" | "tag_ids" | "due_at"> & Partial<Pick<Task, "id" | "completed_at" | "assignee_ids" | "status_id">>,
  f: Filters,
  today = new Date().toISOString().slice(0, 10),
  unreleased?: Set<string>,
  flags?: Record<string, TaskFlag[]>) {
  if (f.attention && !(task.id && flags?.[task.id]?.length)) return false;
  if (f.release === "unreleased" && !(task.status_id && unreleased?.has(task.status_id))) return false;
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
// totals: the column's server count (status id →, board.md ADR-B08); a column
// missing from it, or fewer than loaded, counts its loaded rows.
export function groupByStatus(
  view: Pick<View, "statuses" | "columns">,
  f: Filters,
  today?: string,
  totals?: Record<string, number>,
  flags?: Record<string, TaskFlag[]>,
): StatusGroup[] {
  const unreleased = unreleasedStatusIds(view.statuses);
  return view.statuses.map((status) => {
    const all = view.columns[status.id] ?? [];
    return { status, tasks: all.filter((t) => matches(t, f, today, unreleased, flags)), total: Math.max(all.length, totals?.[status.id] ?? 0) };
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

// task id → its blockers and the tasks it blocks, with a ref (number, title,
// done) for each, and open = blockers not done. Done comes from the edge, not
// from the loaded tasks: a column's later pages aren't loaded (OSF-91).
export function dependencyIndex(deps: Dependency[] | null | undefined) {
  const idx: Record<string, DepInfo> = {};
  const at = (id: string) => (idx[id] ??= { blockers: [], blocks: [], open: 0, refs: {} });
  for (const d of deps ?? []) {
    const t = at(d.task_id);
    t.blockers.push(d.blocker_id);
    t.refs[d.blocker_id] = { number: d.blocker_number, title: d.blocker_title, done: d.blocker_done, archived: d.blocker_archived };
    if (!d.blocker_done) t.open++;
    const b = at(d.blocker_id);
    b.blocks.push(d.task_id);
    b.refs[d.task_id] = { number: d.task_number, title: d.task_title, done: false, archived: false };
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
  main_red: "main is red",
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

// done/archived are known for blockers only; a blocked task's ref has both false.
export type DepRef = { number: number; title: string; done: boolean; archived: boolean };
export type DepInfo = { blockers: string[]; blocks: string[]; open: number; refs: Record<string, DepRef> };

export type TriageAction = { kind: string; target_id?: string; value: string; from?: string; p: number; state: string };

// GET /projects/{id}/tasks/{tid}/triage.
export type TaskTriage = {
  run: { id: string; model: string; created_at: string; undone_at: string | null; applied: TriageAction[] | null; suggested: TriageAction[] | null } | null;
  job: { attempts: number; error: string; gave_up: boolean } | null;
  // Jev's shadow check of the refinement (OSF-119): shown, never acted on.
  refine_check: { model: string; created_at: string; spec_addresses_ticket: number; acceptance_observable: number; no_scope_creep: number; touches_sensitive: number | null } | null;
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
  release?: { id: string; sha: string; deployed_at: string }; // the first production release that had it
  acceptance?: AcceptanceItem[]; // the refiner's done criteria; absent = none
};

export type AcceptanceItem = { ord: number; text: string; done: boolean };

export function unpredicted(touches: string[] | null | undefined, events: Pick<AgentEvent, "kind" | "detail">[] | null | undefined) {
  const done = (events ?? []).find((e) => e.kind === "complete" && e.detail?.role === "code" && e.detail?.touched?.length);
  if (!touches?.length || !done) return null;
  const touched = done.detail!.touched!;
  return { touched, extra: touched.filter((f) => !touches.some((p) => inside(f.replace(/^\.\//, ""), p))) };
}
