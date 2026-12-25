# Agent Work Queue: Dependencies, Ranking, Ready Gate, Claims — Design

Status: **Accepted** (2026-12-20). `agent_ready` is now `agent_role` (pipeline.md step 2). Built: steps 1–5 (dependencies, ready gate and rank, triage questions, tokens and claims, GitHub link-up).
Builds on board.md (tasks, statuses), triage.md (Jev, job and run tables) and github-issues.md.

Goal: an LLM coding agent asks the factory "what next?", gets exactly one task that is unblocked,
well specified and the most important one left, works it, and hands it back for review. No person has
to pick tickets by hand.

## What is missing today

| Need | Today | Gap |
|---|---|---|
| Dependencies | none; board.md puts blocked-by in phase 3 | no way to say "OSF-12 needs OSF-9 first" |
| Prioritisation | `priority` enum (triage fills blanks) + manual card position | no single rank across columns; due dates and "unblocks N tasks" ignored |
| Readiness | a column name | nothing says a task is specified well enough for an agent (acceptance criteria, scope) |
| Hand-out | none | two agents would grab the same task; a crashed agent holds it forever |
| Agent identity | session cookie via forwardAuth only | an agent can't authenticate; no audit of which agent did what |
| Hand-back | none | no branch/PR link, no "done by agent, needs review" step |

## Requirements

Functional
- **Dependencies:** task A *blocked by* task B, same project, many-to-many, no cycles. Shown on card
  and sheet. Imported from GitHub where the issue body says `blocked by #N` / `depends on #N`.
- **Ready gate**, all of:
  1. in a column flagged `agent_ready` (e.g. a new "Ready" column, category `todo`);
  2. every blocker is in a `done` column;
  3. priority is not `none`;
  4. no open **blocking** triage suggestion on the task: a duplicate, a not-a-ticket, or `actionable = false`.
     Tag, priority, column and dependency suggestions are advisory: the card shows them, nothing waits on them (a refine hand-back also marks open actionable, priority and dependency ones `superseded`);
  5. Jev says the ticket is *actionable* (new triage question, below), or a person overrode it;
  6. not archived, not claimed.
- **Rank** of ready tasks, first wins: priority → overdue/due soon → number of tasks it unblocks
  (transitively) → board position. Deterministic, explainable in the UI ("why is this next?").
- **Claim:** `POST …/agent/claim` returns the top ready task and leases it to the caller (30 min,
  renewed by heartbeat). The task moves to the first `active` column. Expired lease → task returns to
  its ready column with a note.
- **Hand-back:** `complete` with `{branch, pr_url, summary}` moves the task to the next `active` column after the one it was claimed in (In progress → Review;
  it stays put if none), never `done` (a person or CI closes it); `release` with `{reason}` returns it and, for "needs
  info", moves it to the Needs-info column.
- **Agent tokens:** per-project tokens, created and revoked by the owner, scoped to the queue
  endpoints only.

Non-functional
- Claim is race-free under N concurrent agents (one task, one holder).
- Claim < 50 ms for a 1 000-task board.
- Every claim/heartbeat/complete/release is logged (who, when, what), same audit spirit as
  `triage_runs`.
- Tokens: shown once, stored hashed, never logged. A token never reaches other projects or owner
  endpoints.

Out of scope: running the agents (the factory only hands out work; `osf run` routes each claim to
a checkout, agent-runner.md), cost budgets per agent, assignees for humans. A claim can say which
repos it has checkouts of (`?repos=`), and issue tasks of other repos are skipped.

## Architecture

```mermaid
graph TD
    Agent["LLM agent<br/>(Claude Code etc.)"] -- "Bearer agent token" --> T["Traefik /api/factory/agent/*"]
    T --> F["factory: agent API"]
    F -- "project lock, SKIP LOCKED" --> Q[("ready_tasks view<br/>task_claims")]
    Q --- D[("task_dependencies")]
    Q --- TK[("tasks, board_statuses")]
    TR["triage worker"] -- "actionable + dependency answers" --> TK
    TR -- "dependency suggestions" --> D
    F -- "complete: link PR" --> GH["GitHub sync"]
    UI["board UI"] -- "deps, Ready column, tokens" --> F
```

Claim flow:

