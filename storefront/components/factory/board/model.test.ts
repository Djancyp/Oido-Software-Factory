// npm test
import assert from "node:assert/strict";
import { test } from "node:test";

import { afterIdOf, extendSelection, isOverdue, pruneSelection, reduce, subtaskProgress, toggleSelection, toView, unpredicted, type Board, type Status } from "./model.ts";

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

import { groupTasks, hasFilters, matches, parseFilters, parseGroup, stepAfterId, type Tag, type Task, type TaskGroup } from "./model.ts";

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

test("dependencyIndex: open blockers, reverse edges, missing counts as open", async () => {
  const { dependencyIndex } = await import("./model.ts");
  const idx = dependencyIndex(
    [
      { task_id: "a", blocker_id: "b" },
      { task_id: "a", blocker_id: "c" },
      { task_id: "a", blocker_id: "gone" },
    ],
    [{ id: "a" }, { id: "b", completed_at: "x" }, { id: "c" }],
  );
  assert.equal(idx.a.open, 2); // c + gone
  assert.deepEqual(idx.a.blockers, ["b", "c", "gone"]);
  assert.deepEqual(idx.b.blocks, ["a"]);
  assert.equal(idx.b.open, 0);
  assert.equal(dependencyIndex(undefined, []).a, undefined);
});

test("unpredicted: files outside the refiner's touches", () => {
  const ev = (touched: string[]) => [{ kind: "complete", detail: { role: "code", touched } }];
  assert.equal(unpredicted([], ev(["a.js"])), null);
  assert.equal(unpredicted(["src/"], []), null);
  const r = unpredicted(["src/", "cart.js"], ev(["src/a.js", "cart.js", "srcx/b.js", "README.md"]));
  assert.deepEqual(r?.extra, ["srcx/b.js", "README.md"]);
});

// ---- paged columns

import { applyTaskPage, mergeTaskPages, pageStateOf, remainingCount, statusTotals } from "./model.ts";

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

// ---- column paging state (OSF-48)

import { columnTotal, loadStatusText, nextCursor, NO_PAGING, pagedTasks, pageOf, reducePaging, type Paging } from "./model.ts";

const prow = (id: string, status_id: string, position: string, updated_at = "2026-01-01T00:00:00Z") =>
  ({ id, status_id, position, updated_at, title: id }) as unknown as Task;
const pb = { task_pages: { todo: { next_cursor: "c1", has_more: true }, done: { next_cursor: null, has_more: false } } } as unknown as Board;
const page = (tasks: Task[], next_cursor: string | null, has_more: boolean) => ({ tasks, next_cursor, has_more });

test("paging: start, load, advance the cursor; done when has_more is false", () => {
  assert.equal(nextCursor(NO_PAGING, pb, "todo"), "c1");
  assert.equal(nextCursor(NO_PAGING, pb, "done"), null); // nothing more
  assert.equal(nextCursor(NO_PAGING, pb, "gone"), null); // older server
  let p = reducePaging(NO_PAGING, { type: "start", statusId: "todo", cursor: "c1" });
  assert.equal(p.load.todo.state, "loading");
  assert.equal(nextCursor(p, pb, "todo"), null); // no second request while loading
  assert.equal(reducePaging(p, { type: "start", statusId: "todo", cursor: "c1" }), p); // same cursor: no-op
  p = reducePaging(p, { type: "loaded", statusId: "todo", cursor: "c1", page: page([prow("b", "todo", "a2")], "c2", true) });
  assert.deepEqual(p.load.todo, { state: "idle", cursor: "c1", loaded: true });
  assert.deepEqual(pageOf(p, pb, "todo"), { next_cursor: "c2", has_more: true });
  assert.equal(nextCursor(p, pb, "todo"), "c2");
  p = reducePaging(reducePaging(p, { type: "start", statusId: "todo", cursor: "c2" }), {
    type: "loaded", statusId: "todo", cursor: "c2", page: page([prow("c", "todo", "a3")], null, false),
  });
  assert.equal(nextCursor(p, pb, "todo"), null);
  assert.deepEqual(p.extra.map((t) => t.id), ["b", "c"]);
});

test("paging: a failed page keeps its cursor, so retry asks for the same one", () => {
  let p = reducePaging(NO_PAGING, { type: "start", statusId: "todo", cursor: "c1" });
  p = reducePaging(p, { type: "failed", statusId: "todo", cursor: "c1", error: "Boom." });
  assert.deepEqual(p.load.todo, { state: "error", cursor: "c1", error: "Boom." });
  assert.equal(nextCursor(p, pb, "todo"), "c1");
  p = reducePaging(p, { type: "start", statusId: "todo", cursor: "c1" });
  assert.equal(p.load.todo.state, "loading");
  assert.equal(p.load.todo.error, undefined);
});

