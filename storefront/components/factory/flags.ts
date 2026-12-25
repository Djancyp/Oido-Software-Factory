// Stuck-ticket flags the factory's watchdog sets (agent-queue.md ADR-Q10,
// factory api/watchdog.go). Pure; shared by the board, the Work view, settings
// and the activity feed.

export type FlagKind = "lease_stale" | "no_pr" | "feedback_loop" | "waiting_review" | "waiting_qa";

// since: when the ticket got stuck. status_id: its column (board only).
export type TaskFlag = { kind: FlagKind; since: string; status_id?: string };

export const FLAGS: Record<FlagKind, { label: string; title: string }> = {
  lease_stale: { label: "Lease stale", title: "The agent's lease ran out and the ticket was not handed back" },
  no_pr: { label: "No PR yet", title: "Claimed for a long time with no pull request" },
  feedback_loop: { label: "Feedback loop", title: "Checks or review keep sending it back" },
  waiting_review: { label: "Review overdue", title: "Waiting for review for a long time" },
  waiting_qa: { label: "Release overdue", title: "Merged, and waiting to be released for a long time" },
};

export const FLAG_KINDS = Object.keys(FLAGS) as FlagKind[];

// A kind this build doesn't know yet shows as its own name.
export const flagText = (kind: string) => (Object.hasOwn(FLAGS, kind) ? FLAGS[kind as FlagKind] : { label: kind.replaceAll("_", " "), title: kind.replaceAll("_", " ") });

// projects.watchdog, and the body of PUT /projects/{id}/watchdog.
export type Watchdog = {
  no_pr_hours: number;
  feedback_rounds: number;
  waiting_review_days: number;
  waiting_qa_days: number;
  disabled: FlagKind[];
};
