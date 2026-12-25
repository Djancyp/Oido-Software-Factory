import assert from "node:assert/strict";
import { test } from "node:test";

import { activityQuery, describe, duration, merge, quiet, quote, sumUsage, usageLine, usageTotal, type Usage } from "./model.ts";

test("describe", () => {
  assert.equal(describe({ action: "task.move", task_key: "OE-1", detail: { from: "To do", to: "Ready" } }), "moved OE-1 from To do to Ready");
  assert.equal(describe({ action: "agent.claim", task_key: "OE-2", detail: { role: "refine" } }), "took OE-2 to refine");
  assert.equal(describe({ action: "task.update", task_key: "OE-3", detail: { fields: ["archived"], archived: true } }), "archived OE-3");
  assert.equal(describe({ action: "task.delete", task_key: null }), "deleted a deleted task");
  assert.equal(describe({ action: "new.thing" }), "new.thing");
  assert.equal(describe({ action: "deploy.shipped", task_key: "OE-4", detail: { environment: "production", to: "Released" } }), "deployed OE-4 to production; moved it to Released");
  assert.equal(describe({ action: "deploy.failed", task_key: "OE-5", detail: { environment: "staging", state: "failure" } }), "failed to deploy OE-5 to staging (failure)");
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

test("usage: $ only when a price is known, never $0", () => {
  const base = { agent: "claude", input_tokens: 120000, output_tokens: 8000, cache_read_tokens: 95000, cache_write_tokens: 0, duration_ms: 360000, num_turns: 14 };
  const cost: Usage = { ...base, attempt: 2, model: "sonnet", kind: "cost", cost_usd: 0.42 };
  const sub: Usage = { ...base, attempt: 1, kind: "tokens" };
  const none: Usage = { ...base, attempt: 1, kind: "not_metered", input_tokens: 0, output_tokens: 0, cache_read_tokens: 0, num_turns: 0, duration_ms: 5000 };
  assert.equal(usageLine(cost), "attempt 2 · claude sonnet · $0.42 · 120K in / 8K out (95K cached) · 14 turns · 6 min");
  assert.equal(usageLine(sub), "attempt 1 · claude · 120K in / 8K out (95K cached) · 14 turns · 6 min");
  assert.equal(usageLine(none), "attempt 1 · claude · not metered · 5 s");
  assert.equal(usageTotal(sumUsage([cost, sub, none])), "$0.42 · 446K tokens · 1 not metered");
  assert.equal(usageTotal(sumUsage([sub])), "223K tokens");
});

test("activityQuery: known filters and cursor only", () => {
  const u = "0d3b6f5e-1c2a-4b7e-9a10-5f6e7d8c9b0a";
  assert.equal(activityQuery({}), "");
  assert.equal(activityQuery({ area: "pr", actor: "agent", user: u, order: "asc" }), `area=pr&actor=agent&user=${u}&order=asc`);
  assert.equal(activityQuery({ area: "nope", actor: "robot", user: "x", order: "desc" }), "");
  assert.equal(activityQuery({ order: "asc" }, { after: 7 }), "order=asc&after=7");
  assert.equal(activityQuery({ area: "task" }, { before: 9 }), "area=task&before=9");
});
