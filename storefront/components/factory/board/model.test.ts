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
