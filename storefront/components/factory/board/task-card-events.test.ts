import assert from "node:assert/strict";
import { test } from "node:test";

import { shouldOpenTaskCard } from "./task-card-events.ts";

const target = (inActionsMenu: boolean) => ({
  closest: (selector: string) =>
    inActionsMenu && selector === "[data-task-card-actions]" ? { matches: true } : null,
});

test("clicks from the task actions menu do not open the task card", () => {
  assert.equal(shouldOpenTaskCard(target(true)), false);
  assert.equal(shouldOpenTaskCard(target(false)), true);
});
