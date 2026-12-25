// npm test
import assert from "node:assert/strict";
import { test } from "node:test";

import { afterIdOf, canBulkDelete, extendSelection, isOverdue, pruneSelection, reduce, subtaskProgress, toggleSelection, toView, unpredicted, type Board, type Status, type Task } from "./model.ts";

test("bulk delete: only when every selected task is archived", () => {
  const tasks = [
    { id: "a", archived_at: "2026-01-01" },
    { id: "b", archived_at: "2026-01-02" },
    { id: "c", archived_at: null },
  ];
  assert.equal(canBulkDelete(["a", "b"], tasks), true);
  assert.equal(canBulkDelete(["a", "c"], tasks), false);
  assert.equal(canBulkDelete([], tasks), false);
  assert.equal(canBulkDelete(["a", "zz"], tasks), false);
});

test("selection: ids that left the screen are pruned, order kept", () => {
  const sel = ["c", "a", "b"];
  assert.deepEqual(pruneSelection(sel, ["a", "c", "d"]), ["c", "a"]);
  assert.equal(pruneSelection(sel, ["a", "b", "c"]), sel); // unchanged: same array
  assert.deepEqual(pruneSelection(sel, []), []);
});

test("selection: toggle, and shift extends from the anchor either way", () => {
  assert.deepEqual(toggleSelection(["a"], "b"), ["a", "b"]);
  assert.deepEqual(toggleSelection(["a", "b"], "a"), ["b"]);
  const visible = ["a", "b", "c", "d"];
  assert.deepEqual(extendSelection(["b"], visible, "b", "d"), ["b", "c", "d"]);
  assert.deepEqual(extendSelection(["c"], visible, "c", "a"), ["c", "a", "b"]);
  assert.deepEqual(extendSelection([], visible, null, "c"), ["c"]);
  assert.deepEqual(extendSelection(["a"], visible, "gone", "c"), ["a", "c"]);
});

const board = {
  project: { key: "OSF" },
  tags: [],
  statuses: [
    { id: "done", position: "a2", category: "done", name: "Done" },
    { id: "todo", position: "a1", category: "todo", name: "To do" },
  ],
  tasks: [
    { id: "t2", status_id: "todo", position: "a2" },
    { id: "t1", status_id: "todo", position: "a1" },
    { id: "t3", status_id: "done", position: "a1", completed_at: "x" },
  ],
} as unknown as Board; // only the fields the model reads

test("toView orders statuses and tasks by position", () => {
  const v = toView(board);
  assert.deepEqual(v.statuses.map((s) => s.id), ["todo", "done"]);
  assert.deepEqual(v.columns.todo.map((t) => t.id), ["t1", "t2"]);
});

test("move across columns sets completed_at; back clears it", () => {
  let v = reduce(toView(board), { type: "move", taskId: "t1", statusId: "done", afterId: "t3" });
  assert.deepEqual(v.columns.done.map((t) => t.id), ["t3", "t1"]);
  assert.deepEqual(v.columns.todo.map((t) => t.id), ["t2"]);
  assert.ok(v.columns.done[1].completed_at);
  v = reduce(v, { type: "move", taskId: "t1", statusId: "todo", afterId: null });
  assert.deepEqual(v.columns.todo.map((t) => t.id), ["t1", "t2"]);
  assert.equal(v.columns.todo[0].completed_at, null);
});

test("move within a column, and unknown ids are no-ops", () => {
  const v0 = toView(board);
  const v = reduce(v0, { type: "move", taskId: "t1", statusId: "todo", afterId: "t2" });
  assert.deepEqual(v.columns.todo.map((t) => t.id), ["t2", "t1"]);
  assert.equal(reduce(v0, { type: "move", taskId: "nope", statusId: "todo", afterId: null }), v0);
});

test("create puts the new task at the top of its column, like the server does", () => {
  const v = reduce(toView(board), { type: "create", task: { id: "new", status_id: "todo" } as unknown as Task });
  assert.deepEqual(v.columns.todo.map((t) => t.id), ["new", "t1", "t2"]);
  assert.deepEqual(v.columns.done.map((t) => t.id), ["t3"]);
});

