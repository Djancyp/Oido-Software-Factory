// Project activity (docs/architecture/audit.md step 5): wording for audit
// events and merging live pages. Pure, so model.test.mjs can run it.

// One row of GET /projects/{id}/activity (factory store.ListActivityRow).
export type ActivityEvent = {
  id: number;
  task_id?: string | null;
  task_key?: string | null;
  actor_kind?: "user" | "agent" | "github" | "triage" | "system";
  actor_name?: string;
  action: string;
  detail?: Detail | null;
  created_at: string;
};

// detail is free-form JSON per action; these are the keys the wording reads.
export type Detail = {
  fields?: string[];
  pr?: number;
  role?: string;
  reason?: string;
  source?: string;
  issue?: number;
  archived?: boolean;
  from?: string;
  to?: string;
  applied?: string[];
  queued?: number;
  auto_apply?: boolean;
  enabled?: boolean;
  name?: string;
  login?: string;
  note?: string;
  summary?: string;
  pr_url?: string;
  [key: string]: unknown;
};

const fields = (d: Detail) => (d?.fields?.length ? ` (${d.fields.join(", ")})` : "");
const pr = (d: Detail) => (d?.pr ? ` #${d.pr}` : "");
// Bulk events name no single task: detail carries how many and which.
const tickets = (d: Detail) => `${d?.count} ${d?.count === 1 ? "ticket" : "tickets"} (${(d?.tasks as string[] | undefined)?.slice(0, 5).join(", ")}${Number(d?.count) > 5 ? ", …" : ""})`;

// action → text after the actor's name; `t` is the task key ("" if none).
const TEXT: Record<string, (d: Detail, t: string) => string> = {
  "agent.claim": (d, t) => `took ${t}${d?.role === "refine" ? " to refine" : ""}`,
  "agent.complete": (d, t) => (d?.role === "refine" ? `refined ${t}` : `finished ${t}`),
  "agent.release": (d, t) => `handed back ${t}${d?.reason ? ` (${d.reason.replace("_", " ")})` : ""}`,
  "agent.expire": (_, t) => `stopped responding; ${t} went back to the queue`,
  "agent.file": (_, t) => `filed ${t} as a follow-up`,
  "agent.progress": (_, t) => `is working on ${t}`,
  "pr.feedback": (d, t) => `sent ${t} back to coding agents (${d?.source === "review" ? "review" : d?.source === "qa" ? "QA" : "CI"})`,
  "pr.linked": (d, t) => `linked PR${pr(d)} to ${t}`,
  "pr.open": (d, t) => `reopened PR${pr(d)} for ${t}`,
  "pr.closed": (d, t) => `closed PR${pr(d)} for ${t}`,
  "pr.merged": (d, t) => `merged PR${pr(d)} for ${t}`,
  "deploy.shipped": (d, t) => `deployed ${t} to ${d?.environment}${d?.to ? `; moved it to ${d.to}` : ""}`,
  "deploy.failed": (d, t) => `failed to deploy ${t} to ${d?.environment} (${d?.state})`,
  "issue.imported": (d, t) => `imported issue #${d?.issue} as ${t}`,
  "issue.updated": (d, t) => `updated ${t} from its issue${fields(d)}`,
  "issue.deleted": (_, t) => `deleted the issue of ${t}`,
  "issue.transferred": (_, t) => `transferred the issue of ${t} away`,
  "issue.created": (d, t) => `created issue #${d?.issue} from ${t}`,
  "task.create": (_, t) => `created ${t}`,
  "task.update": (d, t) => (d?.archived === true ? `archived ${t}` : d?.archived === false ? `restored ${t}` : `edited ${t}${fields(d)}`),
  "task.move": (d, t) => `moved ${t} from ${d?.from} to ${d?.to}`,
  "task.delete": (_, t) => `deleted ${t}`,
  "task.approve": (_, t) => `approved ${t} for coding agents`,
  "task.qa": (d, t) =>
    d?.result === "fail" ? `failed the QA of ${t}` : `passed the QA of ${t}${d?.override ? `, overriding ${d.unticked} unticked criteria: ${d.override}` : ""}`,
  "task.release": (_, t) => `marked ${t} as released`,
  "task.acceptance": (d, t) => `${d?.done ? "ticked" : "unticked"} an acceptance criterion of ${t}`,
  "task.requeue":(_, t) => `sent ${t} back to refining: it was edited after refinement`,
  "task.flag": (d, t) => `flagged ${t} as stuck (${String(d?.flag).replaceAll("_", " ")})`,
  "task.unflag": (d, t) => `cleared a stuck flag on ${t} (${String(d?.flag).replaceAll("_", " ")})`,
  "task.bulk_move": (d) => `moved ${tickets(d)} to ${d?.to}`,
  "task.bulk_priority": (d) => `set the priority of ${tickets(d)} to ${d?.priority}`,
  "task.bulk_tag": (d) => `tagged ${tickets(d)}`,
  "task.bulk_archive": (d) => `archived ${tickets(d)}`,
  "task.tag": (_, t) => `tagged ${t}`,
  "task.untag": (_, t) => `untagged ${t}`,
  "task.comment": (_, t) => `commented on ${t}`,
  "task.block": (_, t) => `marked ${t} as blocked`,
  "task.unblock": (_, t) => `removed a blocker from ${t}`,
  "task.checklist_add": (_, t) => `added a checklist item to ${t}`,
  "task.checklist_update": (d, t) =>
    d?.done === true ? `checked off a checklist item on ${t}` : d?.done === false ? `unchecked a checklist item on ${t}` : `edited a checklist item on ${t}`,
  "task.checklist_move": (_, t) => `reordered the checklist of ${t}`,
  "task.checklist_delete": (_, t) => `deleted a checklist item from ${t}`,
  "triage.run":(d, t) => `sorted ${t}${d?.applied?.length ? ` (${d.applied.join(", ")})` : ""}`,
  "triage.accept": (_, t) => `accepted a triage suggestion on ${t}`,
  "triage.dismiss": (_, t) => `dismissed a triage suggestion on ${t}`,
  "triage.undo": (_, t) => `undid triage on ${t}`,
  "triage.request": (d, t) => (t ? `asked triage to sort ${t}` : `queued ${d?.queued ?? "some"} tasks for triage`),
  "triage.key_set": () => "set the TypeSafe key",
  "triage.key_delete": () => "removed the TypeSafe key",
  "triage.auto_apply": (d) => `turned triage auto-apply ${d?.auto_apply ? "on" : "off"}`,
  "project.create": (d) => `created the project${d?.name ? ` “${d.name}”` : ""}`,
  "project.rename": (d) => `renamed the project to “${d?.name}”`,
  "project.protected_paths": () => "changed the protected paths",
  "project.check_categories": () => "changed the check categories",
  "project.filing_caps": (d) =>
    `set the follow-up caps to ${(d?.new as Detail | undefined)?.per_token} per token and ${(d?.new as Detail | undefined)?.per_project} per project a day`,
  "project.watchdog": () => "changed when tickets count as stuck",
  "status.create": (d) => `added the column ${d?.name}`,
  "status.update": (d) => `changed the column ${d?.name}${fields(d)}`,
  "status.move": (d) => `moved the column ${d?.name}`,
  "status.delete": (d) => `deleted the column ${d?.name}`,
  "tag.create": (d) => `added the tag ${d?.name}`,
  "tag.update": (d) => `changed the tag ${d?.name}`,
  "tag.delete": () => "deleted a tag",
  "member.add": (d) => `added ${d?.login ? `@${d.login}` : "a member"}`,
  "member.remove": () => "removed a member",
  "token.create": (d) => `created the agent token ${d?.name}`,
  "token.revoke": () => "revoked an agent token",
  "repo.allocate": () => "linked a repository",
  "repo.unallocate": () => "unlinked a repository",
  "repo.issues_sync": (d) => `turned issue sync ${d?.enabled ? "on" : "off"}`,
  "repo.resync": () => "asked for a full issue resync",
};