```mermaid
sequenceDiagram
    participant A as Agent
    participant F as factory
    participant DB as Postgres
    A->>F: POST /agent/claim (token → project)
    F->>DB: BEGIN; lock project row
    F->>DB: SELECT … FROM ready_tasks ORDER BY rank LIMIT 1
    F->>DB: INSERT task_claims (lease 30 m); move task to first active column; log
    F->>DB: COMMIT
    F-->>A: 200 {task, description, blockers_done, repo, lease_until}
    loop every ≤ 10 min
        A->>F: POST /agent/claims/{id}/heartbeat
    end
    A->>F: POST /agent/claims/{id}/complete {branch, pr_url, summary}
    F->>DB: move to review column; delete claim; log
```

The project row lock (ADR-B02) already serialises board writes, so claim takes the same lock;
no `SKIP LOCKED` acrobatics needed per project. A reaper goroutine (same loop style as the triage
worker) expires leases.

### Reaper and watchdog

The reaper (`ReapClaims`, every 30 s) is the only thing that moves a stuck ticket: it hands a claim
back once its lease ran out. On the same ticker, every 5 minutes and after the reaper, the watchdog
(`factory/internal/api/watchdog.go`, OSF-136, ADR-Q10) flags tickets that sit still. It tells people and
changes nothing else. Flags live in `task_flags(task_id, kind, since)`, `since` being when the ticket
got stuck, and are deleted at the first run where the condition no longer holds (so up to 5 minutes
later, also when the ticket is closed or archived).

| Kind | Set when | Default | Cleared when |
|---|---|---|---|
| `lease_stale` | the lease ran out and the reaper, which ran just before, could not hand the ticket back | – | it is handed back or completed |
| `no_pr` | claimed for coding for over N hours, no open or merged PR | 4 h | a PR appears, or the claim ends |
| `feedback_loop` | N `pr.feedback` rounds since the last merge, and no healthy PR | 3 (the 4th parks it) | every open PR is healthy (no failing or running check on the newest push, no changes requested), or it is merged |
| `waiting_review` | unclaimed for over N days in one active column before the merge: any but the first, or the first with an open PR | 3 d | it moves or is claimed |
| `waiting_qa` | the same in the `on_merge` column or an active one after it (without one: from the first active column with a `deploy_env`) | 3 d | it moves or is released |

Setting a flag, its audit event (`task.flag`, cleared: `task.unflag`) and its notification commit
together, under the project lock. A flag that still holds is left alone, so each instance notifies
once. It goes to the assignees, the watchers and the developer whose agent holds the ticket; when that
is nobody, to the project owner. Inserts and deletes send the board's `change` event.

A lease that runs out normally never shows as `lease_stale`, because the reaper gets to it within 30 s.
The flag means that handing back itself fails; look for `claim reaper failed` in the logs.

Time in a column comes from `task_column_since`, kept by a trigger on `tasks`, so every way of moving a
ticket counts. Tickets from before migration 000050 count from that migration.

Shown as chips on the card and list row, the board's "Needs attention" filter (`?attention=1`, which
also loads flagged tickets beyond a column's loaded pages) and the Work view's rows. Tests:
`TestFlagChanges` (every kind, with an injected clock), `TestWatchdogFlow` (against Postgres).

Reads and writes on the agent listener are split. Reads need any token and no claim: its own
live claims (`GET /agent/claims`), `GET /agent/tasks` and `GET /agent/tasks/{key}` (MCP `list_tasks`,
`get_task`); attachment content is the exception and needs the claim. Writes are the claim
lifecycle (`claim`, `heartbeat`, `complete`, `release`, `comments` on a held ticket), filing
follow-ups (capped per day, ADR-Q06), archiving by key (any token, capped per hour, never over a
claim, ADR-Q09) and editing by key (`PATCH`, `tasks_write` tokens only, ADR-Q08). Every write
takes the project lock and is audited as the agent's token. Deleting a task is not an agent write
at all (ADR-Q09).

## Data model (migration 000006)

