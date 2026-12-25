import assert from "node:assert/strict";
import { test } from "node:test";

import { cleanupCommand, groupWork, leaseText, workFlags, type Work, type WorkClaim, type WorkItem, type WorkOrphan } from "./model.ts";

const now = Date.parse("2026-12-25T12:00:00Z");
const at = (min: number) => new Date(now + min * 60_000).toISOString();

const claim = (user: string, lease: number, stale = false): WorkClaim => ({
  agent: "laptop",
  user,
  role: "code",
  claimed_at: at(-60),
  lease_expires_at: at(lease),
  last_heartbeat: at(lease - 30),
  stale,
});

const pr = (number: number, state: string): WorkItem["prs"][number] => ({
  task_id: "",
  number,
  title: "",
  url: "",
  state,
  review_state: "",
  checks: "",
  static_checks: "",
  static_url: "",
  dynamic_checks: "",
  dynamic_url: "",
  auto_merge_blocker: "",
});

const item = (n: number, patch: Partial<WorkItem> = {}): WorkItem => ({
  task_id: `t${n}`,
  key: `OSF-${n}`,
  title: "Fix it",
  status_id: "s",
  status: "In progress",
  claim: null,
  branch: null,
  prs: [],
  checks: { static: "", dynamic: "" },
  feedback_rounds: 0,
  touches: [],
  blast_radius: null,
  worktree: null,
  ...patch,
});

const orphan = (n: number, kind: WorkOrphan["kind"]): WorkOrphan => ({
  kind,
  task_id: `t${n}`,
  key: `OSF-${n}`,
  branch: `osf-${n}-x`,
  path: kind === "worktree" ? "/r/.osf/wt/x" : null,
  ahead: null,
  dirty: null,
  reason: null,
  agent: "laptop",
  user: "Bob",
  reported_at: at(-5),
});

const none = { orphans: [], overlaps: [] };

test("two developers' claims are two groups, with the stale lease and the overlap flagged on both sides", () => {
  const work: Work = {
    repos: [
      {
        repo: "acme/app",
        developers: [
          { user: { id: "a", name: "Ana" }, items: [item(1, { claim: claim("Ana", 20) })] },
          { user: { id: "b", name: "Bob" }, items: [item(2, { claim: claim("Bob", -3, true) })] },
        ],
      },
      { repo: null, developers: [{ user: null, items: [item(3)] }] },
    ],
    orphans: [],
    overlaps: [{ tasks: ["OSF-1", "OSF-2"], paths: ["src/api/"] }],
  };
  const groups = groupWork(work, now);
  assert.deepEqual(
    groups.map((g) => [g.label, ...g.developers.map((d) => `${d.label}: ${d.rows.map((r) => `${r.item.key} ${r.lease}`)}`)]),
    [
      ["acme/app", "Ana's agent: OSF-1 lease 20 min left", "Bob's agent: OSF-2 lease expired 3 min ago"],
      ["Repo not known yet", "No developer yet: OSF-3 null"],
    ],
  );
  const [ana, bob] = groups[0].developers.map((d) => d.rows[0].flags);
  assert.deepEqual(ana, [{ kind: "overlap", key: "OSF-2", paths: ["src/api/"] }]);
  assert.deepEqual(bob, [{ kind: "stale" }, { kind: "overlap", key: "OSF-1", paths: ["src/api/"] }]);
  assert.deepEqual(groups[1].developers[0].rows[0].flags, []);
});

test("a branch without an open PR is flagged once no agent holds the ticket", () => {
  const kinds = (it: WorkItem) => workFlags(it, none, now).map((f) => f.kind);
  assert.deepEqual(kinds(item(1, { branch: "osf-1-x" })), ["no_pr"]);
  assert.deepEqual(kinds(item(1, { branch: "osf-1-x", prs: [pr(1, "closed")] })), ["no_pr"]);
  assert.deepEqual(kinds(item(1, { branch: "osf-1-x", prs: [pr(1, "closed"), pr(2, "open")] })), []);
  assert.deepEqual(kinds(item(1, { branch: "osf-1-x", claim: claim("Ana", 20) })), []);
});

test("the watchdog's flags show on the row, the stale lease only once", () => {
  const flags: WorkItem["flags"] = [
    { kind: "lease_stale", since: at(-10) },
    { kind: "no_pr", since: at(-300) },
  ];
  assert.deepEqual(workFlags(item(1, { claim: claim("Ana", -10, true), flags }), none, now), [
    { kind: "stale" },
    { kind: "stuck", flag: "no_pr", since: at(-300) },
  ]);
});

test("an orphaned worktree flags its ticket, an orphaned branch alone doesn't", () => {
  const orphans = [orphan(1, "worktree"), orphan(2, "branch")];
  assert.deepEqual(workFlags(item(1), { ...none, orphans }, now), [{ kind: "orphan" }]);
  assert.deepEqual(workFlags(item(2), { ...none, orphans }, now), []);
});

test("the row shows the open PR before merged and closed ones", () => {
  const shown = (...prs: WorkItem["prs"]) =>
    groupWork({ ...none, repos: [{ repo: "a/x", developers: [{ user: null, items: [item(1, { prs })] }] }] }, now)[0].developers[0].rows[0].pr?.number;
  assert.equal(shown(pr(1, "closed"), pr(2, "merged"), pr(3, "open")), 3);
  assert.equal(shown(pr(1, "closed"), pr(2, "merged")), 2);
  assert.equal(shown(), undefined);
});

test("leaseText at the edges", () => {
  assert.equal(leaseText(claim("Ana", 0.5), now), "lease under 1 min left");
  assert.equal(leaseText(claim("Ana", 0), now), "lease just expired");
});

test("cleanupCommand quotes anything but a plain path", () => {
  assert.equal(cleanupCommand("/home/ana/app/.osf/wt/OSF-9"), "git worktree remove /home/ana/app/.osf/wt/OSF-9");
  assert.equal(cleanupCommand("/home/ana/my app"), "git worktree remove '/home/ana/my app'");
  assert.equal(cleanupCommand("/x'; rm -rf ~"), `git worktree remove '/x'\\''; rm -rf ~'`);
});