test("Done column reads newest first, like the server's keys (OSF-101)", () => {
  // rewrite_task_positions(sid, true) keys: created_at DESC, id DESC → ascending position
  const done = [
    { id: "old", status_id: "done", position: "a0000000003V", created_at: "2026-01-01T00:00:00Z", completed_at: "x" },
    { id: "new", status_id: "done", position: "a0000000001V", created_at: "2026-03-01T00:00:00Z", completed_at: "x" },
    { id: "mid", status_id: "done", position: "a0000000002V", created_at: "2026-02-01T00:00:00Z", completed_at: "x" },
  ];
  const b = { ...board, tasks: [...board.tasks, ...done].filter((t) => t.id !== "t3") } as unknown as Board;
  const v = toView(b);
  assert.deepEqual(v.columns.done.map((t) => t.id), ["new", "mid", "old"]);
  // same order on every load, whatever order the payload lists them in
  assert.deepEqual(toView({ ...b, tasks: [...b.tasks].reverse() }).columns.done.map((t) => t.id), ["new", "mid", "old"]);
  // moving a task into Done (menu, sheet) lands it on top, as the server does
  const moved = reduce(v, { type: "move", taskId: "t1", statusId: "done", afterId: null });
  assert.deepEqual(moved.columns.done.map((t) => t.id), ["t1", "new", "mid", "old"]);
});

test("statuses: add, move, rename, delete only when empty", () => {
  let v = reduce(toView(board), { type: "addStatus", status: { id: "rev", name: "Review" } as Status });
  v = reduce(v, { type: "moveStatus", statusId: "rev", afterId: null });
  assert.deepEqual(v.statuses.map((s) => s.id), ["rev", "todo", "done"]);
  v = reduce(v, { type: "renameStatus", statusId: "rev", name: "QA" });
  assert.equal(v.statuses[0].name, "QA");
  assert.equal(reduce(v, { type: "deleteStatus", statusId: "todo" }), v);
  v = reduce(v, { type: "deleteStatus", statusId: "rev" });
  assert.deepEqual(v.statuses.map((s) => s.id), ["todo", "done"]);
  assert.equal(v.columns.rev, undefined);
});

test("subtaskProgress: done/total label, clamped, zero-safe", () => {
  assert.deepEqual(subtaskProgress({ subtask_total: 3, subtask_done: 1 }), { done: 1, total: 3, label: "1/3" });
  assert.deepEqual(subtaskProgress({ subtask_total: 0, subtask_done: 0 }), { done: 0, total: 0, label: "0/0" });
  assert.deepEqual(subtaskProgress({ subtask_total: 2, subtask_done: 5 }), { done: 2, total: 2, label: "2/2" });
  assert.deepEqual(subtaskProgress({}), { done: 0, total: 0, label: "0/0" });
});

test("afterIdOf and isOverdue", () => {
  assert.equal(afterIdOf(["a", "b", "c"], "a"), null);
  assert.equal(afterIdOf(["a", "b", "c"], "c"), "b");
  assert.equal(isOverdue({ due_at: "2026-01-01" }, "2026-01-02"), true);
  assert.equal(isOverdue({ due_at: "2026-01-01", completed_at: "x" }, "2026-01-02"), false);
  assert.equal(isOverdue({ due_at: null }, "2026-01-02"), false);
});

import { groupTasks, hasFilters, matches, parseFilters, parseGroup, stepAfterId, type Tag, type TaskGroup } from "./model.ts";

test("stepAfterId: one place up or down, undefined at the ends", () => {
  const ids = ["a", "b", "c"];
  assert.equal(stepAfterId(ids, 0, 1), "b");
  assert.equal(stepAfterId(ids, 1, 1), "c");
  assert.equal(stepAfterId(ids, 2, -1), "a");
  assert.equal(stepAfterId(ids, 1, -1), null); // null = first
  assert.equal(stepAfterId(ids, 0, -1), undefined);
  assert.equal(stepAfterId(ids, 2, 1), undefined);
});