test("paging: late answers for a cursor no longer loading are ignored", () => {
  const idle = reducePaging(NO_PAGING, { type: "loaded", statusId: "todo", cursor: "c1", page: page([prow("x", "todo", "a1")], "c2", true) });
  assert.equal(idle, NO_PAGING);
  let p = reducePaging(NO_PAGING, { type: "start", statusId: "todo", cursor: "c1" });
  p = reducePaging(p, { type: "reset", statusIds: ["todo"] });
  assert.equal(reducePaging(p, { type: "failed", statusId: "todo", cursor: "c1", error: "x" }), p);
});

test("paging: overlapping pages and first pages add no duplicates, position order", () => {
  const first = [prow("a", "todo", "a1"), prow("b", "todo", "a2")];
  let p = reducePaging(NO_PAGING, { type: "start", statusId: "todo", cursor: "c1" });
  // page 2 overlaps page 1 (b) and is out of order
  p = reducePaging(p, { type: "loaded", statusId: "todo", cursor: "c1", page: page([prow("d", "todo", "a4"), prow("b", "todo", "a2"), prow("c", "todo", "a3")], "c2", true) });
  assert.deepEqual(pagedTasks(first, p).map((t) => t.id), ["a", "b", "c", "d"]);
  // the same page again
  p = reducePaging(reducePaging(p, { type: "start", statusId: "todo", cursor: "c2" }), {
    type: "loaded", statusId: "todo", cursor: "c2", page: page([prow("c", "todo", "a3"), prow("d", "todo", "a4")], null, false),
  });
  assert.deepEqual(pagedTasks(first, p).map((t) => t.id), ["a", "b", "c", "d"]);
  assert.equal(pagedTasks(first, NO_PAGING), first); // nothing loaded: same array
  // a fresher first-page copy (moved elsewhere) beats the stale page copy
  const moved = pagedTasks([prow("d", "done", "a1", "2026-02-01T00:00:00Z")], p).find((t) => t.id === "d")!;
  assert.equal(moved.status_id, "done");
});

test("paging: moved, drop and reset", () => {
  const p: Paging = {
    extra: [prow("b", "todo", "a2"), prow("x", "done", "a9")],
    pages: { todo: { next_cursor: "c2", has_more: true } },
    load: { todo: { state: "idle", cursor: "c1", loaded: true } },
  };
  // into a paged column: kept with the server's position
  const m = reducePaging(p, { type: "moved", task: prow("a", "todo", "a3", "2026-02-01T00:00:00Z") });
  assert.deepEqual(m.extra.map((t) => t.id), ["b", "a", "x"]);
  // a first-page card moved within an unpaged column: left to /board
  assert.equal(reducePaging(p, { type: "moved", task: prow("z", "done", "a1") }), p);
  // a later-page card moved anywhere: updated
  const mx = reducePaging(p, { type: "moved", task: prow("x", "other", "a1", "2026-02-01T00:00:00Z") });
  assert.equal(mx.extra.find((t) => t.id === "x")!.status_id, "other");
  assert.deepEqual(reducePaging(p, { type: "drop", taskIds: ["b"] }).extra.map((t) => t.id), ["x"]);
  assert.equal(reducePaging(p, { type: "drop", taskIds: ["nope"] }), p);
  const r = reducePaging(p, { type: "reset", statusIds: ["todo"] });
  assert.deepEqual(r, { extra: [prow("x", "done", "a9")], pages: {}, load: {} });
  assert.deepEqual(pageOf(r, pb, "todo"), { next_cursor: "c1", has_more: true }); // back to /board's
});

test("columnTotal prefers the server count; loadStatusText per state", () => {
  assert.equal(columnTotal({ todo: 40 }, "todo", 25), 40);
  assert.equal(columnTotal({}, "todo", 25), 25); // older server
  const more = { next_cursor: "c", has_more: true };
  const end = { next_cursor: null, has_more: false };
  assert.equal(loadStatusText("To do", undefined, more, 40), "");
  assert.equal(loadStatusText("To do", undefined, end, 3), ""); // never loaded: nothing to announce
  assert.equal(loadStatusText("To do", { state: "loading", cursor: "c" }, more, 40), "Loading more To do tasks…");
  assert.equal(loadStatusText("To do", { state: "error", cursor: "c", error: "Boom." }, more, 40), "Couldn't load more To do tasks. Boom.");
  assert.equal(loadStatusText("To do", { state: "idle", cursor: "c", loaded: true }, end, 40), "All 40 To do tasks loaded.");
  assert.equal(loadStatusText("To do", { state: "idle", cursor: "c", loaded: true }, more, 40), "");
});
