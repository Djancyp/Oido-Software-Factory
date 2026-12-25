import type { AgentRole, PullRequest } from "@/components/factory/board/model";
import type { FlagKind, TaskFlag } from "@/components/factory/flags";

// GET /projects/{id}/work (factory api/work.go workJSON), and what the Work
// page shows of it. The server groups; this names the groups and derives flags.

export type WorkClaim = {
  agent: string;
  user: string;
  role: AgentRole;
  claimed_at: string;
  lease_expires_at: string;
  last_heartbeat: string;
  stale: boolean;
};

export type WorkItem = {
  task_id: string;
  key: string;
  title: string;
  status_id: string;
  status: string;
  claim: WorkClaim | null;
  branch: string | null;
  prs: PullRequest[];
  checks: { static: string; dynamic: string }; // success | failure | pending, "" = no runs
  feedback_rounds: number;
  touches: string[];
  blast_radius: "low" | "medium" | "high" | null;
  worktree: { path: string; branch: string; head_sha: string; ahead: number; behind: number; dirty: boolean; updated_at: string } | null;
  flags?: TaskFlag[]; // the watchdog's; absent on older servers
};

export type WorkOrphan = {
  kind: "worktree" | "branch";
  task_id: string;
  key: string;
  branch: string;
  path: string | null; // this and the next three: null for a branch
  ahead: number | null;
  dirty: boolean | null;
  reason: string | null;
  agent: string;
  user: string;
  reported_at: string;
};

export type Work = {
  repos: { repo: string | null; developers: { user: { id: string; name: string } | null; items: WorkItem[] }[] }[];
  orphans: WorkOrphan[];
  overlaps: { tasks: [string, string]; paths: string[] }[];
};

export type WorkFlag =
  | { kind: "stale" }
  | { kind: "overlap"; key: string; paths: string[] } // key: the other ticket
  | { kind: "orphan" }
  | { kind: "no_pr" }
  | { kind: "stuck"; flag: FlagKind; since: string }; // set by the watchdog, not derived here

export type WorkRow = { item: WorkItem; pr: PullRequest | null; lease: string | null; flags: WorkFlag[] };
export type WorkGroup = { key: string; label: string; developers: { key: string; label: string; rows: WorkRow[] }[] };

// factory internal/syncer/quality.go MaxFeedbackRounds: one more and a person has to look.
export const MAX_FEEDBACK_ROUNDS = 3;

const expired = (c: WorkClaim, now: number) => c.stale || Date.parse(c.lease_expires_at) <= now;

// Whole minutes: the page re-reads once a minute, heartbeats renew silently.
export function leaseText(c: WorkClaim, now: number) {
  const min = Math.floor(Math.abs(Date.parse(c.lease_expires_at) - now) / 60_000);
  if (expired(c, now)) return min ? `lease expired ${min} min ago` : "lease just expired";
  return min ? `lease ${min} min left` : "lease under 1 min left";
}

// Open first, else merged, else whatever there is.
const mainPR = (prs: PullRequest[]) => prs.find((p) => p.state === "open") ?? prs.find((p) => p.state === "merged") ?? prs[0] ?? null;

export function workFlags(it: WorkItem, work: Pick<Work, "orphans" | "overlaps">, now: number): WorkFlag[] {
  const flags: WorkFlag[] = [];
  if (it.claim && expired(it.claim, now)) flags.push({ kind: "stale" });
  for (const { tasks: [a, b], paths } of work.overlaps) {
    if (a === it.key || b === it.key) flags.push({ kind: "overlap", key: a === it.key ? b : a, paths });
  }
  if (work.orphans.some((o) => o.kind === "worktree" && o.task_id === it.task_id)) flags.push({ kind: "orphan" });
  // while an agent holds the ticket, having no PR yet is normal
  if (!it.claim && it.branch && !it.prs.some((p) => p.state === "open")) flags.push({ kind: "no_pr" });
  for (const f of it.flags ?? []) {
    // the lease is read live above; the watchdog's flag can be minutes old
    if (f.kind !== "lease_stale") flags.push({ kind: "stuck", flag: f.kind, since: f.since });
  }
  return flags;
}

export function groupWork(work: Work, now: number): WorkGroup[] {
  return work.repos.map((r) => ({
    key: r.repo ?? "",
    label: r.repo ?? "Repo not known yet",
    developers: r.developers.map((d) => ({
      key: d.user?.id ?? "",
      label: d.user ? `${d.user.name}'s agent` : "No developer yet",
      rows: d.items.map((item) => ({
        item,
        pr: mainPR(item.prs),
        lease: item.claim && leaseText(item.claim, now),
        flags: workFlags(item, work, now),
      })),
    })),
  }));
}

// The command is for a person to paste into a shell and the path is reported
// by an agent: anything but a plain path is quoted.
export function cleanupCommand(path: string) {
  return `git worktree remove ${/^[\w./][\w./@+-]*$/.test(path) ? path : `'${path.replaceAll("'", `'\\''`)}'`}`;
}
