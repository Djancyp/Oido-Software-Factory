import assert from "node:assert/strict";
import { test } from "node:test";

import { describe, duration, merge, quiet, quote } from "./model.ts";

test("describe", () => {
  assert.equal(describe({ action: "task.move", task_key: "OE-1", detail: { from: "To do", to: "Ready" } }), "moved OE-1 from To do to Ready");
  assert.equal(describe({ action: "agent.claim", task_key: "OE-2", detail: { role: "refine" } }), "took OE-2 to refine");
  assert.equal(describe({ action: "task.update", task_key: "OE-3", detail: { fields: ["archived"], archived: true } }), "archived OE-3");
  assert.equal(describe({ action: "task.delete", task_key: null }), "deleted a deleted task");
  assert.equal(describe({ action: "new.thing" }), "new.thing");
});

test("quote: agent words only", () => {
  assert.equal(quote({ action: "agent.progress", detail: { note: "writing tests" } }), "writing tests");
  assert.equal(quote({ action: "task.create", detail: { title: "x" } }), "");
  assert.equal(quote({ action: "task.comment", detail: { excerpt: "why?" } }), "why?");
});

test("merge: newer on top, no duplicates", () => {
  assert.deepEqual(merge([{ id: 2 }, { id: 1 }], [{ id: 3 }, { id: 2 }]).map((e) => e.id), [3, 2, 1]);
});

test("quiet", () => {
  const now = Date.parse("2026-12-20T12:00:00Z");
  assert.equal(quiet({ lease_until: "2026-12-20T12:05:00Z" }, now), true);
  assert.equal(quiet({ lease_until: "2026-12-20T12:25:00Z" }, now), false);
});

test("duration", () => {
  assert.equal(duration(45), "45 s");
  assert.equal(duration(720), "12 min");
  assert.equal(duration(3600), "1 h");
  assert.equal(duration(11100), "3 h 5 min");
  assert.equal(duration(187200), "2 d 4 h");
});