```sql
CREATE TABLE task_dependencies (
    project_id  UUID NOT NULL,
    task_id     UUID NOT NULL,   -- the blocked one
    blocker_id  UUID NOT NULL,
    source      TEXT NOT NULL CHECK (source IN ('user', 'github', 'triage')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (task_id, blocker_id),
    CHECK (task_id <> blocker_id),
    FOREIGN KEY (project_id, task_id)    REFERENCES tasks(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, blocker_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE
);
CREATE INDEX task_dependencies_blocker_idx ON task_dependencies(blocker_id);

ALTER TABLE board_statuses ADD COLUMN agent_ready BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE tasks ADD COLUMN actionable BOOLEAN;  -- NULL = not judged; set by triage or a person

CREATE TABLE agent_tokens (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id  UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 50),
    hash        BYTEA NOT NULL UNIQUE,   -- sha256(token); token = 'osf_' + 32 random bytes
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at TIMESTAMPTZ,
    revoked_at  TIMESTAMPTZ
);

CREATE TABLE task_claims (
    task_id      UUID PRIMARY KEY,
    project_id   UUID NOT NULL,
    token_id     UUID NOT NULL REFERENCES agent_tokens(id),
    from_status  UUID NOT NULL,          -- where it goes back on expiry/release
    lease_until  TIMESTAMPTZ NOT NULL,
    claimed_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE
);
CREATE INDEX task_claims_lease_idx ON task_claims(lease_until);

CREATE TABLE agent_events (           -- audit: claim, heartbeat, complete, release, expire
    id          BIGSERIAL PRIMARY KEY,
    project_id  UUID NOT NULL,
    task_id     UUID NOT NULL,
    token_id    UUID,
    kind        TEXT NOT NULL,
    detail      JSONB NOT NULL DEFAULT '{}',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

Cycle check: on insert, a recursive CTE from `blocker_id` over `task_dependencies` must not reach
`task_id`; run inside the project lock, so two concurrent inserts can't form a cycle together.

Ready + rank, one sqlc query (a view is optional):

```sql
-- ready: agent_ready column, unblocked, prioritised, actionable, no blocking open suggestion, unclaimed
WITH RECURSIVE downstream AS (           -- tasks each candidate unblocks, transitively
    SELECT blocker_id AS root, task_id FROM task_dependencies WHERE project_id = $1
    UNION
    SELECT d.root, td.task_id FROM downstream d JOIN task_dependencies td ON td.blocker_id = d.task_id
)
SELECT t.*, (SELECT count(*) FROM downstream WHERE root = t.id) AS unblocks
FROM tasks t JOIN board_statuses s ON s.id = t.status_id
WHERE t.project_id = $1 AND s.agent_ready AND t.archived_at IS NULL
  AND t.priority <> 'none' AND t.actionable IS TRUE
  AND NOT EXISTS (SELECT 1 FROM task_claims c WHERE c.task_id = t.id)
  AND NOT EXISTS (SELECT 1 FROM task_dependencies d JOIN tasks b ON b.id = d.blocker_id
                  JOIN board_statuses bs ON bs.id = b.status_id
                  WHERE d.task_id = t.id AND bs.category <> 'done')
  AND NOT EXISTS (/* open triage suggestion on t */ …)
ORDER BY t.priority,                                   -- enum order = urgent first
         (t.due_at IS NOT NULL AND t.due_at <= current_date + 3) DESC, t.due_at NULLS LAST,
         unblocks DESC, s.position, t.position