test("filters", () => {
  const f = (qs: string) => parseFilters(new URLSearchParams(qs));
  const t = { title: "Fix Login", number: 42, priority: "high" as const, tag_ids: ["bug"], due_at: "2026-01-05" as string | null };
  const today = "2026-01-03";
  assert.equal(matches(t, f(""), today), true);
  assert.equal(matches(t, f("q=login"), today), true);
  assert.equal(matches(t, f("q=osf-42"), today), true);
  assert.equal(matches(t, f("q=nope"), today), false);
  assert.equal(matches(t, f("priority=low,high"), today), true);
  assert.equal(matches(t, f("priority=low"), today), false);
  assert.equal(matches(t, f("tag=x,bug"), today), true);
  assert.equal(matches(t, f("tag=x"), today), false);
  assert.equal(matches(t, f("due=week"), today), true);
  assert.equal(matches(t, f("due=overdue"), today), false);
  assert.equal(matches(t, f("due=overdue"), "2026-01-06"), true);
  assert.equal(matches(t, f("due=none"), today), false);
  assert.equal(matches({ ...t, due_at: null }, f("due=week"), today), false);
  assert.equal(f("due=bogus").due, "");

  const a = { ...t, assignee_ids: ["u1", "u2"] };
  assert.equal(matches(a, f("assignee=u2"), today), true);
  assert.equal(matches(a, f("assignee=u3"), today), false);
  assert.equal(matches(a, f("assignee=none"), today), false);
  assert.equal(matches({ ...t, assignee_ids: [] }, f("assignee=none"), today), true);
  assert.equal(matches({ ...t, assignee_ids: [] }, f("assignee=u3,none"), today), true);
  assert.equal(matches(a, f("assignee=u1&priority=low"), today), false); // composes
  assert.equal(hasFilters(f("assignee=none")), true);
  assert.equal(hasFilters(f("")), false);
});

test("groupByStatus: status and task order, empty statuses, filters", async () => {
  const { groupByStatus } = await import("./model.ts");
  const task = (id: string, status_id: string, position: string, priority: string) => ({ id, status_id, position, priority, title: id, number: 1, tag_ids: [], due_at: null });
  const view = toView({
    ...board,
    statuses: [...board.statuses, { id: "review", position: "a1V", category: "active", name: "Review" }],
    // bytewise: "Zz" < "a0" < "a0V"
    tasks: [task("t3", "todo", "a0V", "low"), task("t2", "todo", "a0", "high"), task("t1", "todo", "Zz", "low"), task("t4", "done", "a0", "high")],
  } as unknown as Board);
  const groups = (qs: string) =>
    groupByStatus(view, parseFilters(new URLSearchParams(qs))).map((g) => [g.status.id, g.tasks.map((t) => t.id), g.total]);
  assert.deepEqual(groups("view=list"), [
    ["todo", ["t1", "t2", "t3"], 3],
    ["review", [], 0],
    ["done", ["t4"], 1],
  ]);
  assert.deepEqual(groups("priority=low"), [
    ["todo", ["t1", "t3"], 3],
    ["review", [], 0],
    ["done", [], 1],
  ]);
  // paged columns: the server count, never below what's loaded
  const paged = groupByStatus(view, parseFilters(new URLSearchParams("")), undefined, { todo: 40, done: 0 });
  assert.deepEqual(paged.map((g) => g.total), [40, 0, 1]);
});

test("parseGroup: known values, anything else is status", () => {
  const g = (qs: string) => parseGroup(new URLSearchParams(qs));
  assert.equal(g("group=priority"), "priority");
  assert.equal(g("group=tag"), "tag");
  for (const qs of ["", "group=status", "group=", "group=bogus", "group=constructor"]) assert.equal(g(qs), "status");
});

test("groupTasks: priority order with empty groups; tags in board order, multi-tag, No tag last", () => {
  const tasks = [
    { id: "a", priority: "none", tag_ids: ["t1", "t2"] },
    { id: "b", priority: "urgent", tag_ids: [] },
    { id: "c", priority: "low", tag_ids: ["t1"] },
    { id: "d", priority: "urgent", tag_ids: ["deleted"] },
  ] as unknown as Task[];
  const tags = [
    { id: "t2", name: "UI", color: "#111" },
    { id: "t3", name: "Unused", color: "#222" },
    { id: "t1", name: "Bug", color: "#333" },
  ] as Tag[];
  const ids = (gs: TaskGroup[]) => gs.map((g) => [g.key, g.tasks.map((t) => t.id)]);

  assert.deepEqual(ids(groupTasks(tasks, "priority", tags)), [
    ["urgent", ["b", "d"]],
    ["high", []],
    ["normal", []],
    ["low", ["c"]],
    ["none", ["a"]],
  ]);
  const byTag = groupTasks(tasks, "tag", tags);
  assert.deepEqual(ids(byTag), [
    ["t2", ["a"]],
    ["t3", []],
    ["t1", ["a", "c"]],
    ["none", ["b", "d"]],
  ]);
  assert.deepEqual(byTag.map((g) => g.label), ["UI", "Unused", "Bug", "No tag"]);
  assert.equal(byTag[0].color, "#111");
  assert.deepEqual(ids(groupTasks(tasks, "tag", [])), [["none", ["a", "b", "c", "d"]]]);
});

