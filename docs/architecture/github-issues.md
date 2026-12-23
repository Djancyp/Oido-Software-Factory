# GitHub Issue Sync — Design

Status: **Accepted** (2026-12-19). Built: steps 1–4. Builds on board.md (tasks) and factory.md / auth.md
(repo allocation, GitHub App, ADR-F03).

Goal: a project's board and the GitHub issues of its repos stay in step, both ways.

## Dev webhooks

GitHub cannot reach `oido.localhost`, so the dev stack has a `tunnel` service (cloudflared quick
tunnel, no account). It reaches only Traefik's `webhook` entrypoint (`127.0.0.1:8089`), which
serves only `POST /api/github/webhook`; everything else is a 404. The tunnel's hostname changes on
every restart: the gateway reads it from cloudflared's metrics (`DEV_TUNNEL_METRICS_URL`, checked
every 30 s) and patches the App's webhook URL (`PATCH /app/hook/config`, App JWT). Leave
`DEV_TUNNEL_METRICS_URL` unset in production.

One-time App setup: General → Webhook **Active**, secret = `GITHUB_WEBHOOK_SECRET`; Permissions &
events → subscribe to **Issues**, **Label** and **Pull request**.

## Requirements

Decided with the user (2026-12-19):
- **Two-way.** Issue changes show on the board; board changes to synced fields update the issue.
- **Board → GitHub is opt-in per task.** Tasks stay local until "Create issue in <repo>" is used.
- **Import open issues only.** Linking a repo backfills its open issues; a closed issue appears only
  once reopened or if it was already linked.

### Functional
- Per project repo, a toggle "Sync issues with this board". On: backfill open issues, then follow
  webhooks. Off: stop syncing; linked tasks stay as plain local tasks (link removed).
- A repo's issues sync into **at most one project** (see ADR-I04).
- Field mapping:

| Task | Issue | Direction |
|---|---|---|
| title | title | both |
| description | body | both |
| tags | labels (by name) | both; unknown label → new project tag with the label's colour |
| status category `done` ⇄ not done | state `closed` ⇄ `open` | both. Closed → first `done` status; reopened → first `todo` status (else first status). Moving a task into / out of a `done` status closes / reopens. Moves between non-done statuses stay local. |
| priority, dates, estimate, position, archived | — | local only |

