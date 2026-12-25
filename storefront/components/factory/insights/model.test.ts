import assert from "node:assert/strict";
import { test } from "node:test";

import { percent, period, sinceDate, weekLabel } from "./model.ts";

test("period: only the offered ones, else the default", () => {
  assert.equal(period("90"), 90);
  assert.equal(period("9999"), 28);
  assert.equal(period(undefined), 28);
  assert.equal(period(["7", "90"]), 28);
});

test("sinceDate is a UTC date that many days back", () => {
  assert.equal(sinceDate(7, Date.UTC(2026, 11, 25, 23, 30)), "2026-12-18");
});

test("labels", () => {
  assert.equal(percent(1 / 3), "33%");
  assert.equal(percent(0), "0%");
  assert.equal(weekLabel("2026-12-21"), "Dec 21, 2026");
});
