# Audit trail and live project dashboard

Status: accepted (2026-12-20); steps 1–6 built. Builds on [pipeline.md](pipeline.md), [agent-queue.md](agent-queue.md)
and the live board in [board.md](board.md).

## Why

The pipeline runs agents on developers' own machines. A team can see *that* a ticket moved, but not
reliably *who* moved it, *which agent on whose computer* worked it, *what it did*, and *how long each
stage took*. Leads need that to trust the automation; developers need it to pick up where an agent
left off.

## What exists today, and the gaps

| Exists | Gap |
|---|---|
| `agent_events` (claim, complete, release, expire, file, feedback) with a JSON `detail` | Only agent actions. A person moving, editing, approving, archiving or merging leaves no record. Triage applying changes is in `triage_runs`, GitHub sync in nowhere. |
| FK `ON DELETE CASCADE` to tasks, `SET NULL` to tokens | Deleting a task or project erases its history; revoking or deleting a token erases *who*. An audit that can be deleted by the thing it audits is not an audit. |
| Claims carry token, user (since step 1) | No "how": which agent runtime/model, which machine, `osf` version, commits pushed, tests run, progress while working. A claim is a black box between `claim` and `complete`. |
| Task panel "Agent activity" (per task) | No project view: who is working on what right now, what happened today, what is stuck, how the pipeline is performing. |
| Live board: row triggers `pg_notify('board', project_id)` → per-replica LISTEN → SSE `change` → browser re-reads the whole board | Fine for the board. For a feed, re-reading everything on every change does not scale with history size; the browser needs "what is new since event N". |
| Events stored forever in one table | Unbounded growth, no retention, no partition to drop. |

## Requirements

Functional
1. Record every state-changing action on a project, by any actor: person (UI), agent (token), GitHub
   (webhook sync), triage (model), system (reaper, requeue trigger).
2. For each: who (actor kind + id + name snapshot), what (action, task key snapshot), when, and the
   relevant before/after or detail.
3. For agent work, "how": runtime (e.g. Claude Code + model), host label, `osf` version, progress notes,
   commits and files changed, PR, check results, feedback rounds.
4. Project dashboard, live: active claims with last heartbeat and progress note; activity feed with
   filters (actor, task, action, time); queue depth per role and hold reasons; flow metrics (lead time
   per stage, feedback rounds, throughput per day).
5. History survives task deletion, token revocation and member removal.

Non-functional
- **Integrity:** written in the same transaction as the change (no change without a record, no record
  without a change); append-only.
- **Scale target:** 10k projects, 1M audit rows/day, 5k concurrent dashboard viewers, several factory
  replicas. Reads of a feed page and "since N" must stay O(page), not O(history).
- **Latency:** dashboard shows an event < 2 s after commit.
- **Security:** visible to project members only; agent-written text is untrusted data (rendered as
  text, never as HTML or instructions); no secrets or full transcripts stored.
- **Retention:** configurable per deployment (default 13 months), cheap to enforce.

## Design

```mermaid
graph LR
  UI["Storefront (people)"] -->|API| F
  OSF["osf / MCP (agents)"] -->|agent API| F
  GH["GitHub webhooks"] --> GW["auth-gateway"] -->|RabbitMQ| SY["factory syncer"]
  RP["reaper / triggers"] --> DB
  subgraph F["factory replicas"]
    API["handlers"] -->|"same tx: change + audit.record()"| DB
    SY -->|same tx| DB
    L["LISTEN activity, board"] --> HUB["in-process hub"] --> SSE["SSE /projects/{id}/events"]
  end
  DB[("Postgres\naudit_events (monthly partitions)\nAFTER INSERT → pg_notify('activity', project:id)")] --> L
  SSE -->|"event: activity id=N"| DASH["Dashboard"]
  DASH -->|"GET /activity?after=N"| API
```

### 1. One append-only table: `audit_events`