test("dependencyIndex: open from the edge's blocker_done, refs for unloaded tasks", async () => {
  const { dependencyIndex } = await import("./model.ts");
  const edge = (blocker_id: string, blocker_done: boolean, blocker_archived = false) => ({
    task_id: "a", blocker_id, blocker_done, blocker_archived,
    blocker_number: blocker_id.length, blocker_title: `t ${blocker_id}`, task_number: 1, task_title: "t a",
  });
  // no tasks loaded at all: done-ness still comes through (OSF-91)
  const idx = dependencyIndex([edge("b", true), edge("cc", false), edge("ddd", false, true)]);
  assert.equal(idx.a.open, 2); // cc + archived-but-not-done ddd, like the server's ready rule
  assert.deepEqual(idx.a.blockers, ["b", "cc", "ddd"]);
  assert.deepEqual(idx.a.refs.b, { number: 1, title: "t b", done: true, archived: false });
  assert.deepEqual(idx.a.refs.ddd, { number: 3, title: "t ddd", done: false, archived: true });
  assert.deepEqual(idx.b.blocks, ["a"]);
  assert.deepEqual(idx.b.refs.a, { number: 1, title: "t a", done: false, archived: false });
  assert.equal(idx.b.open, 0);
  assert.equal(dependencyIndex(undefined).a, undefined);
});

test("unpredicted: files outside the refiner's touches", () => {
  const ev = (touched: string[]) => [{ kind: "complete", detail: { role: "code", touched } }];
  assert.equal(unpredicted([], ev(["a.js"])), null);
  assert.equal(unpredicted(["src/"], []), null);
  const r = unpredicted(["src/", "cart.js"], ev(["src/a.js", "cart.js", "srcx/b.js", "README.md"]));
  assert.deepEqual(r?.extra, ["srcx/b.js", "README.md"]);
});

// ---- paged columns

import { applyTaskPage, archivedCount, mergeTaskPages, pageStateOf, remainingCount, statusTotals, wipFull, wipFullText } from "./model.ts";

const row = (id: string, position: string, updated_at: string, title = id) => ({ id, position, updated_at, title }) as unknown as Task;

test("mergeTaskPages: dedupes by id, freshest wins, position order", () => {
  const current = [row("a", "a1", "2026-01-01T00:00:00Z"), row("b", "a3", "2026-01-02T00:00:00Z", "old b"), row("c", "a5", "2026-01-05T00:00:00Z", "new c")];
  const incoming = [
    row("b", "a3", "2026-01-03T00:00:00Z", "new b"), // newer: wins
    row("c", "a5", "2026-01-04T00:00:00Z", "old c"), // older: loses
    row("d", "a2", "2026-01-01T00:00:00Z"),
    row("e", "B9", "2026-01-01T00:00:00Z"), // bytewise: "B" < "a"
  ];
  const m = mergeTaskPages(current, incoming);
  assert.deepEqual(m.map((t) => t.id), ["e", "a", "d", "b", "c"]);
  assert.equal(m.find((t) => t.id === "b")!.title, "new b");
  assert.equal(m.find((t) => t.id === "c")!.title, "new c");
  assert.deepEqual(mergeTaskPages([], []), []);
});

test("mergeTaskPages: compares instants, not strings; incoming wins a tie", () => {
  // Same instant written two ways, and an offset that string compare gets wrong.
  const tie = mergeTaskPages([row("a", "a1", "2026-01-01T00:00:00Z", "cur")], [row("a", "a1", "2026-01-01T00:00:00.000+00:00", "inc")]);
  assert.equal(tie[0].title, "inc");
  // 10:00+05:00 is 05:00Z, earlier than 06:00Z, though it sorts later as a string.
  const tz = mergeTaskPages([row("a", "a1", "2026-01-01T06:00:00Z", "cur")], [row("a", "a1", "2026-01-01T10:00:00+05:00", "inc")]);
  assert.equal(tz[0].title, "cur");
});

test("pageStateOf defaults for missing statuses; applyTaskPage stores the new cursor", () => {
  const b = { task_pages: { todo: { next_cursor: "YTE=", has_more: true } } } as unknown as Board;
  assert.deepEqual(pageStateOf(b, "todo"), { next_cursor: "YTE=", has_more: true });
  assert.deepEqual(pageStateOf(b, "done"), { next_cursor: null, has_more: false });
  assert.deepEqual(pageStateOf(board, "todo"), { next_cursor: null, has_more: false }); // older server: no task_pages
  const s = pageStateOf(b, "todo");
  assert.deepEqual(applyTaskPage(s, { next_cursor: "YTI=", has_more: true }), { next_cursor: "YTI=", has_more: true });
  assert.deepEqual(applyTaskPage(s, { next_cursor: null, has_more: false }), { next_cursor: null, has_more: false });
  assert.deepEqual(s, { next_cursor: "YTE=", has_more: true }); // pure
});