- New open issue (webhook or backfill) → task at the end of the first `todo` status.
- Issue deleted on GitHub → task deleted. Issue transferred out → link removed, task kept.
- Deleting a linked task on the board is local: the issue stays open on GitHub and is ignored from
  then on (edits, reopen and reconcile don't re-create the task). Deleting or transferring the issue
  on GitHub clears that. See ADR-I07.
- Card and task panel show `owner/repo#12` linking to the issue, plus a sync error if pushing failed.
- Pull requests are ignored (GitHub's issues API also returns PRs).

Pull requests that name a task key are linked, and blocked-by lines become dependencies: see
agent-queue.md step 5.

Out of scope now: comments (board has none yet), assignees (no project members yet), milestones,
issue types, sub-issues, authoring as the user instead of the App bot (ADR-I05).

### Non-functional
- A board edit reaches GitHub within seconds when GitHub is up, and is **never lost** when it isn't.
- A webhook is never lost if factory is down; processing is idempotent (GitHub redelivers, delivers
  out of order).
- No sync loops: our own push echoing back as a webhook changes nothing.
- App private key stays in the gateway only (ADR-F03).
- Rate limit: one installation token = 5 000 req/h; backfill of a 1 000-issue repo ≈ 10 requests.

## Architecture

```mermaid
graph TD
    GH["GitHub"] -- "issues / label webhook (HMAC)" --> GW["auth-gateway<br/>POST /github/webhook"]
    GW -- "publish, confirm + mandatory" --> MQ[["RabbitMQ<br/>exchange github (topic)<br/>queue factory.github"]]
    F["factory sync worker"] -- "consume, manual ack" --> MQ
    F -- "read/write" --> T[("tasks, task_github,<br/>github_outbox")]
    API["factory API<br/>(task edits)"] -- "same tx" --> T
    F -- "POST /internal/installations/{id}/token<br/>(internal port + secret)" --> GW
    F -- "REST: issues, labels" --> GH
```

```mermaid
sequenceDiagram
    participant U as Board
    participant F as factory API
    participant DB as Postgres
    participant W as sync worker
    participant G as auth-gateway
    participant GH as GitHub
    U->>F: PATCH task (title) / move to Done
    F->>DB: UPDATE tasks; UPSERT github_outbox(task_id) — one tx
    F-->>U: 200
    W->>DB: claim outbox row (SKIP LOCKED)
    W->>G: token for installation
    W->>GH: PATCH /repos/o/r/issues/12 {changed fields only}
    GH-->>W: issue (updated_at)
    W->>DB: snapshot := pushed values; delete outbox row
    GH-->>G: webhook issues.edited (our own change)
    G->>W: RabbitMQ issues.edited
    W->>DB: apply: remote == snapshot → no-op
```

## Data model

Webhook events are not stored by the gateway; they travel through RabbitMQ (ADR-I01).

Factory migration 000003:

```sql
ALTER TABLE project_repos ADD COLUMN issues_sync BOOLEAN NOT NULL DEFAULT false,
                          ADD COLUMN issues_synced_at TIMESTAMPTZ,      -- last full reconcile
                          ADD COLUMN issues_sync_error TEXT;            -- e.g. permission not accepted
-- ADR-I04: a repo syncs into one project at most
CREATE UNIQUE INDEX project_repos_issues_sync_one ON project_repos(github_repo_id) WHERE issues_sync;

-- 1:1 link task ↔ issue, plus the last state both sides agreed on (ADR-I03).
CREATE TABLE task_github (
    task_id         UUID PRIMARY KEY,
    project_id      UUID   NOT NULL,
    github_repo_id  BIGINT NOT NULL,
    issue_number    INT    NOT NULL,
    issue_node_id   TEXT   NOT NULL,           -- stable across transfers
    snapshot        JSONB  NOT NULL,           -- {title, body, state, labels[]} last synced
    remote_updated_at TIMESTAMPTZ NOT NULL,    -- drop events older than this
    push_error      TEXT,
    UNIQUE (github_repo_id, issue_number),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE,
    -- unallocating the repo removes links, tasks stay
    FOREIGN KEY (project_id, github_repo_id) REFERENCES project_repos(project_id, github_repo_id) ON DELETE CASCADE
);

-- Transactional outbox: one row per task with unpushed changes (coalesces rapid edits).
CREATE TABLE github_outbox (
    task_id       UUID PRIMARY KEY REFERENCES task_github(task_id) ON DELETE CASCADE,
    enqueued_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    attempts      INT NOT NULL DEFAULT 0,
    next_attempt  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ADR-I07: issues whose task was deleted on the board (migration 000039)
CREATE TABLE github_ignored_issues (
    project_id     UUID   NOT NULL,
    github_repo_id BIGINT NOT NULL,
    issue_number   INT    NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (github_repo_id, issue_number),
    FOREIGN KEY (project_id, github_repo_id) REFERENCES project_repos(project_id, github_repo_id) ON DELETE CASCADE
);

-- GitHub limits: label names ≤ 50, titles ≤ 256, bodies ≤ 65 536 chars.
ALTER TABLE tags DROP CONSTRAINT tags_name_check, ADD CHECK (length(name) BETWEEN 1 AND 50);
```

Linked tasks additionally validate title ≤ 256 and description ≤ 65 536 in the API.

## API changes

Factory (public, via Traefik):

| Method | Path | Purpose |
|---|---|---|
| PATCH | `/projects/{id}/repos/{repo_id}` | `{"issues_sync": bool}`. On → 202 and backfill starts; 409 if another project syncs that repo. |
| POST | `/projects/{id}/repos/{repo_id}/resync` | Full reconcile now (also runs every 6 h). |
| POST | `/projects/{id}/tasks/{tid}/issue` | `{"repo_id"}`: create an issue from this task and link it. Repo must have sync on. |
| — | `GET /board`, task responses | gain `github: {repo, number, url, push_error}` or `null`. |
| DELETE | `/projects/{id}/tasks/{tid}` | 204 for linked tasks too: writes an ignored-issue tombstone, the issue stays open (ADR-I07). |

Gateway (internal port only, ADR-I02):

| Method | Path | Purpose |
|---|---|---|
| POST | `/internal/installations/{id}/token` | `{token, expires_at}`; header `Authorization: Bearer $INTERNAL_SECRET`. |

## Decisions

### ADR-I01: Webhook events reach factory through RabbitMQ
- **Context**: The App has one webhook URL, already served by the gateway (HMAC check, secret held
  there). Factory must get issue events reliably even when it is down or restarting. RabbitMQ is
  already in the stack; the user chose it for sync (2026-12-19).
- **Decision**: After the signature check, the gateway publishes `issues` / `label` events to the
  durable topic exchange `github`, routing key `<event>.<action>` (`issues.opened`), persistent,
  `MessageId` = `X-GitHub-Delivery`, header `installation_id`, body = the raw payload. It waits for
  the publisher confirm **and** publishes `mandatory`, so a message no queue holds is reported back;
  only then does it answer GitHub 204, otherwise 503. One confirm-mode channel, redialled after any
  error (`internal/events`). Factory (sync step 3) owns durable queue `factory.github` bound to
  `issues.*` and `label.*`, consumes with manual ack and prefetch, retries through a TTL retry queue
  (dead-letter back), and parks a message in `factory.github.parked` after 10 failures.
- **Alternatives**: *Postgres inbox table + LISTEN/NOTIFY* — no broker client, but the gateway would
  own a table factory consumes; started that way, switched at the user's request. *Gateway forwards
  over HTTP to factory* — factory down ⇒ 5xx ⇒ GitHub does not retry automatically; events lost.
  *Second webhook URL* — GitHub Apps have only one.
- **Consequences**: + durable, decoupled, other consumers can bind later (e.g. PR events for code
  generation), management UI shows backlog and parked messages. − broker down ⇒ webhooks answered
  503 and lost to GitHub's view (no auto-retry); the 6 h reconcile (ADR-I06) repairs. Before factory
  first declares its queue, events are unroutable ⇒ 503 — harmless, enabling sync backfills.
  Board → GitHub pushes stay in a Postgres outbox: they must commit atomically with the task edit,
  which a broker publish can't.

### ADR-I02: Factory gets installation tokens from a gateway-internal endpoint
- **Context**: ADR-F03 kept the App key in the gateway and planned this endpoint for when factory needs
  GitHub write access. That's now.
- **Decision**: Gateway listens on a second port (`:8081`) that Traefik has no router for, serving
  `POST /internal/installations/{id}/token`, checked against a shared secret (`./secrets/internal.token`,
  mounted in both). Factory caches each token until 5 min before expiry. The gateway only mints for
  installations that are not suspended.
- **Alternatives**: *Route on the public port under `/internal`* — one listener, but Traefik's
  `/api` prefix rule would publish it; one misconfigured rule from leaking repo write tokens.
  *Factory holds the App key* — no hop, but two services can mint write tokens for every install.
- **Consequences**: + key and minting stay in one place; internal endpoint unreachable from outside
  even if the secret leaked. − one more secret to provision; gateway down ⇒ pushes queue up (outbox
  keeps them).

### ADR-I03: Three-way merge against a per-link snapshot; transactional outbox for pushes
- **Context**: Both sides can change the same issue; our pushes come back as webhooks; webhooks arrive
  late or out of order.
- **Decision**: `task_github.snapshot` holds the last values both sides agreed on. Applying an issue
  event: drop it if `updated_at < remote_updated_at`; for each mapped field, if remote ≠ snapshot,
  remote changed it → write it to the task and the snapshot. Pushing: for each field, if task ≠
  snapshot, the board changed it → send only those fields; on success write them into the snapshot.
  Board writes to synced fields upsert `github_outbox(task_id)` in the same transaction as the task
  update. Both directions run under the existing project row lock.
- **Alternatives**: *Last-writer-wins on whole issue by timestamp* — simpler, but an unrelated remote
  edit (label) silently reverts a pending local title change. *Ignore echoes by remembering our own
  request ids* — GitHub webhooks carry no correlation id.
- **Consequences**: + no loops (echo = remote equals snapshot), unrelated edits on both sides merge,
  pushes survive outages. − same field edited on both sides between syncs: GitHub wins on the next
  event (stated in the UI as "last change on GitHub wins"). Labels merge as sets (added/removed
  relative to snapshot), so concurrent label edits both survive.

### ADR-I04: A repo's issues sync into one project
- **Context**: Factory allows one repo in several projects. An issue mirrored into two boards would
  need two links and fan-out pushes, and two boards could fight over the issue's state.
- **Decision**: Partial unique index: `issues_sync` true for at most one `project_repos` row per repo.
  The repo can still be allocated to other projects without issue sync.
- **Alternatives**: *Mirror into every project* — more flexible, but two boards closing/reopening the
  same issue is confusing and multiplies conflict cases.
- **Consequences**: + one owner per issue. − turning sync on in project B while A has it → 409 with
  "synced with project A" (name shown only if the user owns A; otherwise "another project").

### ADR-I05: Changes on GitHub are made by the App (bot), not as the user
- **Context**: Pushes run in the background worker, possibly hours after the edit (outbox retries),
  when the user's 8 h token may have expired.
- **Decision**: Use installation tokens; issues/edits show as `<app-slug>[bot]`. Created issues end
  with a line "Created from Oido board by @login". The backend's
  commits and PRs follow the same rule (auth.md ADR-004).
- **Alternatives**: *User-to-server tokens* — authored as the user, but the worker needs refresh
  tokens and breaks when the user revokes; and only works while that user exists.
- **Consequences**: + reliable background pushes. − GitHub history shows the bot; revisit with teams.

### ADR-I06: Reconcile on enable, on demand and every 6 h
- **Context**: Webhooks can be missed (App webhook disabled, gateway down beyond GitHub's retries,
  permission not yet accepted).
- **Decision**: Backfill on enable (open issues); afterwards incremental `GET /issues?state=all&since=
  issues_synced_at` every 6 h and on "Resync", applying through the same merge path as webhooks.
- **Consequences**: + self-heals. − up to 6 h stale if webhooks break silently; "Resync" for now.

### ADR-I07: Deleting a linked task leaves an ignored-issue tombstone
- **Context**: Most tasks are linked. Deleting only the row is undone by the next issue event or
  reconcile (`ApplyIssue` → `importIssue`), so delete used to answer 409 and archived linked tasks
  could never be removed.
- **Decision**: Delete stays local, like archive: the issue is never closed or deleted. In the same tx
  as the delete, `github_ignored_issues (repo, issue)` gets a row (migration 000039);
  `importIssue` skips such issues, for webhooks and reconcile alike. Issue `deleted`/`transferred`
  removes the row; unallocating the repo cascades it away.
- **Consequences**: + archived linked tasks can be removed. − no un-ignore on the board: a reopened
  issue stays hidden. − re-allocating the repo forgets the tombstones and re-imports open issues.

## Security
- Issue titles/bodies/label names are untrusted: stored as text, rendered as text (Markdown rendering,
  when added, without raw HTML); size limits as above.
- Webhook signature checked before anything is published; payloads are only parsed by factory.
- Internal token endpoint: separate port with no Traefik router + shared secret + only non-suspended
  installations. Tokens never reach the browser or logs.
- Authorization: sync can only be enabled on a repo already allocated to the user's project, which
  already required the user's access to the installation (factory.md).
- A repo removed from the installation cascades `project_repos` → `task_github` (links removed,
  tasks kept).

## Setup the user must do on GitHub
1. App settings → Permissions → Repository → **Issues: Read and write**.
2. Subscribe to events **Issues** and **Label**.
3. Each installation owner accepts the new permissions (GitHub emails them / shows a banner). Until
   then the repo shows "Accept the new Issues permission on GitHub" (`issues_sync_error`).

## Risks

| Risk | Mitigation |
|---|---|
| Permission not accepted yet → 403 on every call | Per-repo `issues_sync_error`, shown on the overview page; worker backs off. |
| Queue grows when factory is down long | Durable queue; backlog visible in RabbitMQ UI; processing is idempotent. |
| RabbitMQ down | Webhooks get 503 (logged with delivery id); reconcile repairs issues, and open PRs are re-read every 15 min; GitHub UI can redeliver. |
| Bulk edits on GitHub (e.g. 500 issues relabelled) | Worker processes in batches; board refresh shows them on next load. |
| Same field edited on both sides | GitHub wins; documented, shown in UI. |
| Board limit 5 000 tasks | Open-only import; sync refuses to backfill past the limit with a clear error. |
| Message contract between services | Routing keys, headers and body documented here (ADR-I01). |

## Build order
1. ✅ Gateway: `internal/events` publisher (confirm + mandatory, redial), webhook publishes
   `issues`/`label`, internal listener `:8081` with `POST /internal/installations/{id}/token`
   (shared secret `secrets/internal.token`, optional `repository_ids`/`permissions` scope).
   Tests: `internal/api/internal_test.go` (fake GitHub, real Postgres + RabbitMQ).
   **User**: App permission Issues R/W + events Issues, Label.
2. ✅ Factory: migration 000003; `internal/github` (gateway token cache scoped to one repo with
   issues:write, 401 → re-mint once, repos by id, pagination, PRs skipped, rate-limit RetryAfter,
   EnsureLabel); `internal/ghsync.Merge` (pure three-way merge, table-tested).
   Worker rules that follow from Merge: on a webhook, apply `Local`, set snapshot = remote, enqueue
   the outbox if `Remote` isn't empty; on push, GET the issue first, merge, apply `Local`, PATCH
   `Remote`, snapshot = `Merged`. Drop events older than `remote_updated_at`.
3. ✅ Factory `internal/syncer`: consumer (`factory.github` ← `issues.*`, `label.*`; nack → 
   `factory.github.retry` 30 s TTL → back; after 10 deaths → `factory.github.parked`), outbox pusher
   (lease 2 min, backoff 10 s·2ⁿ ≤ 1 h or GitHub's Retry-After, `push_error` on the link), reconcile
   every 6 h / on enable / Resync / label edited-deleted. Outbox is filled by **DB triggers** on
   tasks (title, description, done ⇄ not-done moves), task_tags, tag renames and status category
   changes; the worker's own writes set `factory.github_sync` so they don't echo. Push holds the
   project lock across GET+PATCH (ponytail: ~1 s write block per push). No board status for the
   wanted state (e.g. no done column) → the task stays put and the snapshot keeps the board's state,
   so nothing flips back on GitHub.
   API: `PATCH …/repos/{repo_id}` `{issues_sync}`, `POST …/repos/{repo_id}/resync`,
   `POST …/tasks/{tid}/issue` `{repo_id}`; `GET /board` gains `github: {task_id: link}`, `GET task`
   gains `github`; linked tasks: delete → 204 + ignored-issue tombstone (ADR-I07), title ≤ 256 / description ≤ 65 536.
   Tests: `internal/syncer/syncer_test.go` (fake GitHub, dev Postgres + RabbitMQ),
   `internal/api/sync_test.go`. Verified live: signed webhook → Traefik → gateway → RabbitMQ →
   factory consumer → acked.
4. ✅ Storefront: sync toggle + error on project overview, `owner/repo#n` on cards and panel,
   "Create issue in…" in the panel.
   Built: switch + Resync + stored error per repo on the project overview (`issue-sync.tsx`);
   `repo#n` badge on cards (warning icon on push error); panel: issue link, push error, "Create
   issue in…" (repos syncing into the project), delete enabled for linked tasks too (OSF-84: the issue stays open, ADR-I07).