// describe: what happened, after the actor's name.
type Described = Pick<ActivityEvent, "action" | "task_key" | "detail">;

export function describe(e: Described) {
  const f = TEXT[e.action];
  return f ? f(e.detail ?? {}, e.task_key ?? "a deleted task") : e.action;
}

// Words worth showing under the line (an agent's summary or note, the start of
// a comment), as data.
export const quote = (e: Described) =>
  e.action === "task.comment"
    ? String(e.detail?.excerpt ?? "")
    : e.action.startsWith("agent.") || e.action === "pr.feedback" || (e.action === "task.qa" && e.detail?.result === "pass") // a fail's note is on its pr.feedback
      ? e.detail?.note || e.detail?.summary || ""
      : "";

// merge newer events onto a newest-first list, without duplicates.
export function merge<E extends { id: number }>(list: E[], newer: E[]) {
  const seen = new Set(list.map((e) => e.id));
  return [...newer.filter((e) => !seen.has(e.id)), ...list];
}

// A claim is "quiet" when its lease runs out within 10 minutes: the agent
// hasn't checked in for a while (heartbeats renew it to 30 minutes).
export const quiet = (claim: { lease_until: string }, now = Date.now()) => new Date(claim.lease_until).getTime() - now < 10 * 60_000;

// Filter choices for the feed.
export const AREAS: Record<string, string> = { "": "Everything", agent: "Agents", task: "Tickets", pr: "Pull requests", issue: "GitHub issues", triage: "Triage", project: "Project settings" };