test("statusTotals and remainingCount", () => {
  const b = { task_counts: { todo: { total: 30 }, done: { total: 0 } } } as unknown as Board;
  assert.deepEqual(statusTotals(b), { todo: 30, done: 0 });
  assert.deepEqual(statusTotals(board), {});
  assert.equal(remainingCount(30, 25), 5);
  assert.equal(remainingCount(25, 25), 0);
  assert.equal(remainingCount(20, 25), 0); // clamped: loaded can run ahead of a stale count
});

test("wipFull: only an enforced limit locks a column; archived tasks take no slot", () => {
  assert.equal(wipFull({ wip_limit: 2, wip_enforce: true }, 1), false);
  assert.equal(wipFull({ wip_limit: 2, wip_enforce: true }, 2), true);
  assert.equal(wipFull({ wip_limit: 2, wip_enforce: true }, 3), true); // agents may pass the limit
  assert.equal(wipFull({ wip_limit: 2, wip_enforce: false }, 5), false);
  assert.equal(wipFull({ wip_limit: 2 }, 5), false); // older server
  assert.equal(wipFull({ wip_limit: null, wip_enforce: true }, 5), false);
  const b = { task_counts: { todo: { total: 7, live: 2 }, done: { total: 3 } } } as unknown as Board;
  assert.equal(archivedCount(b, "todo"), 5);
  assert.equal(archivedCount(b, "done"), 0); // older server: no live
  assert.equal(archivedCount(b, "gone"), 0);
  assert.equal(wipFullText({ name: "Review", wip_limit: 2 }, 2), "“Review” is full (2 of 2). Move a task out of it first.");
});

// ---- live merge (SSE refresh) and reorder on partially loaded columns

import { dropAfterId, endAfterId, mergeLoaded, moveColumnAfterId, type LoadedColumns } from "./model.ts";

const T0 = "2026-01-01T00:00:00Z";
const T1 = "2026-01-02T00:00:00Z";
const in_ = (status_id: string, id: string, position: string, updated_at = T0) => ({ ...row(id, position, updated_at), status_id });
const live = (tasks: Task[], task_pages: Board["task_pages"]) =>
  ({ statuses: [{ id: "todo" }, { id: "done" }], tasks, task_pages }) as unknown as Board;
const ids = (ts: Task[], sid: string) => ts.filter((t) => t.status_id === sid).map((t) => t.id);

// todo page 1 = a1..a2 (cursor c1), the client loaded page 2 = a3..a4 (cursor c2), more after.
const page1 = [in_("todo", "p1", "a1"), in_("todo", "p2", "a2")];
const held: LoadedColumns = { todo: { tasks: [in_("todo", "d1", "a3"), in_("todo", "d2", "a4")], next_cursor: "c2", has_more: true } };
const pagesOf = (todo: boolean) => ({ todo: { next_cursor: todo ? "c1" : null, has_more: todo }, done: { next_cursor: null, has_more: false } });

test("mergeLoaded: a fresh first page keeps the deeper pages and their cursor", () => {
  const m = mergeLoaded(live(page1, pagesOf(true)), held);
  assert.deepEqual(ids(m.tasks, "todo"), ["p1", "p2", "d1", "d2"]);
  assert.deepEqual(m.pages.todo, { next_cursor: "c2", has_more: true }); // the deepest fetch, not page 1's c1
  assert.deepEqual(m.pages.done, { next_cursor: null, has_more: false });
  // nothing held: page 1's own state
  assert.deepEqual(mergeLoaded(live(page1, pagesOf(true)), {}).pages.todo, { next_cursor: "c1", has_more: true });
});

