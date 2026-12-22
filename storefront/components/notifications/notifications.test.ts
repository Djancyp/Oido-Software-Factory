import assert from "node:assert/strict";
import { test } from "node:test";

import { asPage, formatCount, hasMore, kindLabel, mergePage, nextCursor, notificationHref, payloadText, type Notification } from "./notifications.ts";

const P = "11111111-1111-4111-8111-111111111111";
const T = "22222222-2222-4222-8222-222222222222";
const n = (id: number): Notification => ({ id, project_id: P, task_id: null, kind: "task.assign", payload: {}, read_at: null, created_at: null });

test("kindLabel falls back", () => {
  assert.equal(kindLabel("pr.feedback"), "Pull request feedback");
  assert.equal(kindLabel("weird"), "Notification");
});

test("notificationHref uses only valid ids", () => {
  assert.equal(notificationHref({ kind: "x", project_id: P, task_id: null }), `/factory/projects/${P}`);
  assert.equal(notificationHref({ kind: "x", project_id: P, task_id: T }), `/factory/projects/${P}/board`);
  assert.equal(notificationHref({ kind: "x", project_id: "../evil", task_id: null }), null);
  assert.equal(notificationHref({ kind: "x", project_id: null, task_id: T }), null);
});

test("payloadText only reads strings", () => {
  assert.equal(payloadText({ title: "hi" }), "hi");
  assert.equal(payloadText({ title: { a: 1 } }), "");
  assert.equal(payloadText(null), "");
});

test("formatCount caps", () => {
  assert.equal(formatCount(5), "5");
  assert.equal(formatCount(100), "99+");
});

test("paging helpers", () => {
  assert.deepEqual(mergePage([n(3), n(2)], [n(2), n(1)]).map((x) => x.id), [3, 2, 1]);
  assert.equal(nextCursor([n(3), n(2)]), 2);
  assert.equal(nextCursor([]), null);
  assert.equal(hasMore([n(1)], 20), false);
  assert.equal(hasMore(Array.from({ length: 20 }, (_, i) => n(i)), 20), true);
});

test("asPage normalizes non-array payloads", () => {
  assert.deepEqual(asPage(null), []);
  assert.deepEqual(asPage({ error: "x" }), []);
  assert.deepEqual(asPage([n(1)]), [n(1)]);
});