LIMIT 1;
```

## API

Owner (session) endpoints:

| Method | Path | Purpose |
|---|---|---|
| PUT/DELETE | `/projects/{id}/tasks/{tid}/blockers/{bid}` | add / remove dependency. 409 on cycle, 404 cross-project. |
| GET | `/projects/{id}/board` | adds `deps: [[task_id, blocker_id]…]`, `ready: [task_id…]` (ranked), `claims: {task_id: {agent, lease_until}}` |
| PATCH | `/projects/{id}/statuses/{sid}` | `agent_ready: bool` |
| PATCH | `/projects/{id}/tasks/{tid}` | `actionable: bool \| null` (person overrides Jev) |
| PUT | `/projects/{id}/filing-caps` | owner: `{per_token, per_project}`, 1 ≤ per_token ≤ per_project ≤ 2000 → 200 project; audited `project.filing_caps` old → new (ADR-Q06) |
| PUT | `/projects/{id}/watchdog` | owner: `{no_pr_hours (1-720), feedback_rounds (1-3), waiting_review_days, waiting_qa_days (1-90), disabled: [kind]}`, replaces the settings → 200 project; audited `project.watchdog` old → new (ADR-Q10). `GET /board` carries `flags: {task_id: [{task_id, kind, since, status_id}]}` |
| GET | `/projects/{id}/ready` | ranked ready list with the reason for each place, and a "why not ready" for the rest |
| POST/GET/DELETE | `/projects/{id}/agent-tokens[/{tok}]` | create `{name, tasks_write?}` (token shown once), list (with `tasks_write`), revoke (ADR-Q08) |

Agent (Bearer token) endpoints, the token fixes the project:

| Method | Path | Purpose |
|---|---|---|
| POST | `/agent/claim` | 200 task + description + blocker summaries + repos, or 204 nothing ready. If only the main-green gate held coding tasks back, the 204 has `X-Claim-Reason: main_red: owner/a, owner/b`; when coding work is ready but held by an enforced WIP limit, `X-Claim-Reason: wip_full: <status>` (board.md "WIP limits"); `?main_gate=off` skips the gate for this claim (pipeline.md ADR-P10). `?repos=a/x,b/y`: only board tasks and issues of these repos (empty: board tasks only; not a project repo → 400). `?role=code` (default), `refine` or `any` (first ready entry of either role by rank; agent-runner.md). The 200 body carries `claim_id` (fencing token, below), `refinement`, `feedback`, `comments`, `attachments`, `repo_bases` and `branch`. `?role=refine&key=OSF-9`: exactly that ticket if ready for refining (MCP `refine_bulk`); 404 not in this project, 409 claimed, 422 not ready |
| POST | `/agent/claims/{tid}/heartbeat` | renew lease; 410 if expired/stolen. Also `complete`, `release`, `comments` and `attachments/content` take `?claim=<claim_id>` (below) |
| POST | `/agent/claims/{tid}/complete` | `{branch?, pr_url?, summary}` → review column |
| POST | `/agent/claims/{tid}/release` | `{reason: "needs_info"\|"blocked"\|"failed", note, blockers?}`. `blockers` (1-20 task keys) required with `blocked`, refused with any other reason; an unknown key → 400, claim kept |
| POST | `/agent/tasks` | `{title, description?, from?}` → 201 `{id, key}`: a follow-up, filed at the top of the first `todo` column (newest first, board.md ADR-B08) with no priority and actionability unjudged, so it reaches the queue only via triage or a person; `from` = task it came from (same project); at most `filing_per_token` (default 20) per token and `filing_per_project` (default 100) across the project per 24 h, split parts included; past either, 429 with `Retry-After` and the reset time in the body (ADR-Q06) |
| GET | `/agent/tasks` | read-only, any token, no claim: the token's project's tasks, archived ones left out, newest first (by number) → 200 `{tasks: [{number, key, title, status, status_id, priority, updated_at}], next_cursor, note}`. `?status=` a column id or name of this project, `?priority=` urgent\|high\|normal\|low\|none, `?q=` text in title or description (literal, case-insensitive), `?limit=` 1-50 (default 25), `?cursor=` the previous page's `next_cursor` (`""` = last page). Unknown column, bad priority, limit or cursor → 400. MCP `list_tasks` |
| GET | `/agent/tasks/{key}` | read-only, any token, no claim: one task of the token's project (archived included) → 200 with description, status, priority, dates, `tags` (names), `blockers` (`[{key, title, status, done}]`), `github` link, `attachments` (`[{path, size, missing}]` as in a claim, no content: downloading still needs a claim), `refinement`, the newest 50 `comments` and the data `note`. A key of another project → 404, like an unknown one. MCP `get_task` (text fenced as data) |
| PATCH | `/agent/tasks/{key}` | tokens with `tasks_write` only (403 otherwise, before the body is read): the board PATCH's fields and validation, plus `status_id` (moves it to the top of that column like `…/move`); `actionable` → 400; 404 not a ticket of this project; 409 while another token holds a live claim → 200 `{key, title, status_id, priority, due_at}`; audited `task.update` / `task.move` as the agent (ADR-Q08). `archived: true` draws on the archive cap below (429) |
| POST | `/agent/tasks/{key}/archive` | any token of the project, no body, no claim: sets `archived_at` through `updateTaskTx`, the board toggle's path → 200 `{key, title, status_id, priority, due_at, archived_at}`, audited `task.update {archived: true, fields: [archived]}` as the agent. Already archived → 200, nothing recorded, no cap charge. 404 not a ticket of this project; 409 while any claim row is on the task (the caller's own too); 429 + `Retry-After` and the reset time in the body past 60 archives per token per rolling hour (`maxArchivesPerHour`, PATCH and POST together). No agent route deletes a task (ADR-Q09). MCP `archive_task` |

## Triage additions (questions.go / decide.go)

| id | type | asks | use |
|---|---|---|---|
| `actionable` | noul | Could an engineer start on `ticket` without asking anything, and tell when it is done? | ≥ 0.7 → `actionable = true`; ≤ 0.3 → false + move to Needs info (if hinted); between → suggestion |
| `dep_<id>` | noul per candidate (reuse dup FTS candidates) | Must `existing_ticket` be finished before work on `ticket` can start? | ≥ 0.85 → edge applied (source `triage`, Undo removes it; a cycle → suggestion); ≥ 0.7 → suggestion |

Re-triage `actionable` when the description changes (trigger on `UPDATE OF description`, only for
tasks not claimed).

## Decisions

### ADR-Q01: Dependencies as an edge table, ready computed at read time
- **Context:** "blocked" changes whenever any blocker moves; storing it means updating many rows on
  every move.
- **Decision:** `task_dependencies` edges; readiness and `unblocks` computed in the claim query.
- **Alternatives:** a `blocked` flag kept by triggers (fast reads, fragile fan-out writes);
  GitHub sub-issues/tracked-by as source of truth (only for linked tasks).
- **Consequences:** + one source of truth, cheap writes. − recursive CTE per claim; fine at 1 000
  tasks, add a materialised `unblocks` count if a board reaches 10 k.

### ADR-Q02: Explicit rank formula, not an LLM ranking
- **Context:** agents and people must agree on "what's next" and see why.
- **Decision:** fixed lexicographic order: priority, due, unblocks, board position. Board position is
  the human override: drag a card up within the Ready column.
- **Alternatives:** weighted score (tunable but opaque, needs weights nobody owns); Jev ranking
  (non-deterministic order, cost per claim).
- **Consequences:** + deterministic, testable, explainable. − can't express "this cheap win first"
  except by dragging or bumping priority.

### ADR-Q03: Ready = column flag + computed gate
- **Context:** people need a place to stage work; machines need hard rules.
- **Decision:** a status flag `agent_ready` plus the computed gate. A task in Ready that fails the
  gate is shown greyed with the reason.
- **Alternatives:** gate only, any `todo` column (agents grab half-written tickets); column only
  (blocked tasks handed out).
- **Consequences:** + human stays in the loop for "go", machine checks the rest. − one more setting.

### ADR-Q04: Leases under the project lock
- **Context:** N agents, one task each, crashes must not strand tasks.
- **Decision:** claim takes the project row lock, picks rank 1, inserts a 30 min lease; heartbeat
  renews; a reaper returns expired claims to `from_status`. A task moved by a person while claimed
  drops the claim (agent's next heartbeat gets 410).
- **Fencing token:** every claim is a new `task_claims` row with an identity `claim_id`, returned by
  `POST /agent/claim`. Heartbeat, complete, release, comments and attachment downloads take
  `?claim=<claim_id>`; a mismatch is 410, so an old run can't act on a newer claim of the same token
  (one daemon uses one token for every slot). A non-number is 400. Without `claim` nothing is checked,
  for osf binaries that predate it (ponytail: make it required once every supported osf sends it).
  The project lock itself is unchanged.
- **Alternatives:** `SKIP LOCKED` over tasks (no global order across agents); Redis locks (second
  source of truth).
- **Consequences:** + strict rank order, same lock as the board. − claims serialise per project;
  fine until dozens of agents per project.

### ADR-Q05: Project-scoped agent tokens in factory
- **Context:** agents have no browser session; forwardAuth only knows cookies.
- **Decision:** `osf_` tokens, sha256-hashed in `agent_tokens`, checked by factory on a separate
  `/agent/*` router that Traefik forwards without forwardAuth. The token resolves the project; owner
  endpoints still require a session.
- **Alternatives:** gateway-issued tokens (one auth owner, but the gateway knows nothing about
  projects); GitHub App installation tokens (identity of the repo, not of an agent).
- **Consequences:** + least privilege, revocable per agent, audit per token. − a second auth path in
  factory; must be tested for cross-project access and constant-time compare.

### ADR-Q06: Filing caps are project settings, per token and per project
- **Context:** follow-ups were capped at a hard-coded 20 per token per 24 h. Agents that split work
  hit it; minting more tokens multiplied the allowance; the 429 didn't say when to retry. Every
  filed task is also a triage job (a model call), so a flood costs money, not only board clutter.
- **Decision:** `projects.filing_per_token` (default 20) and `filing_per_project` (default 100),
  `1 ≤ per_token ≤ per_project ≤ 2000` (migration 000031), set by the owner with
  `PUT /projects/{id}/filing-caps`. `checkFilingCaps` counts `agent.file` events of the last 24 h
  under the project lock, for both `POST /agent/tasks` and refine splits. The 429 carries
  `Retry-After` and an RFC3339 reset time in the body, which `osf` and its MCP tools print as-is.
- **Alternatives:** per-token overrides (more UI, still no project bound); an env var (not
  owner-tunable); a project cap alone (one runaway agent starves the rest).
- **Consequences:** + owners tune room for splitting agents; tokens can't multiply the allowance.
  − a project with more than five busy tokens now stops at 100 a day unless the owner raises it.
  The reset time is when one slot frees, so a split needing several slots may have to wait longer.

### ADR-Q07: One login per repo checkout, picked by origin
- **Context:** a token is one project's (ADR-Q05), but `osf` kept one token per machine
  (`~/.config/osf/config.json`). A developer with repos in two projects got the same project from
  `osf mcp` in both, whichever login was last; the connect page also preselects the first project,
  so a quick Approve often picked the wrong one.
- **Decision:**
  - Config keeps a token per repo: `{"url","token","repos":{"owner/name":{"url","token"}}}`.
    `osf login` inside a checkout saves under its origin (`originRepo`, as `osf run` maps
    checkouts); outside one it saves the top-level default. Files from before load unchanged.
  - Resolution, every command: `OSF_TOKEN`/`OSF_URL` → `repos[origin of the cwd's checkout]` → the
    default. Errors name the repo when it has no login of its own and no default exists.
  - `osf login` sends `client.repo` (owner/name, validated like the other client fields; stored in
    the existing `agent_logins.client` JSON, no migration). `GET /agent-logins/{code}` returns
    `suggested_project_id`: the approver's project that has that repo, if exactly one. The connect
    page preselects it and shows the repo; with no match and more than one project nothing is
    preselected, so the approver must choose.
  - `osf mcp` reads its directory's login again before each tool call while it holds no ticket,
    so a login made while it runs applies from the next claim; a held ticket keeps its token.
  - `osf run` needs nothing new: one daemon per project, each started in that project's checkout,
    resolves its own token; `--repo` stays for extra repos of the same project.
- **Alternatives:** user-wide tokens with the project taken from the repo on each call (undoes
  ADR-Q05's least privilege, touches every `/agent/*` route); a token in `<repo>/.osf/` (agents
  read the checkout, so the secret lands in their context; lost per clone and worktree);
  `OSF_TOKEN` in `.mcp.json` `env` (a secret in a committed file). The env override stays for CI.
- **Consequences:** + `osf mcp` and `osf next` pick the right project in each repo with no flags;
  approval can't silently land on the first project when the repo is known. − one login per repo
  (a project with five repos takes five approvals, or one default login); a repo in two
  projects gets no suggestion and the person picks; a fork with a different origin needs its own
  login.

### ADR-Q08: Editing tasks is a per-token grant
- **Context:** agents could only touch the ticket they hold (complete, release, comments) or file
  follow-ups. Some work (grooming the backlog, fixing a due date) needs edits to other tickets.
- **Decision:** `agent_tokens.tasks_write` (migration 000043, default false: existing tokens can't)
  is chosen when the token is minted: `tasks_write` on `POST /projects/{id}/agent-tokens` or on the
  login approval (`agent_logins.tasks_write` carries that choice to the poll that mints). `PATCH /agent/tasks/{key}` shares
  `updateTaskTx` / `moveTaskTx` with the board, so validation and ordering can't drift, and records
  as the agent. A ticket another token holds a live claim on is refused (409); `actionable` stays
  triage's and people's.
- **Alternatives:** a claim per edit (an edit isn't work to lease); every token may edit (one leaked
  token rewrites the board).
- **Consequences:** + least privilege kept; edits are audited per token. − the storefront has no
  checkbox for it yet: until then the flag is set through the API only.

### ADR-Q09: Agents archive, they never delete
- **Context:** backlog grooming by agents wants to take tickets off the board (duplicates, obsolete
  follow-ups). The board has two ways: the archive toggle (`archived_at`, reversible) and the hard
  delete. The hard delete writes an ignored-issue tombstone for a GitHub-linked task so the issue is
  never re-imported (github-issues.md ADR-I07), and cascades the task's `task_claims`, so another
  agent's lease and its work in flight would vanish without a release.
- **Decision:** `POST /agent/tasks/{key}/archive` for any token of the project, through
  `updateTaskTx` like the board toggle, so the feed reads the same (`task.update {archived: true}`
  as the agent). Refused (409) while any claim row is on the task: a claimed ticket is completed or
  released first. Capped per token at `maxArchivesPerHour` (60) per rolling hour, counted from the
  agent's `task.update {archived: true}` audit rows (index `audit_events_actor`), PATCH and POST
  together; past it 429 with `Retry-After`, the shape of the filing cap (ADR-Q06). Re-archiving is a
  no-op and isn't charged. No agent route deletes.
- **Alternatives:** an agent hard delete (irreversible, silently tombstones GitHub issues, drops
  other agents' claims); archive only behind `tasks_write` (archiving is undone in one click and is
  capped, so the grant buys little); a project-setting cap like filing (one constant is enough
  until a project asks).
- **Consequences:** + a runaway or misled agent can hide at most 60 tickets an hour, all of them
  restorable from the archive and attributed to its token. − deleting stays a person's job.

### ADR-Q10: Stuck-ticket thresholds are one project setting, flags only inform
- **Context:** a ticket could rot unseen: claimed for hours with no PR, bouncing between CI and agents,
  or waiting days for a review or a release. What counts as too long differs per project.
- **Decision:** `projects.watchdog`, one JSON object with the thresholds and the kinds turned off
  (migration 000050). Its column default holds the default values: 4 h without a PR (most agent runs
  end well before), 3 feedback rounds (one before the ticket is parked), 3 days for review and for
  release. The owner replaces it with `PUT /projects/{id}/watchdog`; the next run applies it.
  The rules are a pure function of facts, settings and a clock (`flagsOf`). v1 takes no action.
- **Alternatives:** a column per threshold (a migration per new kind); environment variables (not
  owner-tunable); computing flags on read (no "once" to hang a notification on, no event when one
  starts); releasing the claim or moving the ticket (a wrong guess would throw away live work).
- **Consequences:** + a new kind needs a rule and a setting, not a new mechanism. − a changed default
  reaches existing projects only through a migration; flags lag by up to 5 minutes.

## Security
- Token routes accept only tokens; session routes accept only sessions. A token for project A gets
  404 on anything of project B.
- Tokens: 32 random bytes, shown once, sha256 stored, compare via unique index lookup (no timing
  leak on the secret itself), `revoked_at` checked every call, never logged.
- Agents can't delete tasks: no agent route reaches `DELETE /projects/{id}/tasks/{tid}` (ADR-Q09).
  Any token may archive (undone with one click on the board), capped at 60 per token per hour and
  never over a claim; changing priority, dates or the column needs a `tasks_write` token (ADR-Q08).
  `actionable` stays triage's and people's.
- Ticket text is untrusted input to the agent (prompt injection from GitHub issues). The claim
  payload marks `source: github` and agents must treat the description as data. Note it in the
  agent prompt, not just here.
- Rate limit claim/heartbeat per token.

## Risks

| Risk | Mitigation |
|---|---|
| Agent grabs a vague ticket | gate needs `actionable`, priority, no blocking open suggestion, human Ready column |
| Wrong dependency from triage | applied only at ≥ 0.85, a wrong edge only delays work, Undo removes it |
| Agent dies mid-task | 30 min lease, reaper, `agent_events` show it |
| Ticket sits still with nobody noticing | watchdog flags and one notification (ADR-Q10) |
| Two agents same task | project lock + `task_claims` PK |
| Prompt injection via issue text | marked source; agents run with repo-scoped creds only; review column before done |
| Dependency cycles | CTE check under the project lock, 409 |
| Starvation of low priority | accepted; bump priority or drag. Add ageing to the rank if it bites. |

## Build order
1. ✅ Migration 000006 deps + cycle check + board payload (`deps`) + `blocker_ids` on GET task + card "Blocked"
   badge + sheet "Blocked by / Blocks". Tests: `TestBoardFlow` dependency block, `model.test.ts`.
2. ✅ `agent_ready` flag (todo columns only, DB CHECK; cleared when the column changes category),
   `actionable` column, `QueueFacts` query + pure gate/rank in `internal/queue` (table test), `GET /ready`,
   `ready` in `GET /board`. UI: column switch, card "#n" / "Held" with reasons, "Ready for an agent" in
   the panel. Gate and rank run in Go rather than one SQL statement, so reasons and order share one
   tested function; claim (step 4) will call the same `queue.Rank`.
3. ✅ Triage: `actionable` and `dep_<id>` questions (truth table in triage.md), re-judge on edit
   (migration 000008), accept/undo for both kinds. Live probe 2026-12-20 on jev-1.16.0, 21 tickets:
   every actionable answer pointed the right way (clear tickets ≥ 0.8 or suggested, vague ones
   applied false); the one real dependency (CSV date filter → CSV export) was suggested, with no
   false dependency on the other 20. 0.8/0.2 and 0.7 thresholds kept.
4. ✅ Agent tokens + `/agent/*` + Traefik route + claim/heartbeat/complete/release + reaper +
   `agent_events` (migration 000009; folded into `audit_events` by 000018, see [audit.md](audit.md)). As built:
   - Agent routes are served on their own listener (`AGENT_PORT`, 8082), not just a separate router:
     nothing on that port reads `X-User-Id` or serves an owner route. Traefik's `factory-agent`
     router sends `/api/factory/agent/` there without forwardAuth.
   - Complete moves the task to the next `active` column after the claimed one (In progress →
     Review), else it stays; never to `done`.
   - Release moves it back. `blocked` names the tasks it waits on (`blockers`): they become
     `source = 'agent'` edges (a cycling one is dropped, counted in the audit event's
     `skipped_blockers`), the gate holds it as `blocked` and hands it out again once every blocker
     is done (OSF-86). Any other reason, or a `blocked` release left with no open blocker, sets
     `actionable = false`, so the next claim doesn't hand the same task straight back; editing it
     re-triages (step 3).
   - Any move by someone else drops the claim (trigger `task_claims_drop`); revoking a token expires
     its claims and the reaper (every 30 s) hands them back.
   - Owner UI: tokens in project settings (shown once), the agent's name on claimed cards, agent
     activity (summary, PR link, hand-back note) in the task panel.
   - Test `TestAgentFlow`: 10 concurrent claims → 10 distinct tasks in board order, plus holder-only
     heartbeat/complete, release, person-move, expiry and revoke.
   - Not built: per-token rate limiting (claims serialise per project already).
   - Built after: `POST /agent/tasks` for follow-ups (migration 000012 adds the `file` event kind;
     the event is the audit trail and backs the 20/day cap per token).
5. ✅ GitHub link-up:
   - Issue bodies: `blocked by #N` / `depends on: #N, #M` (same repo) become `source = 'github'`
     dependencies on import and every issue event; removed when the body no longer names them. Edges
     added by a person or triage are never touched; a cycle is skipped and logged
     (`ghsync.BlockedBy`, `syncer.syncBlockers`).
   - Pull requests: the gateway now forwards `pull_request` webhooks; factory binds `pull_request.*`.
     A key (`OSF-42`) in the PR title or branch links the PR to that task in every project with the
     repo (`task_pull_requests`, migration 000010; older events dropped). Merged → with the project's
     `close_on = merge` the task goes to the first done column; with `deploy` or `manual` it goes to
     the `on_merge` column (seeded `Merged`, active) and stays out of done (board.md ADR-B09). A linked
     issue closes, through the outbox and exactly once, only when the task enters a done column,
     whoever moved it (the merge, a person, a bulk move). Claim responses suggest a branch
     (`osf-42-fix-login`), so an agent's PR links itself.
   - A missed webhook must not leave a task in Review: open PRs are re-read from GitHub every 15 min
     (`checked_at`, migration 000036; 20 per minute, rate-limit aware) through the same
     `ApplyPullRequest`, so the result is idempotent. No auto-merge from the poll.
   - Board: PR badge on cards (open / merged), PR list in the panel.
   - Instead of the agent writing a PR link onto the issue (an outward write on every complete), the
     PR links by key; the agent's `pr_url` stays in agent activity.
   - Tests: `ghsync/refs_test.go`, `syncer/refs_test.go`. Verified live: signed `pull_request` webhook
     → Traefik → gateway → RabbitMQ → factory → task linked and moved to Done.
   - **User on GitHub:** App settings → subscribe to the **Pull request** event, and give the App
     **Pull requests: Read** permission; installation owners accept it.
   - Follow-up, deploy signals (OSF-128, board.md ADR-B10): the gateway also forwards `deployment`
     and `deployment_status`; factory binds `deployment.*` and `deployment_status.*`. A merged PR now
     stores its merge commit (`task_pull_requests.merge_sha`, migration 000047; PRs merged earlier
     are read once when first needed). A column's `deploy_env` (`PATCH /statuses/{sid}`, e.g. On
     staging = `staging`, Released = `production`) maps an environment to it. A `success` status on
     that environment moves every task of the project whose merge commit the deployed SHA contains
     (compare API `/compare/{merge_sha}...{deployed_sha}` is `ahead` or `identical`; never by name)
     into the column, forward only and only out of an active column before it; Released is a done
     column, so with `close_on = deploy` the issue closes. `failure` / `error`: no move, a
     `deploy.failed` event on those tasks. `close_on = manual`: the event is recorded, nothing moves.
     Each state of a deployment is stored once per project (`deployments`), so a replay is a no-op. A
     rate-limited compare drops the event for that project; the next deployment to the environment
     contains everything the dropped one did. No `deploy_env` anywhere: nothing happens.
   - **User on GitHub (deploy signals):** App settings → subscribe to the **Deployment** and
     **Deployment status** events, and give the App **Deployments: Read** and **Contents: Read**
     (for the compare API); installation owners accept it. Then map environments to columns.