test("mergeLoaded: rows the fresh page no longer covers are dropped, no ghosts", () => {
  // p2 was archived, so page 1 now reaches into page 2: d1 slides in, d2 is still deeper.
  const fresh = [in_("todo", "p1", "a1"), in_("todo", "d1", "a3", T1)];
  const m = mergeLoaded(live(fresh, pagesOf(true)), { todo: { ...held.todo, tasks: [in_("todo", "p2", "a2"), ...held.todo.tasks] } });
  assert.deepEqual(ids(m.tasks, "todo"), ["p1", "d1", "d2"]);
  assert.equal(m.tasks.filter((t) => t.id === "d1").length, 1);
  assert.equal(m.tasks.find((t) => t.id === "d1")!.updated_at, T1); // the fresh copy

  // d1 deleted while it sat in the first page's range (page 1 now ends at a3.5): gone.
  const m2 = mergeLoaded(live([in_("todo", "p1", "a1"), in_("todo", "n", "a35")], pagesOf(true)), held);
  assert.deepEqual(ids(m2.tasks, "todo"), ["p1", "n", "d2"]);

  // page 1 is the whole column now: every held row goes, page 1's state wins.
  const m3 = mergeLoaded(live(page1, pagesOf(false)), held);
  assert.deepEqual(ids(m3.tasks, "todo"), ["p1", "p2"]);
  assert.deepEqual(m3.pages.todo, { next_cursor: null, has_more: false });

  // every deeper row went: back to page 1's cursor, so the gap is read again.
  const m4 = mergeLoaded(live([...page1, in_("todo", "d1", "a3"), in_("todo", "d2", "a4")], pagesOf(true)), held);
  assert.deepEqual(m4.pages.todo, { next_cursor: "c1", has_more: true });
});

test("mergeLoaded: a held row that moved to another column's first page appears once", () => {
  const m = mergeLoaded(live([...page1, in_("done", "d1", "a1", T1)], pagesOf(true)), held);
  assert.deepEqual(ids(m.tasks, "todo"), ["p1", "p2", "d2"]);
  assert.deepEqual(ids(m.tasks, "done"), ["d1"]);
  // between two held copies (moved between deeper ranges) the newer one wins
  const two: LoadedColumns = { ...held, done: { tasks: [in_("done", "d2", "b1", T1)], next_cursor: "x", has_more: true } };
  const b = live([...page1, in_("done", "e", "a1")], { ...pagesOf(true), done: { next_cursor: "e", has_more: true } });
  const m2 = mergeLoaded(b, two);
  assert.deepEqual(ids(m2.tasks, "todo"), ["p1", "p2", "d1"]);
  assert.deepEqual(ids(m2.tasks, "done"), ["e", "d2"]);
});

test("mergeLoaded is idempotent (SSE burst plus the open event)", () => {
  const b = live([in_("todo", "p1", "a1"), in_("todo", "d1", "a3", T1)], pagesOf(true));
  const once = mergeLoaded(b, held);
  const again = mergeLoaded(b, { todo: { ...once.pages.todo, tasks: once.tasks.filter((t) => t.status_id === "todo") } });
  assert.deepEqual(again, once);
  assert.deepEqual(mergeLoaded(b, held), once);
});

test("dropAfterId and endAfterId on partially loaded columns", () => {
  const more = { next_cursor: "c", has_more: true };
  const all = { next_cursor: null, has_more: false };
  // after the last loaded row of a column with more pages: not the end, load the rest
  assert.equal(dropAfterId(["a", "b", "x"], "x", more, false), undefined);
  assert.equal(dropAfterId(["x"], "x", more, false), undefined);
  // fully loaded column: as before
  assert.equal(dropAfterId(["a", "b", "x"], "x", all, false), "b");
  // next to a loaded row at the page boundary: the loaded neighbour
  assert.equal(dropAfterId(["a", "x", "b"], "x", more, false), "a");
  assert.equal(dropAfterId(["x", "a"], "x", more, false), null);
  // filtered: the visible-neighbour rule, also at the end
  assert.equal(dropAfterId(["a", "x"], "x", more, true), "a");
  // the true end once every page is loaded; the task itself is skipped
  assert.equal(endAfterId([{ id: "a" }, { id: "b" }], "x"), "b");
  assert.equal(endAfterId([{ id: "a" }, { id: "x" }], "x"), "a");
  assert.equal(endAfterId([], "x"), null);
});

test("moveColumnAfterId: statuses aren't paged, behaviour as before", () => {
  const s = ["a", "b", "c", "d"];
  assert.equal(moveColumnAfterId(s, 1, -1), null); // b to the front
  assert.equal(moveColumnAfterId(s, 1, 1), "c"); // b after c
  assert.equal(moveColumnAfterId(s, 0, 1), "b");
  assert.equal(moveColumnAfterId(s, 3, -1), "b"); // d before c
  assert.deepEqual(s, ["a", "b", "c", "d"]); // pure
});

// ---- column load state (OSF-48)

import { loadStatusText } from "./model.ts";

