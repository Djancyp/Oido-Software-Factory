import assert from "node:assert/strict";
import test from "node:test";

import type { ProjectStats } from "./project-stats.ts";

const proj = (id: string, f: Partial<ProjectStats>) =>
  ({ id, name: id, awaiting_approval: 0, not_actionable: 0, blocked_tasks: 0, overdue_tasks: 0, ...f }) as ProjectStats;

test("attentionKinds: kinds with something waiting, totals, projects behind each", async () => {
  const { attentionKinds } = await import("./project-stats.ts");
  const kinds = attentionKinds([proj("a", { awaiting_approval: 1 }), proj("b", { not_actionable: 1, awaiting_approval: 3 }), proj("c", {})]);
  assert.deepEqual(
    kinds.map((k) => [k.label(k.total), k.from.map((p) => p.id)]),
    [
      ["4 awaiting approval", ["b", "a"]], // most first
      ["1 needs info", ["b"]],
    ],
  );
  assert.deepEqual(attentionKinds([proj("c", {})]), []);
});
