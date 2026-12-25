import assert from "node:assert/strict";
import { test } from "node:test";

import { asPage, formatCount, hasMore, kindLabel, mergePage, nextCursor, notificationHref, payloadText, type Notification } from "./notifications.ts";

const P = "11111111-1111-4111-8111-111111111111";
const T = "22222222-2222-4222-8222-222222222222";
const n = (id: number): Notification => ({ id, project_id: P, task_id: null, kind: "task.assign", payload: {}, read_at: null, created_at: null });

test("kindLabel falls back", () => {
  assert.equal(kindLabel("pr.feedback"), "Pull request feedback");
  assert.equal(kindLabel("task.flag"), "Ticket needs attention");
  assert.equal(kindLabel("weird"), "Notification");
});

test("notificationHref uses only valid ids", () => {
  assert.equal(notificationHref({ kind: "x", project_id: P, task_id: null, payload: {} }), `/factory/projects/${P}`);
  assert.equal(notificationHref({ kind: "x", project_id: P, task_id: T, payload: {} }), `/factory/projects/${P}/board`);
  assert.equal(notificationHref({ kind: "x", project_id: "../evil", task_id: null, payload: {} }), null);
  assert.equal(notificationHref({ kind: "x", project_id: null, task_id: T, payload: {} }), null);
});

test("notificationHref deep-links validated task keys", () => {
  const href = (key: unknown) => notificationHref({ kind: "x", project_id: P, task_id: T, payload: { key } });
  assert.equal(href("OSF-51"), `/factory/projects/${P}/board?task=OSF-51`);
  assert.equal(href("A1-7"), `/factory/projects/${P}/board?task=A1-7`);
  for (const bad of ["osf-51", "O-1", "OSF-", "OSF-1&x=1", "../OSF-1", "ABCDEFGHIJK-1", 5]) {
    assert.equal(href(bad), `/factory/projects/${P}/board`, String(bad));
  }
  assert.equal(notificationHref({ kind: "x", project_id: P, task_id: null, payload: { key: "OSF-1" } }), `/factory/projects/${P}`);
});

test("payloadText only reads strings", () => {
  assert.equal(payloadText({ title: "hi" }), "hi");
  assert.equal(payloadText({ title: { a: 1 } }), "");
  assert.equal(payloadText(null), "");
});

test("payloadText names the task or project", () => {
  assert.equal(payloadText({ key: "OSF-51", title: "Fix bell", user_id: "u" }), "OSF-51 · Fix bell");
  assert.equal(payloadText({ key: "OSF-51", title: "Fix bell", note: "stuck" }), "OSF-51 · Fix bell — stuck");
  assert.equal(payloadText({ key: "OSF-51", title: "Fix bell", summary: "lint check failed" }), "OSF-51 · Fix bell — lint check failed");
  assert.equal(payloadText({ key: "bad key", title: "Fix bell" }), "Fix bell");
  assert.equal(payloadText({ project: "Factory", login: "x" }), "Factory");
  assert.equal(payloadText({ title: "x".repeat(300) }).length, 200);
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