test("loadStatusText per state", () => {
  const more = { next_cursor: "c", has_more: true };
  const end = { next_cursor: null, has_more: false };
  assert.equal(loadStatusText("To do", undefined, more, 40), "");
  assert.equal(loadStatusText("To do", undefined, end, 3), ""); // never loaded: nothing to announce
  assert.equal(loadStatusText("To do", { state: "loading", cursor: "c" }, more, 40), "Loading more To do tasks…");
  assert.equal(loadStatusText("To do", { state: "error", cursor: "c", error: "Boom." }, more, 40), "Couldn't load more To do tasks. Boom.");
  assert.equal(loadStatusText("To do", { state: "idle", cursor: "c", loaded: true }, end, 40), "All 40 To do tasks loaded.");
  assert.equal(loadStatusText("To do", { state: "idle", cursor: "c", loaded: true }, more, 40), "");
});

import { envLabel, groupByStatus, releaseChips, unreleasedStatusIds, type Deploy } from "./model.ts";

test("releaseChips: PR state, then deploys per environment", () => {
  const labels = (prs: { state: string }[] | undefined, deploys?: Deploy[], done = false) => releaseChips(prs, deploys, done).map((c) => c.label);
  const d = (environment: string, state: Deploy["state"], at: string): Deploy => ({ environment, state, at });
  assert.deepEqual(labels(undefined), []);
  assert.deepEqual(labels([{ state: "closed" }]), []);
  assert.deepEqual(labels([{ state: "open" }]), ["PR open"]);
  assert.deepEqual(labels([{ state: "merged" }, { state: "open" }]), ["PR open"]); // still work in review
  // merged, not deployed: "merged", not done
  assert.deepEqual(releaseChips([{ state: "merged" }], []).map((c) => c.kind), ["merged"]);
  assert.deepEqual(labels([{ state: "merged" }], [], true), ["released"]);
  // one chip per environment, prod last, newest event per environment wins
  const deploys = [
    d("production", "success", "2026-01-03T00:00:00Z"),
    d("staging", "failure", "2026-01-01T00:00:00Z"),
    d("Staging", "success", "2026-01-02T00:00:00Z"),
  ];
  assert.deepEqual(labels([{ state: "merged" }], deploys), ["merged", "staging ✓", "prod ✓"]);
  // a failure after a success: no ✓ for that environment, "deploy failed" instead
  const failed = releaseChips([{ state: "merged" }], [d("staging", "success", "2026-01-01T00:00:00Z"), d("prod", "failure", "2026-01-02T00:00:00Z")]);
  assert.deepEqual(failed.map((c) => c.label), ["merged", "staging ✓", "deploy failed"]);
  assert.equal(failed.at(-1)!.title, "Last deploy failed: prod");
  assert.equal(envLabel(" Production "), "prod");
  assert.equal(envLabel("qa"), "qa");
});

test("filter: merged, not released, round-trips via the URL", () => {
  const statuses = [
    { id: "todo", position: "a0", category: "todo" as const },
    { id: "prog", position: "a1", category: "active" as const },
    { id: "merged", position: "a2", category: "active" as const, on_merge: true },
    { id: "staging", position: "a3", category: "active" as const, deploy_env: "staging" },
    { id: "released", position: "a4", category: "done" as const, deploy_env: "production" },
  ];
  const unreleased = unreleasedStatusIds(statuses);
  assert.deepEqual([...unreleased].sort(), ["merged", "staging"]);
  // no on_merge column: from the first active column with a deploy env
  assert.deepEqual([...unreleasedStatusIds(statuses.map((s) => ({ ...s, on_merge: false })))], ["staging"]);
  assert.equal(unreleasedStatusIds(statuses.slice(0, 2)).size, 0);

  const params = new URLSearchParams("release=unreleased&priority=high");
  const f = parseFilters(params);
  assert.equal(f.release, "unreleased");
  assert.equal(hasFilters(f), true);
  assert.equal(parseFilters(new URLSearchParams("release=bogus")).release, "");
  const t = { title: "Ship it", number: 7, priority: "high" as const, tag_ids: [], due_at: null };
  assert.equal(matches({ ...t, status_id: "merged" }, f, "2026-01-01", unreleased), true);
  assert.equal(matches({ ...t, status_id: "staging" }, f, "2026-01-01", unreleased), true);
  assert.equal(matches({ ...t, status_id: "released" }, f, "2026-01-01", unreleased), false);
  assert.equal(matches({ ...t, status_id: "prog" }, f, "2026-01-01", unreleased), false);
  assert.equal(matches({ ...t, status_id: "merged", priority: "low" }, f, "2026-01-01", unreleased), false); // composes

  // groupByStatus (list view) applies it from the view's own statuses
  const view = toView({
    project: { id: "p", name: "P", key: "OSF" },
    tags: [],
    statuses: statuses.map((s) => ({ ...s, name: s.id })) as unknown as Status[],
    tasks: [
      { ...t, id: "a", status_id: "merged", position: "a0" },
      { ...t, id: "b", status_id: "released", position: "a0" },
    ] as unknown as Task[],
  });
  const groups = groupByStatus(view, parseFilters(new URLSearchParams("release=unreleased")));
  assert.deepEqual(groups.flatMap((g) => g.tasks.map((x) => x.id)), ["a"]);
});