// Activity page filters (GET /activity: area, actor, user, order). "" = unset.
export type ActivityFilters = { area?: string; actor?: string; user?: string; order?: string };
export const ACTORS: Record<string, string> = { "": "Everyone", user: "People", agent: "Agents", github: "GitHub", triage: "Triage", system: "Factory" };
export const ORDERS: Record<string, string> = { desc: "Newest first", asc: "Oldest first" };

// The query string for the API and the page URL: only what is set and known
// (anything else is dropped), plus the paging cursor (after/before).
export function activityQuery(f: ActivityFilters, cursor: { after?: number; before?: number } = {}) {
  const q = new URLSearchParams();
  if (f.area && f.area in AREAS) q.set("area", f.area);
  if (f.actor && f.actor in ACTORS) q.set("actor", f.actor);
  if (f.user && /^[0-9a-f-]{36}$/i.test(f.user)) q.set("user", f.user);
  if (f.order === "asc") q.set("order", "asc"); // desc is the default
  if (cursor.after) q.set("after", String(cursor.after));
  if (cursor.before) q.set("before", String(cursor.before));
  return q.toString();
}

// duration: seconds → "45 s", "12 min", "3 h 5 min", "2 d 4 h".
export function duration(secs: number) {
  const m = Math.round(secs / 60);
  if (secs < 60) return `${Math.round(secs)} s`;
  if (m < 60) return `${m} min`;
  if (m < 24 * 60) return `${Math.floor(m / 60)} h${m % 60 ? ` ${m % 60} min` : ""}`;
  const h = Math.round(m / 60);
  return `${Math.floor(h / 24)} d${h % 24 ? ` ${h % 24} h` : ""}`;
}

// One osf run agent run, from a hand-back's detail.usage (factory
// api/agent.go). kind cost: $ known; tokens: tokens only, so never show $
// (a subscription login is not $0); not_metered: the agent reported nothing.
export type Usage = {
  attempt: number;
  agent: string;
  model?: string;
  kind: "cost" | "tokens" | "not_metered";
  cost_usd?: number;
  input_tokens: number;
  output_tokens: number;
  cache_read_tokens: number;
  cache_write_tokens: number;
  duration_ms: number;
  num_turns: number;
};
// cost_entries: how many entries carried a $; 0 = show no $. tokens: all four counts.
export type UsageTotal = { cost_usd: number; cost_entries: number; tokens: number; not_metered: number };

const compact = new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 });
const usd = (n: number) => `$${n.toFixed(2)}`;
const allTokens = (u: Usage) => u.input_tokens + u.output_tokens + u.cache_read_tokens + u.cache_write_tokens;

// "attempt 1 · claude claude-sonnet-5-5 · $0.42 · 120K in / 8K out (95K cached) · 14 turns · 6 min"
export function usageLine(u: Usage) {
  const cached = u.cache_read_tokens + u.cache_write_tokens;
  const metered =
    u.kind === "not_metered"
      ? "not metered"
      : [u.kind === "cost" && u.cost_usd != null && usd(u.cost_usd), `${compact.format(u.input_tokens)} in / ${compact.format(u.output_tokens)} out${cached ? ` (${compact.format(cached)} cached)` : ""}`]
          .filter(Boolean)
          .join(" · ");
  return [`attempt ${u.attempt}`, [u.agent, u.model].filter(Boolean).join(" "), metered, u.num_turns > 0 && `${u.num_turns} turns`, duration(u.duration_ms / 1000)]
    .filter(Boolean)
    .join(" · ");
}

export function sumUsage(us: Usage[]): UsageTotal {
  const t = { cost_usd: 0, cost_entries: 0, tokens: 0, not_metered: 0 };
  for (const u of us) {
    if (u.kind === "cost" && u.cost_usd != null) {
      t.cost_usd += u.cost_usd;
      t.cost_entries++;
    }
    if (u.kind === "not_metered") t.not_metered++;
    t.tokens += allTokens(u);
  }
  return t;
}

// "$1.20 · 340K tokens · 1 not metered"; no $ when no entry had a price.
export function usageTotal(t: UsageTotal) {
  return [t.cost_entries > 0 && usd(t.cost_usd), `${compact.format(t.tokens)} tokens`, t.not_metered > 0 && `${t.not_metered} not metered`]
    .filter(Boolean)
    .join(" · ");
}

// GET /projects/{id}/activity.
export type ActivityPage = { events: ActivityEvent[]; has_more: boolean };

// GET /projects/{id}/flow (factory api/flow.go).
export type Stage = { count: number; median_secs: number | null; handed_back: number };
export type Flow = {
  days: number;
  since: string;
  throughput: { total: number; per_day: { day: string; done: number }[] };
  refine: Stage;
  code: Stage;
  review: Omit<Stage, "handed_back">;
  feedback: { tasks: number; rounds: number };
  predictions: { checked: number; missed: number };
  usage: { total: UsageTotal; per_day: (UsageTotal & { day: string })[] }; // days with agent runs only
};