```sql
CREATE TABLE audit_events (
  id          BIGINT GENERATED ALWAYS AS IDENTITY,
  project_id  UUID NOT NULL,            -- no FK: history outlives the project
  task_id     UUID,                     -- no FK: outlives the task
  task_key    TEXT,                     -- snapshot, e.g. "OE-1"
  actor_kind  audit_actor NOT NULL,     -- user | agent | github | triage | system
  actor_id    UUID,                     -- user id or token id
  actor_user  UUID,                     -- for agents: the token's owner
  actor_name  TEXT NOT NULL,            -- snapshot: "djan", "laptop-claude · djan", "GitHub", "reaper"
  action      TEXT NOT NULL,            -- task.move, task.edit, task.approve, claim.start, claim.progress,
                                        -- claim.complete, pr.opened, pr.check, pr.review, pr.merged, ...
  detail      JSONB NOT NULL DEFAULT '{}',
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (project_id, created_at, id)
) PARTITION BY RANGE (created_at);
CREATE INDEX ON audit_events (project_id, id);            -- feed + "since N"
CREATE INDEX ON audit_events (task_id, id) WHERE task_id IS NOT NULL;
CREATE INDEX ON audit_events (project_id, actor_id, id);  -- per-agent / per-person view
```

- Monthly partitions, created ahead by the existing reaper loop; retention = `DROP` a partition (no
  vacuum storm, no long DELETE).
- Append-only: a trigger raises on UPDATE/DELETE. Partition drops are the only removal.
- `agent_events` is folded in (migration copies rows; the few queries reading it — caps, feedback
  counts, latest refinement — move to `audit_events` with `action` filters). One history, one place.
- Names and keys are snapshots, so the record reads correctly after renames, revocations, deletions.

### 2. Recording: one helper, called in the transaction that makes the change

`audit.Record(ctx, q, Event{...})` in a new `internal/audit` package; handlers already run inside
`s.tx(...)` under the project lock, so the write is atomic with the change. Actor comes from the
request context (user id → name; token → token name + owner), the syncer (`github`), the triage
service (`triage`), and the reaper (`system`).

The one trigger-made change (refine requeue, step 7) records itself from the trigger as `system`.

### 3. "How": what agents report

- **On claim**, `osf` sends `client: {osf, runtime, model, host}` (all optional, short strings, host is
  a label the developer sets, default hostname). Stored on the claim and in `claim.start`.
- **Progress**: `osf heartbeat --note "running tests"` and an MCP `report_progress` tool. The newest
  note is kept on the claim (for "now"); a note is audited at most once per minute per claim, so a
  chatty agent cannot flood the log.
- **On complete**: already `summary`, `branch`, `pr_url`, `touched`; add `commits` (SHAs, ≤ 50) and
  optional `checks_run` (e.g. "npm test: pass"), as reported, marked agent-reported.
- **Usage** (`osf run` only): `agent.complete` (both roles) and `agent.release` carry `usage`, one
  entry per agent run: `{attempt, agent, model?, kind: cost|tokens|not_metered, cost_usd? (kind cost
  only), input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, duration_ms,
  num_turns}`, validated (≤ 20, non-negative, single-line agent/model ≤ 100) and stored as sent;
  `[]` when the hand-back came from MCP or `osf done`. See agent-runner.md, Usage.
- **From GitHub** (independent of the agent, so it cross-checks it): PR opened, pushes, check suites,
  reviews, merge — audited by the syncer.
- Not stored: transcripts, prompts, tool-by-tool logs. Too large, may contain secrets and private code.
  If needed later, a link to an artifact the developer chose to share.

### 4. Live dashboard

- `AFTER INSERT ON audit_events` → `pg_notify('activity', project_id)`; the existing listener also
  LISTENs `activity` and wakes subscribers with an `activity` SSE event on the same stream as `change`.
  Postgres folds duplicate notifications per transaction, so a bulk change is one wake-up.
- The browser keeps the last seen `id` and calls `GET /projects/{id}/activity?after=N&limit=100`
  (index range scan). On reconnect it does the same, so nothing is missed — unlike today's best-effort
  board stream, the feed is gap-free because the cursor, not the notification, is the truth.
