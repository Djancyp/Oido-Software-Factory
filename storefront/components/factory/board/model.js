// Pure board state: server payload → ordered view, and the optimistic
// reducer. Positions compare bytewise, like the DB's COLLATE "C".

export const PRIORITY = {
  urgent: { label: "Urgent", className: "text-destructive" },
  high: { label: "High", className: "text-orange-500" },
  normal: { label: "Normal", className: "text-blue-500" },
  low: { label: "Low", className: "text-muted-foreground" },
};

const byPos = (a, b) => (a.position < b.position ? -1 : a.position > b.position ? 1 : 0);

export function toView(board) {
  const statuses = [...board.statuses].sort(byPos);
  const columns = Object.fromEntries(statuses.map((s) => [s.id, []]));
  for (const t of [...board.tasks].sort(byPos)) columns[t.status_id]?.push(t);
  return { project: board.project, statuses, columns, tags: board.tags };
}

export function findColumn(columns, taskId) {
  return Object.keys(columns).find((sid) => columns[sid].some((t) => t.id === taskId));
}

// after = id of the item it lands after; null = first.
function insertAfter(list, item, afterId) {
  const rest = list.filter((x) => x.id !== item.id);
  const i = afterId ? rest.findIndex((x) => x.id === afterId) + 1 : 0;
  return [...rest.slice(0, i), item, ...rest.slice(i)];
}

export function reduce(view, a) {
  switch (a.type) {
    case "move": {
      const from = findColumn(view.columns, a.taskId);
      const status = view.statuses.find((s) => s.id === a.statusId);
      if (!from || !status) return view;
      const task = view.columns[from].find((t) => t.id === a.taskId);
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

// Where an id sits in an ordered list, as the API wants it.
export const afterIdOf = (ids, id) => ids[ids.indexOf(id) - 1] ?? null;

export function isOverdue(task, today = new Date().toISOString().slice(0, 10)) {
  return Boolean(task.due_at) && !task.completed_at && task.due_at < today;
}

// ---- filters (state lives in the URL: q, priority, tag, due; archived is server-side)

export const DUE_FILTERS = { overdue: "Overdue", week: "Due in 7 days", none: "No due date" };

const list = (v) => (v ? String(v).split(",").filter(Boolean) : []);

export function parseFilters(params) {
  const get = (k) => params.get(k) ?? "";
  return {
    q: get("q").trim().toLowerCase(),
    priority: list(get("priority")),
    tag: list(get("tag")),
    due: DUE_FILTERS[get("due")] ? get("due") : "",
  };
}

export const hasFilters = (f) => Boolean(f.q || f.priority.length || f.tag.length || f.due);

// today: YYYY-MM-DD (UTC, like due_at dates).
export function matches(task, f, today = new Date().toISOString().slice(0, 10)) {
  if (f.q && !task.title.toLowerCase().includes(f.q) && !String(task.number ?? "").startsWith(f.q.replace(/^.*-/, "")))
    return false;
  if (f.priority.length && !f.priority.includes(task.priority)) return false;
  if (f.tag.length && !f.tag.some((t) => task.tag_ids?.includes(t))) return false;
  if (f.due === "none" && task.due_at) return false;
  if (f.due === "overdue" && !isOverdue(task, today)) return false;
  if (f.due === "week") {
    const end = new Date(Date.parse(`${today}T00:00:00Z`) + 7 * 864e5).toISOString().slice(0, 10);
    if (!task.due_at || task.due_at < today || task.due_at > end) return false;
  }
  return true;
}

// ---- dependencies (board.deps = [{task_id, blocker_id}])

// task id → { blockers: [id], blocks: [id], open: n }. open counts blockers not
// done; a blocker missing from the payload (archived, hidden) counts as open,
// like the server's ready check (only a done column unblocks).
export function dependencyIndex(deps, tasks) {
  const done = new Map(tasks.map((t) => [t.id, Boolean(t.completed_at)]));
  const idx = {};
  const at = (id) => (idx[id] ??= { blockers: [], blocks: [], open: 0 });
  for (const d of deps ?? []) {
    at(d.task_id).blockers.push(d.blocker_id);
    at(d.blocker_id).blocks.push(d.task_id);
    if (!done.get(d.blocker_id)) at(d.task_id).open++;
  }
  return idx;
}

// ---- agent queue (board.ready = {task id: {role, rank, reasons}}, agent columns only)

export const HOLD_REASONS = {
  blocked: "blocked",
  no_priority: "no priority",
  unjudged: "not marked actionable yet",
  not_actionable: "not actionable",
  suggestions: "triage suggestions to review",
  approval: "needs approval",
  overlap: "changes files another agent is working on",
};

export const holdText = (reasons) => (reasons ?? []).map((r) => HOLD_REASONS[r] ?? r).join(", ");

// ---- refinement vs reality (pipeline.md step 7)

const inside = (path, prefix) => {
  const p = prefix.replace(/^\.\//, "").replace(/\/$/, "");
  return p !== "" && (path === p || path.startsWith(p + "/"));
};

// Files the last coding agent changed that the refiner's touches didn't
// predict. null when there's nothing to compare (not refined, or no report).
export function unpredicted(touches, events) {
  const done = (events ?? []).find((e) => e.kind === "complete" && e.detail?.role === "code" && e.detail?.touched?.length);
  if (!touches?.length || !done) return null;
  const touched = done.detail.touched;
  return { touched, extra: touched.filter((f) => !touches.some((p) => inside(f.replace(/^\.\//, ""), p))) };
}