import { unloadedFlagColumns } from "./model.ts";

test("filter: needs attention lists flagged tasks, and names the columns to page in", () => {
  const f = parseFilters(new URLSearchParams("attention=1"));
  assert.equal(f.attention, true);
  assert.equal(hasFilters(f), true);
  assert.equal(parseFilters(new URLSearchParams("attention=x")).attention, false);
  const flag = (status_id: string) => [{ kind: "no_pr" as const, since: "2026-01-01T00:00:00Z", status_id }];
  const flags = { a: flag("prog"), deep: flag("review"), deeper: flag("review") };
  const task = (id: string) => ({ id, title: id, number: 1, priority: "none" as const, tag_ids: [], due_at: null, status_id: "prog", position: id });
  assert.equal(matches(task("a"), f, "2026-01-01", undefined, flags), true);
  assert.equal(matches(task("b"), f, "2026-01-01", undefined, flags), false);
  assert.equal(matches(task("a"), f, "2026-01-01"), false); // an older server sends no flags
  const view = toView({
    project: { id: "p", name: "P", key: "OSF" },
    tags: [],
    statuses: [{ id: "prog", position: "a0", category: "active" }] as unknown as Status[],
    tasks: [task("a"), task("b")] as unknown as Task[],
  });
  assert.deepEqual(groupByStatus(view, f, undefined, undefined, flags).flatMap((g) => g.tasks.map((t) => t.id)), ["a"]);
  assert.deepEqual(unloadedFlagColumns(flags, [task("a"), task("b")]), ["review"]);
  assert.deepEqual(unloadedFlagColumns(undefined, []), []);
});

import { releaseStep } from "./model.ts";

test("releaseStep: QA and release by column", () => {
  const board = (qa: boolean) => [
    { id: "ready", position: "a0", category: "todo" as const },
    { id: "review", position: "a1", category: "active" as const },
    { id: "merged", position: "a2", category: "active" as const, on_merge: true },
    { id: "staging", position: "a3", category: "active" as const },
    { id: "qa", position: "a4", category: "active" as const, qa },
    { id: "released", position: "a5", category: "done" as const },
  ];
  for (const id of ["ready", "review", "released"]) assert.equal(releaseStep(board(true), id, "manual"), null, id);
  assert.deepEqual(releaseStep(board(true), "merged", "manual"), { canPass: true, passTo: "qa", canRelease: false });
  assert.deepEqual(releaseStep(board(true), "qa", "deploy"), { canPass: false, passTo: undefined, canRelease: true });
  assert.equal(releaseStep(board(true), "qa", "merge")!.canRelease, false);
  // no qa column: one active column at a time, released from the last
  assert.deepEqual(releaseStep(board(false), "merged", "manual"), { canPass: true, passTo: "staging", canRelease: false });
  assert.deepEqual(releaseStep(board(false), "qa", "manual"), { canPass: true, passTo: undefined, canRelease: true });
});

test("reduce updateStatus: one on_merge column, one column per env", () => {
  const view = toView({
    project: { id: "p", name: "P", key: "OSF" },
    tags: [],
    statuses: [
      { id: "a", position: "a0", category: "active", on_merge: true, deploy_env: "staging" },
      { id: "b", position: "a1", category: "active", on_merge: false, deploy_env: null },
    ] as unknown as Status[],
    tasks: [],
  });
  const next = reduce(view, { type: "updateStatus", statusId: "b", patch: { on_merge: true, deploy_env: "Staging" } });
  assert.deepEqual(next.statuses.map((s) => [s.id, s.on_merge, s.deploy_env]), [
    ["a", false, null],
    ["b", true, "Staging"],
  ]);
});