- Dashboard page `projects/[id]` (it already exists as the project landing page):
  - **Now:** active claims — task, role, agent · user, runtime, since, last heartbeat, progress note.
  - **Queue:** ready count per role, held count per reason (from `queue.Rank`).
  - **Feed:** the Activity page: filterable, keyset-paged (100 per page, `?before=`), grouped by day, with links to tasks and PRs. The overview shows the newest 5 (`?limit=5`).
  - **Flow (last 7/30 days):** throughput, median time per stage, feedback rounds, refinement
    prediction misses. Computed from `audit_events` with time-bounded queries; moved to a daily rollup
    table when a project's history makes them slow (not before).

## ADRs

### ADR-A01: Application-level audit writes, in the same transaction
- **Decision:** handlers call `audit.Record` inside their transaction.
- **Alternatives:** row triggers on every table (captures raw SQL too, but knows no actor and records
  low-level row diffs, not intent — would need `SET LOCAL app.actor` everywhere and still produce noisy
  "UPDATE tasks position" rows); CDC/logical replication to a log store (strong, but a new moving part
  and still no actor).
- **Trade-off:** a forgotten call means a missing record. Mitigated by one test that walks every
  mutating route and asserts an audit row (route table is in one place: `Routes()`).

### ADR-A02: Postgres table, partitioned monthly; no separate audit store
- **Alternatives:** RabbitMQ → ClickHouse/OpenSearch (great for analytics at 100× the target, but a
  second datastore, eventual consistency, and the record is no longer atomic with the change).
- **Decision:** Postgres until a single partition passes ~100M rows or flow queries miss the budget;
  then stream `audit_events` out (the cursor `id` already makes that easy) and keep Postgres as the
  system of record.

### ADR-A03: No foreign keys, snapshots instead
- **Decision:** `project_id`, `task_id`, actor ids are plain columns; names/keys are copied in.
- **Trade-off:** orphan rows by design. Access is checked against current membership of the project;
  a deleted project's history is reachable only by an operator (or dropped with retention).

### ADR-A04: Notification is a wake-up; the cursor is the source of truth
- **Decision:** NOTIFY carries only the project id; clients fetch `after=N` through the
  membership-checked API.
- **Alternatives:** push event bodies over SSE (fewer round trips, but every replica would need to
  re-check membership per event per viewer, and NOTIFY's 8 KB payload limit would bite).
- **Scale path:** per-replica LISTEN + in-process hub handles thousands of streams per replica. If
  NOTIFY becomes the bottleneck (it serialises commits that notify), switch the wake-up to the existing
  RabbitMQ: publish `activity.<project>` after commit to a fanout exchange; nothing else changes.

### ADR-A05: Agent "how" is self-reported, bounded, and cross-checked
- **Decision:** accept small, validated client metadata and rate-limited progress notes; corroborate
  with GitHub-sourced events (pushes, checks, merges). The UI labels agent-reported fields as such.
- **Rejected:** collecting agent transcripts or tool logs (size, secrets, privacy).

## Risks

| Risk | Mitigation |
|---|---|
| Missed `Record` call on a new route | Route-walk test (ADR-A01); review checklist in `AGENTS.md`. |
| Feed queries slow on big projects | `(project_id, id)` index; partition pruning on time filters; rollups later. |
| Notification storm during bulk sync | Per-transaction folding; client debounces fetches (already does for the board). |
| Agent floods progress notes | One audited note per minute per claim; note length cap; existing token caps. |
| Personal data in snapshots | Only display names/logins; on account deletion, pseudonymise `actor_name` in place (the one allowed UPDATE, by an operator function). |
| Partition not created in time | Reaper creates 2 months ahead; a `DEFAULT` partition catches strays. |

## Build order

1. `audit_events` + partitions + append-only trigger; `internal/audit.Record`; fold `agent_events` in. ✅
   As built (migration 000018): `PRIMARY KEY (created_at, id)` (a partition key must be in it),
   `action` is `area.verb` (`agent.claim|complete|release|expire|file`, `pr.feedback`); the task
   panel's agent activity now reads `actor_kind = 'agent' OR action = 'pr.feedback'`. Partitions: this
   month + 2, kept up by the reaper; `audit_events_default` catches strays. Escape hatch for
   operators/tests: `SET LOCAL audit.maintenance = on`. The down migration is lossy (history of
   deleted tasks can't go back into the FK'd `agent_events`).
2. Record person, triage, GitHub and system actions; route-walk test. ✅
   As built: `internal/api/audit.go` — `record` (in the handler's tx), `recordedRows` (record + one
   write in one tx; 0 rows rolls the record back), `setFields` (which fields an update sent). Every
   POST/PUT/PATCH/DELETE records: `project.*`, `repo.*`, `status.*`, `task.create|update|move|delete|
   approve|qa|release|acceptance|tag|untag|block|unblock`, `task.bulk_move|bulk_priority|bulk_tag|bulk_archive` (one event
   per bulk request, no `task_id`: `detail` has `count`, the task keys and the target value), `tag.*`, `member.add|remove`, `token.create|revoke`,
   `triage.key_set|key_delete|auto_apply|request|accept|dismiss|undo`. Secrets (tokens, TypeSafe key)
   are never in `detail`. Triage worker: `triage.run` (actor triage: model, kinds applied, suggestion
   count). GitHub: `issue.imported|updated|deleted|transferred`, `issue.created` (by the person),
   `pr.linked|open|closed|merged` (state changes only), `pr.feedback`. System: `agent.expire` (reaper),
   `task.requeue` (trigger, migration 000019). Description text is not copied, only field names.
   `TestEveryWriteIsAudited` parses the package and fails for a write route whose handler (or what it
   calls) doesn't record; exceptions are listed with a reason (heartbeat only).
3. Agent "how": client metadata on claim, progress notes (`osf heartbeat --note`, MCP tool), commits. ✅
   As built (migration 000020): claim takes an optional body `{client: {osf, runtime, model, host}}`
   (single lines ≤ 100 chars), stored on `task_claims.client` and in `agent.claim`. Heartbeat takes
   optional `{note}` (≤ 500): kept on the claim as the latest note; written as `agent.progress` only
   when it changed and the last audited note is ≥ 1 min old (decided in `RenewClaim`). Complete (code)
   takes `commits` (≤ 50 hex SHAs) and `checks` (≤ 20, agent-reported). The board's `claims` now carry
   `claimed_at, client, note, note_at`; the card shows the latest note, the panel shows runtime/host,
   commits and checks, labelled as agent-reported. osf 0.2.0: `OSF_RUNTIME`/`OSF_MODEL`/`OSF_HOST`
   (MCP: runtime = the client's `clientInfo`), `osf heartbeat --note`, `osf done --check …` (repeatable),
   commits from `git rev-list base..HEAD`; MCP tool `report_progress`. Heartbeat is now audited, so the
   route test has no exceptions.
4. `GET /activity?after=`, `activity` NOTIFY + SSE event. ✅
   As built (migration 000021): `AFTER INSERT ON audit_events` → `pg_notify('activity', project_id)`
   (on the partitioned parent, so every partition). The listener LISTENs `board` and `activity`; the
   hub is keyed `<channel>:<project>`; `GET /projects/{id}/events` now sends `change` and `activity`.
   `GET /projects/{id}/activity` (members): newest first, 100 a page, `{events, has_more}`;
   `?before=N` pages back, `?after=N` catches up (has_more there = more than a page arrived: reload from
   the top); filters `task`, `actor`, `user` (a person and their agents), `area` (`task`, `agent`,
   `pr`, …); `order=asc` lists oldest first (`ListActivityAsc`; page forward with `after`, `before`
   is a 400). Planner: per-partition `(project_id, id)` index scans merged under the LIMIT.
   Tests: `TestActivityFeed`, `TestBoardEvents` (activity event).
5. Dashboard: Now, Queue, Feed. Then Flow metrics. ✅ (Now, Queue, Feed)
   As built: project Overview page (`app/factory/projects/[id]/page.js`). **Agents working now** from the
   board's `claims` (agent · person, refining/coding, ticket, latest note, time working, runtime ·
   model · host as reported; "hasn't checked in lately" when the lease has < 10 min left). **Agent
   queue** from `/ready`: per role, the next three and held counts by reason. **Activity**
   (`components/factory/activity/live-activity.tsx`): server-rendered first page, then live — the
   project stream's `activity` → `?after=<newest id>` (reconnect does the same; `has_more` reloads the
   top), `change` → `router.refresh()` for the other cards; area filter, "Show older" (`?before`).
   A dedicated **Activity** page (`/factory/projects/{id}/activity`, in the project nav) exposes the
   area, who (`actor`), person (`user`) and sort (`order`) filters as URL search params, so a filtered
   view is shareable and server-rendered; oldest first isn't live and pages forward. The Overview
   card links to it with its area. Wording in `activity/model.js` (tested); agent text shown as plain text. Times are formatted in the
   browser (the server's zone isn't the reader's). Verified live in the browser: an agent's claim and
   note appeared on an open page without a reload.
   **Flow** ✅ — `GET /projects/{id}/flow?days=7|30` (members), computed on request from the window
   only (`created_at >=` start, so only those monthly partitions are read): tasks done per UTC day
   (`tasks.completed_at`); median refining and coding time (each `agent.claim` paired with the next
   complete/release/expire on the task; release/expire count as given back); median wait from the
   coding hand-back to `pr.merged`; tasks and rounds sent back by CI/review; coding hand-backs whose
   `touched` files fall outside the task's `touches` (`queue.Outside`, same path rule as the policy
   gate). UI `activity/flow.tsx`: tiles plus a one-series daily bar chart with per-bar tooltips and a
   table view. `usage`: per UTC day with agent runs, $ (cost entries only; `cost_entries` 0 = show
   no $), tokens and not-metered count over the window's hand-back `detail.usage` (`FlowUsage`), plus
   the total. Test `TestFlow` (known durations), `TestOutside`, `duration()`.
   ponytail: on-request aggregation; a daily rollup table when big projects make it slow.
   **Metrics** ✅ (OSF-138) — `GET /projects/{id}/metrics?since=` (members; a date or RFC 3339 time in
   the last 400 days, default 28 days), code `internal/api/metrics.go`, page
   `/factory/projects/{id}/insights` (plain tables). `osf run` sends an optional `run` on complete and
   release (agent-runner.md, Run telemetry), stored in the event's `detail.run`; no new table, so
   retention is this trail's: a pruned month no longer counts. `MetricsEvents` reads the pipeline
   events of each task with one in the window, and `computeMetrics` walks them per task. Stages count
   where they end, p50/p90: `refine` (refining claim → hand-back), `ready` (refined → first coding
   claim, approval included), `code` (coding claim → hand-back, each pass), `review` (last coding
   hand-back → `pr.merged`), `release` (`pr.merged` → `deploy.shipped` to production, or a
   `deploy.shipped`/`task.move` into a done column). Per token: runs ended, failure rate (released as
   `failed` or expired; `needs_info` and `blocked` are not failures), `pr.feedback` rounds charged to
   the token that last handed the code back, and attempts, run time and cost from `run`. Tokens are
   sorted by name and shown without their owner: no ranking of people. Not measured: work done
   without an agent claim, bulk moves (one event for many tasks), and `release` in projects that
   close on merge (merging is the release). Tests `TestComputeMetrics`, `TestMetrics`.
6. Retention job (drop old partitions), operator pseudonymise function. ✅
   As built (migration 000022): `audit_drop_partitions(keep_months)` drops monthly partitions that
   ended more than N months ago (never the default one; ≥ 1 month), called by the reaper when
   `AUDIT_RETENTION_MONTHS` > 0 (env, default 13; 0 keeps everything); each drop is logged.
   `audit_forget_user(uid)` runs on `AFTER DELETE ON users` (no operator step): actor names on the
   person's and their agents' events become "a deleted user" / "an agent of a deleted user", the
   login in `member.add` and the reported machine (`client.host`) are removed; `actor_user` keeps the
   bare id so counts add up. Maintenance mode is on only inside the function. Not scanned: free text
   agents or people wrote (notes, summaries, titles). Test `TestAuditRetentionAndForget`.
