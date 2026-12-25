# Project Board (Kanban) — Design

Status: **Accepted** (2026-12-19). Built: steps 1–4 (schema, ordering keys, board API, board UI, task sheet, tags, filters); phase 2 list view, subtasks. Extends the factory service (factory.md).

Goal: every project gets a ClickUp-style board: custom statuses as columns, rich task cards,
drag-and-drop, task detail panel, filters/grouping, later list/calendar views.

## Requirements

### Functional — phased

ClickUp's surface is large; it ships in phases. Each phase is usable on its own.

**Phase 1 — Board MVP**
- Statuses per project: create, rename, recolor, reorder, delete (tasks must move first), each with a
  category `todo | active | done` (ClickUp's "Not started / Active / Done"). New project → seeded
  `To do`, `Refine` (agent role refine), `Ready for agents` (agent role code), `In progress`, `Review`,
  `Merged` (active, `on_merge`), `On staging` (active), `QA passed` (active), `Released` (done), with
  `close_on = deploy` (OSF-127, ADR-B09; before that a single `Done`, OSF-92). Existing projects keep
  their columns and `close_on = merge`.
- Release lifecycle (OSF-127, ADR-B09): merged ≠ deployed ≠ QA'd. A status may carry `on_merge`
  (active columns only, at most one per project): where a merged PR moves its task when the project's
  `close_on` is `deploy` or `manual`. With `close_on = merge`, or no `on_merge` column, a merged PR
  moves the task to the first done column as before. A linked GitHub issue closes only when its task
  enters a done column, whatever moved it.
- Deploy signals (OSF-128, ADR-B10): a status may carry `deploy_env` (`staging`, `production`): a
  successful GitHub deployment to that environment moves the merged tasks it contains there.
- Release UI (OSF-130): the task lifecycle reads To do → Refine → Ready → In progress → Review →
  **Merged** → **On staging** → **QA passed** → **Released**. Cards and the list view (Release column)
  show chips derived from the task's PRs and `board.deploys`: `PR open`, `merged` (`released` once the
  task is in a done column), `<env> ✓` per environment whose newest deploy succeeded (`prod` last), and
  `deploy failed`. A merged task is never struck through; only a done one is. Column headers mark the
  `on_merge` column and the column's `deploy_env`; the column dialog edits category, `on_merge` and
  `deploy_env`. Project settings → Release edits `close_on` (one line per mode) and the env → column
  map. Filter `?release=unreleased` ("Merged, not released"): tasks in active columns from the
  `on_merge` column on (else from the first active column with a `deploy_env`).
- Optional WIP limit per status (shown as `3/5`, column turns warning colour when over). Display-only
  unless the status sets `wip_enforce` (OSF-137, see [WIP limits](#wip-limits)).
- Collapse a column (per-user UI state, localStorage).
- Tasks: title, markdown description, priority (`urgent | high | normal | low | none`), start date,
  due date, tags (project-scoped, coloured), time estimate.
- Per-project task key: `{PROJECT_KEY}-{n}`, e.g. `OSF-42`, never reused.
- Drag a card within a column and across columns; drag columns to reorder. Keyboard and touch work.
- Quick add: inline "+ Add task" at the bottom of each column (title only, Enter to create next).
- Task detail sheet (`/factory/projects/{id}/board?task=OSF-42`, deep-linkable): edit every field.
- Filters: search title, priority, tags, due (overdue / this week / none), release (merged, not
  released; OSF-130); "Show closed" toggle.
  Filter state lives in the URL query.
- Archive task (soft) and delete task (hard).

**Phase 2 — Depth**
- ✅ Subtasks (one level, like ClickUp default): migration 000029; the sheet lists and adds them, cards show `done/total`.
- ✅ Checklists: one list per task, up to 200 items of 1–500 characters. The sheet adds, checks off,
  renames, reorders (up/down buttons) and deletes them; cards show `done/total`.
- Comments (markdown) and an activity log (status changes, field edits). Comments ✅ (migration
  000026): `task_comments`, written by members (`POST …/tasks/{tid}/comments`) and by the agent
  holding the task (`POST /agent/claims/{tid}/comments`), recorded as `task.comment`, sent with a
  claim (newest 50). No edit or delete yet; not synced to GitHub. The activity log is the audit
  trail ([audit.md](audit.md)).
- List view (table grouped by status) — **Built** (2026-12-21, OSF-14): `?view=list`, read-only, same
  URL filters as the board; empty statuses keep their header, and counts read `n of total` while filtering.
- ✅ Group-by on the board: `?group=priority|tag` (status is the default, no param). Client-only, after
  the filters. A task with several tags is in each of its tag groups. No drag, quick-add or column
  controls while grouped; dropping into a priority or tag group has no defined meaning yet.
- Link tasks to the project's GitHub repos: branch name / PR url on a task (`OSF-42` in a PR title
  later auto-links via webhook — the factory's own domain hook).
- Bulk select → move / set priority / tag / archive — **Built** (OSF-16): board view only. Delete
  archived — **Built** in the API (OSF-83).
- Hard delete of archived and GitHub-linked tasks (OSF-82, OSF-83; UI: OSF-84): task sheet and bulk
  bar, archived only in bulk; a linked task's issue stays open and is no longer synced.

**Phase 3 — Needs decisions outside this doc**
- ✅ Assignees and watchers (OSF-18, migration 000028): `task_assignees` and `task_watchers`, both with a
  composite FK to `project_members`, so only members can be assigned or watch, and removing a member
  clears theirs. Many assignees per task; assigning also watches. Cards show assignee avatars, the
  sheet edits assignees and a watch toggle, and `?assignee=<user ids>|none` filters the board. See ADR-B07.
- Real-time sync between users (SSE) — only matters once projects are shared.
- Dependencies (blocked-by) — moved to agent-queue.md.
- ~~Attachments~~ — built: project files attach to tasks (files.md, ADR-F2).
- Custom fields, calendar/Gantt views, recurring tasks, time tracking.

### Non-functional
- Same stack: factory Go service, sqlc, golang-migrate, storefront server actions.
- Board with 1 000 tasks loads in one request < 200 ms server-side; drag feedback is instant
  (optimistic), server confirm < 100 ms.
- Ordering stays correct under concurrent moves (two tabs) — no duplicate or lost positions.
- WCAG 2.2 AA: drag-and-drop has a keyboard path and screen-reader announcements; every card action
  also reachable without dragging (status menu in the card / sheet).
- Authorization identical to projects: every query scoped through `projects.owner_id`; foreign ids
  → 404.

## Architecture

```mermaid
graph TD
    Browser["Browser: board client component<br/>dnd-kit + useOptimistic"] -- "server actions (POST)" --> SF["Storefront (Next.js)"]
    Browser -- "RSC page load" --> SF
    SF -- "factory() with verified X-User-Id" --> F["factory service"]
    F --> PG[("Postgres<br/>board_statuses, tasks, tags, task_tags")]
```

No new service, no new infra in phases 1–2.

```mermaid
sequenceDiagram
    participant U as Board (client)
    participant A as Server action moveTask
    participant F as factory
    participant DB as Postgres
    U->>U: drop card → optimistic reorder
    U->>A: moveTask(id, status_id, after_id)
    A->>F: POST /projects/{pid}/tasks/{tid}/move
    F->>DB: BEGIN; SELECT project FOR UPDATE (owner check)
    F->>DB: read neighbour positions, compute key between
    F->>DB: UPDATE tasks SET status_id, position; COMMIT
    F-->>A: 200 task
    A-->>U: refresh() → server state replaces optimistic
```

## API (factory service paths)

| Method | Path | Purpose |
|---|---|---|
| GET | `/projects/{id}/board` | `{statuses[], tags[], tasks[], task_counts, task_pages, …}` — tasks without description, ordered by status, position; each task carries `parent_id`, `subtask_total`, `subtask_done` (archived subtasks excluded). `tasks` holds the first page of every status (`?limit=`, default 25, max 50; ADR-B08); `task_counts[status_id] = {total, live}` (`live`: not archived), `task_pages[status_id] = {next_cursor, has_more}` for every status. `deploys[task_id] = [{environment, state: success\|failure, at}]`: the newest `deploy.shipped` / `deploy.failed` event per environment (OSF-130). `?archived=1` includes archived. |
| GET | `/projects/{id}/tasks` | One status' next page: `?status_id=` (required), `cursor`, `limit` (default 25, max 50), `archived=1` → `{tasks, next_cursor, has_more}`, same task rows as `/board`. Missing/bad `status_id`, `limit` or `cursor`, or a cursor from another status or archive mode → 400; a status of another project → 404. |
| POST | `/projects/{id}/statuses` | `{name, color, category, wip_limit?, wip_enforce?}` → 201 |
| PATCH | `/projects/{id}/statuses/{sid}` | rename / recolor / category / wip_limit / `wip_enforce` (bool; needs a `wip_limit`, else 400; clearing the limit drops it; [WIP limits](#wip-limits)) / triage_hint / agent_role / `on_merge` (bool; active columns only, else 400; setting it moves the flag off any other column; a column leaving `active` drops it) / `qa` (bool, same rules as `on_merge`, ADR-B12) / `deploy_env` (string, trimmed, 1-100 chars; `""`/null clears; not on todo columns, else 400; one column per environment, case-insensitive: setting it unmaps the other column; a column turned todo drops it, ADR-B10). Audited as `status.update` (with `on_merge` / `deploy_env` when set) |
| PATCH | `/projects/{id}` | `{name?, close_on?}` (owner; at least one). `close_on`: `merge \| deploy \| manual`, anything else → 400; foreign project → 404. Audited as `project.rename` / `project.close_on {old, new}` (ADR-B09) |
| POST | `/projects/{id}/statuses/{sid}/move` | `{after_id}` (null = first); server finds the next neighbour |
| DELETE | `/projects/{id}/statuses/{sid}` | 204; 409 if it still holds tasks or is the last status |
| POST | `/projects/{id}/tasks` | `{title, status_id, …fields, parent_id?}` → 201, on top of the column (newest first, ADR-B08) |
| GET | `/projects/{id}/tasks/{key}` | full task incl. description, `subtasks[]` and `parent {number,title}` when set; `key` = `42` or `OSF-42` |
| PATCH | `/projects/{id}/tasks/{tid}` | partial update: absent = keep, `null` clears; `archived: bool`, `parent_id` (one level); status only via move |
| POST | `/projects/{id}/tasks/{tid}/move` | `{status_id, after_id}` (null = top of column); server finds the next neighbour; 409 `wip_limit` if the column is full and enforces its limit (create and bulk move too) |
| POST | `/projects/{id}/tasks/{tid}/qa` | `{result: pass\|fail, note?, override?}`, any member, on a merged task (ADR-B12) → 200 task. `fail` requires `note` (else 400). Unticked acceptance criteria on `pass` → 422; `override` (a reason) passes anyway, owner only (else 403). Not merged, archived or already passed → 409; non-member → 404 |
| POST | `/projects/{id}/tasks/{tid}/release` | to the first done column → 200 task; 409 before QA, with `close_on = merge`, or without a done column |
| PUT | `/projects/{id}/tasks/{tid}/acceptance/{ord}` | `{done}` → 204; the task's GET carries `acceptance: [{ord, text, done}]` |
| DELETE | `/projects/{id}/tasks/{tid}` | 204; GitHub-linked tasks too: writes an ignored-issue tombstone so the issue isn't re-imported, and the issue stays open on GitHub (github-issues.md ADR-I07). Foreign task → 404. |
| POST | `/projects/{id}/tasks/bulk` | `{action: move\|priority\|tag\|archive\|delete, task_ids[1–500], status_id?, priority?, tag_id?}` → 204. One tx, all or nothing: an unknown or foreign task or tag → 404, a foreign status → 400. `move` appends to the column in the order listed; `tag` is idempotent; `archive` includes GitHub-linked tasks; `delete` takes archived tasks only (else 400), and linked ones get an ignored-issue tombstone like single delete (github-issues.md ADR-I07). One audit event (`task.bulk_<action>`) |
| POST/PATCH/DELETE | `/projects/{id}/tags[/{tag_id}]` | tag CRUD |
| PUT/DELETE | `/projects/{id}/tasks/{tid}/tags/{tag_id}` | attach / detach, idempotent |
| PUT/DELETE | `/projects/{id}/tasks/{tid}/assignees/{uid}` | assign (also watches) / unassign → 204, idempotent; uid not a member → 422, foreign task → 404 |
| PUT/DELETE | `/projects/{id}/tasks/{tid}/watchers/{uid}` | watch / unwatch → 204, same rules |
| POST | `/projects/{id}/tasks/{tid}/checklist` | `{text, after_id?}` → 201; no `after_id` = last |
| PATCH/DELETE | `/projects/{id}/tasks/{tid}/checklist/{item_id}` | `{text?, done?}` / 204 |
| POST | `/projects/{id}/tasks/{tid}/checklist/{item_id}/move` | `{after_id}` (null = top) |
| GET | `/projects/{id}/events` | `text/event-stream`: `change` (no data) on any board write; see ADR-B05 |
| GET | `/projects/{id}/work` | Tickets in flight by repo and developer: `{repos: [{repo, developers: [{user, items}]}], orphans, overlaps}`; members only, else 404. See [Work view](#work-view) |
| GET | `/projects/{id}/releases` | Production deployments, newest 100 first: `{releases: [{id, repo, sha, previous_sha, compare_url, deployed_at, url, tasks: [{task_id, key, title, prs: [{number, title, url, merged_by}]}]}]}`; members only, else 404. See [Releases](#releases) |

Validation at the boundary: title 1–500 chars, description ≤ 100 KB, colour `#rrggbb`, priority/category
enum, `due_at ≥ start_at`, unknown JSON fields → 400 (same `DisallowUnknownFields` as projects).

### WIP limits

Status: **built** (2026-12-25, OSF-137). Migration 000050: `board_statuses.wip_enforce` (bool, default
false, needs a `wip_limit` by CHECK), so existing boards keep a display-only limit. Code:
`store.WipRoom` (`factory/internal/store/wip.go`), `wipFull` in `factory/internal/api/agent.go`; tests
`TestWipLimit`.

A column that enforces its limit is full once it holds `wip_limit` tasks. Archived tasks don't count.

- **People** can't add to a full column: move, create, restoring an archived task and accepting a triage
  status suggestion answer 409 with a body starting `wip_limit: `. A bulk move is all or nothing: 409 if
  the tasks new to the column don't all fit. Reordering inside a full column is fine. The same
  rules hold for an agent token's `PATCH /agent/tasks/{key}`: its `status_id` is a move like any other.
- **Automation is never stopped halfway**: a claim into In progress, a hand-back into Review, releases,
  expired leases, GitHub sync, deploy moves, triage auto-apply and undo may pass the limit. The column
  then stays full until it is back under it.
- **Pull, don't push**: while the first active column (where coding work happens) or the next one (where
  its PR lands) is full, `POST /agent/claim` hands out no coding task. If one was ready, the 204 carries
  the header `X-Claim-Reason: wip_full: <status>` (a 204 has no body); `osf run`, `osf next` and the MCP
  `claim_next` show it. Refining claims go on: they move nothing into an active column.
- **No overshoot**: the count is read under the project row lock every move, create and claim takes
  (ADR-B02), so concurrent moves can't both take the last slot.
- **UI**: a full column shows a lock; "Add task" and the "Move to" entries for it are disabled; a drop on
  it is refused with a toast and a screen-reader announcement. The column dialog has the toggle.
  `task_counts[status_id].live` is the count without archived tasks.

### Work view

Status: **built** (2026-12-25, API OSF-132, page OSF-133). API code: `factory/internal/api/work.go`, queries `ListWork`
and `ListOrphanBranches`; tests `TestWorkBuild`, `TestWorkView`.

`GET /projects/{id}/work` answers "who is changing what, where, right now". A ticket is in flight
while it is claimed, or sits in an active column and has an open PR or none yet (the claim gate's rule
for busy paths, pipeline.md step 5, plus refining claims). Eight queries whatever the board's size.

- **Grouping**: `repo` is that of the newest PR (open ones first), else of the linked issue, else the
  project's only repo, else `null`. `user` is the claim holder, else whoever claimed it last for
  coding, else an assignee, else `null`. Unknowns come last; each ticket is listed once.
- **Item**: `task_id, key, title, status_id, status, claim, branch, prs, checks, feedback_rounds,
  touches, blast_radius, worktree, flags`.
  - `claim`: `{agent, user, role, claimed_at, lease_expires_at, last_heartbeat, stale}` or `null`.
    `stale` = past its lease and not reaped yet. `last_heartbeat` is derived from the lease (each
    heartbeat sets it to 30 minutes from then), so there is no column for it.
  - `branch`: from the worktree report, else the last hand-back, else the name the claim suggested.
  - `prs`: as on the board. `checks`: `{static, dynamic}`, the worst result over the open PRs, newest
    push only; `""` = no runs.
  - `worktree`: osf run's report (agent-runner.md, Worktree report), `null` until there is one.
  - `flags`: `[{kind, since}]`, why the watchdog thinks it is stuck (agent-queue.md ADR-Q10).
- **`overlaps`**: `[{tasks: [key, key], paths}]`, pairs whose `touches` collide by the claim gate's
  `queue.Overlaps`. Tickets only being refined are left out: they change no files.
- **`orphans`**: leftovers of tickets without a live claim. `kind: worktree`: kept by osf run after a
  failure. `kind: branch`: a ticket branch (`osf-9-…`) an agent handed back that has no open PR (newest
  100; `path`, `ahead`, `dirty`, `reason` are `null`). A branch with a merged PR is settled and not
  listed, nor is one whose reported PR the factory never received.
- **Live**: the board's `change` event (ADR-B05); re-read on it. A lease running out sends no event
  by itself, the reaper's hand-back does; nor does a heartbeat that only renews the lease.
- **Page** (OSF-133): `/factory/projects/{id}/work`, code in `storefront/components/factory/work/`. It
  re-reads on the event stream and, for the lease countdowns, once a minute while visible. Flags
  (`workFlags`): stale lease, overlap, orphaned worktree, and a branch with no open PR once no agent
  holds the ticket, plus the watchdog's `flags`. Orphaned worktrees get a `git worktree remove`
  command to copy; the factory never runs anything on a developer's machine.

### Releases

Status: **built** (2026-12-25, OSF-139, ADR-B11). Code: `factory/internal/syncer/deploy.go`
(`createRelease`), `factory/internal/api/releases.go`, `storefront/components/factory/releases/`; tests
`TestDeploySignals`, `TestReleases`, `TestBuildReleases`.

Each successful production deployment is a release: the tickets it shipped, their PRs and who merged
them, and `previous_sha`, the commit to roll back to, with GitHub's compare view (`compare_url`).
Nothing rolls back automatically. The Releases page (project nav) lists them and copies one as Markdown
(`releaseMarkdown`: keys, titles, PR links). `GET …/tasks/{key}` carries `release {id, sha,
deployed_at}`, shown in the task sheet as "Released in <date> (sha)".

## Data model (factory migration 000002)

```sql
ALTER TABLE projects
    ADD COLUMN key TEXT NOT NULL DEFAULT 'PRJ' CHECK (key ~ '^[A-Z][A-Z0-9]{1,9}$'),
    ADD COLUMN next_task_number INT NOT NULL DEFAULT 1;
-- backfill key from name in the migration; new projects derive it in CreateProject.

CREATE TYPE status_category AS ENUM ('todo', 'active', 'done');
CREATE TYPE task_priority   AS ENUM ('urgent', 'high', 'normal', 'low', 'none');

CREATE TABLE board_statuses (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id  UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 50),
    color       TEXT NOT NULL CHECK (color ~ '^#[0-9a-f]{6}$'),
    category    status_category NOT NULL,
    wip_limit   INT CHECK (wip_limit > 0),
    position    TEXT COLLATE "C" NOT NULL,
    UNIQUE (project_id, name),
    UNIQUE (project_id, position),
    UNIQUE (project_id, id)              -- target of tasks' composite FK
);

CREATE TABLE tasks (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id    UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    number        INT  NOT NULL,                       -- OSF-{number}
    status_id     UUID NOT NULL,
    position      TEXT COLLATE "C" NOT NULL,           -- order inside its status
    title         TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 500),
    description   TEXT NOT NULL DEFAULT '' CHECK (length(description) <= 100000),
    priority      task_priority NOT NULL DEFAULT 'none', -- enum order = sort order
    start_at      DATE,
    due_at        DATE CHECK (due_at >= start_at),
    estimate_min  INT CHECK (estimate_min > 0),
    archived_at   TIMESTAMPTZ,
    completed_at  TIMESTAMPTZ,                         -- set when moved into a 'done' status
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (project_id, number),
    UNIQUE (status_id, position),
    -- status must belong to the same project; RESTRICT = can't delete a non-empty status
    FOREIGN KEY (project_id, status_id) REFERENCES board_statuses(project_id, id) ON DELETE RESTRICT
);
CREATE INDEX tasks_board_idx ON tasks(project_id, status_id, position) WHERE archived_at IS NULL;

CREATE TABLE tags (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id  UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 30),
    color       TEXT NOT NULL CHECK (color ~ '^#[0-9a-f]{6}$'),
    UNIQUE (project_id, name),
    UNIQUE (project_id, id)
);

CREATE TABLE task_tags (
    project_id  UUID NOT NULL,
    task_id     UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    tag_id      UUID NOT NULL,
    PRIMARY KEY (task_id, tag_id),
    FOREIGN KEY (project_id, tag_id) REFERENCES tags(project_id, id) ON DELETE CASCADE
);
```

- Composite FKs make the DB reject a task in another project's status, or another project's tag —
  same "DB enforces the boundary" approach as `project_repos`.
- Subtasks (migration 000029): `tasks.parent_id UUID NULL` with
  `FOREIGN KEY (project_id, parent_id) REFERENCES tasks(project_id, id) ON DELETE SET NULL (parent_id)`
  (target `UNIQUE (project_id, id)`). Deleting a parent promotes its subtasks to top level instead of
  deleting them. A `BEFORE INSERT OR UPDATE OF parent_id` trigger rejects self-parenting, a parent that
  is itself a subtask, and making a task with children into a subtask; the API checks the same rules
  under the project-row lock and answers 400. Index: `(project_id, parent_id)`. Subtasks are ordinary
  cards in their own columns; archiving a parent does not archive children; agent queue/ready ranking
  is unchanged.
- `checklist_items` (migration 000025): `text`, `done` and a `position` ordered like tasks (ADR-B02),
  `UNIQUE (task_id, position)`, composite FK to `tasks`. `GET /board` carries `checklist`
  (task id → `{done, total}`); the items come with the task detail. Writes are audited as
  `task.checklist_add`, `_update`, `_move` and `_delete`.
- Migration 000033 (ADR-B08): `rewrite_task_positions(status_id, newest_first)` rewrites one column's
  keys to `'a' || lpad(n, 10, '0') || 'V'` (valid, unique, byte-ordered); the migration runs it on
  every status with `created_at DESC, id DESC`, the API reuses it (order kept) to rebalance. Index
  `tasks_status_page_idx (project_id, status_id, position)` serves archived-inclusive pages and counts;
  live pages use `tasks_board_idx`. The down migration drops both but keeps the rewritten keys.
- Newest first everywhere (OSF-101, migration 000041): every path that adds a task to a column
  without an explicit `after_id` puts it on top (`store.Queries.TopTaskPosition` / `MoveTaskToTop`):
  create, bulk move (in selection order), agent hand-offs and releases, syncer imports and
  open/close moves, triage status moves and their undo, and the card menu / task sheet status
  picker. Migration 000041 re-keys every column once more with `rewrite_task_positions(id, true)`,
  since columns filled by moves (Done) had been appended to and read oldest first. Drag and drop
  still places a card where it is dropped.
- Phase 2 still to add: `task_events` (activity, append-only JSONB `change`).

## Security
- Every handler first resolves the project by `(id, owner_id)`; child rows are addressed through that
  project id, so a valid task id from another project is 404.
- Descriptions/comments are markdown rendered on the client with raw HTML disabled (`react-markdown` + `remark-gfm`, no `rehype-raw`) and never via `dangerouslySetInnerHTML`; links get `target="_blank"` and `rel="noopener noreferrer"`, and the default URL transform blocks `javascript:` URLs.
- Server actions stay the only write path from the browser (existing CSRF/origin model); factory keeps
  `CrossOriginProtection`.
- Size limits above bound per-request cost; task reads are bounded pages (≤ 50 per status, ADR-B08),
  so a large board no longer 409s. Page cursors are opaque but not secret: they only narrow a read the
  caller is already authorised for, and are rejected unless they match the request's status and archive mode.

## Decisions

### ADR-B01: Board lives in the factory service
- **Context**: Tasks are project-scoped and need the same ownership checks and FKs.
- **Decision**: New tables + handlers in `factory`; no "tasks" service.
- **Alternatives**: *Separate board service* — independent deploys, but duplicates authz, needs its
  own FK story to `projects`, and adds a hop for no current scaling need.
- **Consequences**: + reuse of auth, store, migrations, tests. − factory grows; split along the
  `internal/board` package boundary later if ever needed.

### ADR-B02: Ordering with server-computed fractional keys
- **Context**: Drag-and-drop reorders constantly; integer positions require renumbering many rows per
  move and race between tabs.
- **Decision**: `position TEXT COLLATE "C"`, base-62 fractional index ("between `a0` and `a1` →
  `a0V`"). Client sends only `after_id`; the server reads it and the following row inside a
  transaction holding `SELECT … FOR UPDATE` on the project row, computes the key, writes one row.
  `UNIQUE (status_id, position)` catches any bug. Small Go func + unit test, no dependency.
- **Alternatives**: *Integer + renumber* — simple reads, O(n) writes per move. *Float positions* —
  one-row writes but precision runs out after ~50 inserts at one spot. *Client-computed keys* — no
  lock, but trusts the client and needs the algorithm in JS too.
- **Consequences**: + one-row move, deterministic under concurrency. − keys grow when inserting
  repeatedly at the same spot; a rebalance (rewrite one column's keys) is trivial if a key passes 50
  chars. Project-row lock serialises moves per project — fine for a single owner, revisit with teams.

### ADR-B03: Statuses are per-project rows with a category
- **Context**: ClickUp lets each list define its own workflow; automation and "done" logic need a
  stable meaning independent of names.
- **Decision**: `board_statuses` per project with `category` enum; `completed_at` and "closed"
  filtering key off `category = 'done'`, never off a name.
- **Alternatives**: *Fixed global statuses* — simplest, not ClickUp-like. *Status templates shared
  across projects* — useful later; copy-on-create covers it now.
- **Consequences**: + users rename freely. − deleting a status needs a "move tasks to…" step (UI does
  move-all then delete; API returns 409 while non-empty).

### ADR-B04: dnd-kit for drag-and-drop
- **Context**: Need nested sortables (columns + cards), touch, keyboard, SR announcements (WCAG AA).
- **Decision**: `@dnd-kit/core` + `@dnd-kit/sortable` (+ `@dnd-kit/utilities`).
- **Alternatives**: *Native HTML5 DnD* — zero deps, but no touch, no keyboard, ugly ghost.
  *Atlassian pragmatic-drag-and-drop* — tiny, native-based, but keyboard needs a separate menu path
  and no touch on iOS without a polyfill. *hello-pangea/dnd* — great a11y, but list-only, heavier,
  no virtualization.
- **Consequences**: + keyboard sensor and `announcements` built in. − ~15 KB gz client JS on the
  board page only.

### ADR-B05: Optimistic server actions, no real-time channel yet
- **Context**: Projects have one owner; the only concurrency is the same user in two tabs.
- **Decision**: Board is one client component fed by the RSC page; mutations are server actions
  wrapped in `useOptimistic`; after each action `refresh()` reconciles with server truth. Failure
  reverts and shows a toast.
- **Alternatives**: *SSE from factory via Postgres `LISTEN/NOTIFY`* — live multi-user; build when
  sharing ships (phase 3). *Browser calls `/api/factory` directly* — skips a hop, but a second write
  path and client-side fetch layer to maintain.
- **Consequences**: + no new infra or client cache library. − other tabs see changes on next
  navigation/focus (add `router.refresh()` on `visibilitychange`).
- **Update (live board)**: GitHub sync, agents and triage now change boards with nobody clicking, so
  the SSE alternative is built: triggers on every board table (migration 000011) `pg_notify('board',
  project_id)`; factory holds one `LISTEN board` connection and fans out to
  `GET /projects/{id}/events` streams (owner-checked when opened). An event carries no data: the
  browser (`useLiveBoard`) debounces 300 ms and `router.refresh()`es through the normal owner-checked
  read. It also refreshes on stream reconnect and tab focus, covering notifications lost while
  LISTEN reconnects. The stream goes straight to factory via Traefik (cookie forwardAuth).
  An agent heartbeat only moves `task_claims.lease_until`; that update doesn't notify (migration
  000034), else one running agent would refresh every open board on each heartbeat. Claim,
  release, note and any other claim change still do.
  Since ADR-B08 the refresh brings only each column's first page. It doesn't replace the columns:
  the board keeps the pages it loaded further down and re-merges the fresh first page with them
  (`mergeLoaded` in `components/factory/board/model.ts`, pure and idempotent, so an SSE burst plus
  the `open` event give the same board). A loaded row at or before the first page's last position
  that the page doesn't have was deleted, archived or moved out, and is dropped; a row in any fresh
  first page replaces its held copy in every column; with deeper rows left the column keeps the
  cursor and `has_more` of its deepest fetch. Rows further down are as of their last load: the
  board's own writes (moves, archive, bulk actions) re-read the touched columns as deep as they were
  loaded, changes from elsewhere show there on the next load or reload.

### ADR-B06: One `GET /board` payload, client-side filtering
- **Context**: Filters must feel instant; boards are hundreds, not millions, of tasks.
- **Decision**: Load all non-archived tasks (no descriptions) once; filter/group in the client from
  URL params. Description loads with the detail sheet.
- **Alternatives**: *Server-side filtered queries / pagination per column* — scales further, but
  every filter click is a round-trip and DnD across paged columns is complex.
- **Consequences**: + instant filters, simple API. − ceiling ~5 000 tasks/project (guarded); add
  per-column pagination only if a real project hits it.
- **Superseded in part by ADR-B08**: `GET /board` now carries the first page of each column.

### ADR-B08: Per-column keyset pages, newest first
- **Context**: Agent-filed and imported tasks pushed boards past the 5 000-task guard, which made the
  whole board 409.
- **Decision**: `GET /board` stays the bootstrap (metadata, maps, `tasks[]`) but holds only the first
  `limit` (default 25, max 50) tasks per status, plus `task_counts` and `task_pages`. `GET
  /projects/{id}/tasks?status_id=&cursor=` returns the next page: `status_id = $s AND position > $cursor
  [AND archived_at IS NULL] ORDER BY position LIMIT limit+1` — keyset, never an offset, so concurrent
  inserts can't shift or repeat rows. The cursor is base64url JSON `{v, s: status, a: archived, p:
  last position}`. Columns read newest first: create (board and agent-filed) takes `KeyBetween("",
  first)` under the project lock, and migration 000033 reorders existing columns by `created_at DESC,
  id DESC`. Explicit and bulk moves keep their chosen positions. Prepending grows the top key by one
  char per ~61 creates; when it would pass `board.RebalanceLen` the column is rewritten first.
- **Alternatives**: *Offset pages* — simple, but duplicate or skip rows whenever a card moves. *Order by
  created_at at read time* — breaks drag-and-drop ordering.
- **Consequences**: + bounded reads at any size. − the client must page columns and filters see only
  loaded tasks; the agent queue breaks priority ties by board order, so it now takes the newest task first.
- **`after_id` on partially loaded columns**: the server places a card right after `after_id` (null =
  top), so a loaded neighbour is always a valid position, also next to a page boundary. The column's
  last loaded row is not its end while `has_more`: "Move to" (card menu, task sheet) and a drop after
  the last loaded row first load the column's remaining pages, then send the true last row
  (`dropAfterId`/`endAfterId` in the board model). Fully loaded columns move at once, as before.
  Filtered drops keep the visible-neighbour rule. Statuses are never paged, so column moves
  (`moveColumnAfterId`) are unchanged. Columns with more pages load the next page with the column's
  cursor when scrolled near the end (an `IntersectionObserver`, paused while dragging or collapsed),
  or from a "Load more" button that turns into "Retry" after an error. One request per column at a
  time; a polite live region announces loading, errors and "All N tasks loaded". Column counts, on
  the board and in the list view, are the server's `task_counts` total (adjusted by optimistic
  moves), not the loaded length.

### ADR-B07: Assignment is not a claim
- **Context**: Tasks get assignees (phase 3) while agents already claim work from the queue
  ([agent-queue.md](agent-queue.md)).
- **Decision**: Assignees are a people-facing label. The queue ignores them: an assigned task is still
  handed to any member's agent, and an agent's claim does not assign anyone. Any member may assign or
  watch, since members already have board write access.
- **Alternatives**: *Queue only hands a task to its assignees' agents* — would make assignment a lock;
  needs its own ADR in agent-queue.md if wanted.
- **Consequences**: + no change to the queue. − an assignee may find an agent already working "their"
  task; the card shows both.

### ADR-B09: Merge is not done — `on_merge` column and `close_on` (OSF-127)
- **Context**: A merged PR moved its task to the first done column and so closed the linked GitHub
  issue (agent-queue.md step 5). But merged ≠ deployed ≠ QA'd: the issue closed, and the card left
  the in-flight columns, before the change reached anyone.
- **Decision**: Migration 000046. `board_statuses.on_merge` (bool, active columns only by CHECK, at
  most one per project by a partial unique index) names where a merged PR lands. `projects.close_on`
  (`merge | deploy | manual`, CHECK, default `merge`) says what closes the issue:
  - `merge`: as before, a merged PR moves the task to the first done column.
  - `deploy` / `manual`: a merged PR moves it to the `on_merge` column, unless it already sits there
    or in a later active column (a second PR doesn't pull a task back from On staging). If the project
    has no `on_merge` column, the old rule applies. `deploy` is for deploy events moving the task on
    (a later ticket); until then both behave alike and people move the task on.
  - The issue closes when, and only when, the task enters a done-category column, whatever moved it:
    a person or bulk move queues the push through the outbox trigger (github-issues.md ADR-I03,
    crossing done ⇄ not done); the sync worker's own moves (`syncer.moveTask`, which runs as a sync
    write the trigger ignores) queue it themselves, and only for a done target. The push is a 3-way
    merge against the last agreed snapshot, so an issue already closed is not closed again: queuing it
    twice is harmless.
  New projects are seeded `… Review, Merged (on_merge), On staging, QA passed, Released (done)` with
  `close_on = deploy`; existing projects keep their columns and `close_on = merge`, so nothing changes
  for them. `PATCH /projects/{id}` takes `close_on`; `PATCH …/statuses/{sid}` takes `on_merge`
  (setting it clears it on the other column, so the API never trips the unique index).
- **Alternatives**: *A `merged` task flag instead of a column* — invisible on the board, and the queue
  and stats already read columns. *Close on the last active column* — guesses at intent; done is the
  one category everyone already reads as finished. *Make `close_on` per repo* — one board, one rule
  until a project needs two.
- **Consequences**: + the board shows where a change really is; the issue tracks release, not merge.
  − a PR body with `Closes #N` still makes GitHub close the issue on merge, and the sync then moves the
  task to done (GitHub wins on issue state, ADR-I03); keep closing keywords out of PR bodies in
  `deploy` projects. − until deploy webhooks exist, someone must move tasks past Merged by hand
  (ADR-B10 adds them).

### ADR-B10: Deploy signals — `deploy_env` columns and the `deployments` table (OSF-128)
- **Context**: With `close_on = deploy` (ADR-B09) a merged task waits in Merged until someone moves
  it. GitHub already knows when a commit reaches an environment: `deployment` / `deployment_status`
  webhooks, sent by any CD that uses the Deployments API (Actions environments, most hosts).
- **Decision**: Migration 000047.
  - `board_statuses.deploy_env` (text, optional, not on todo columns, unique per project
    case-insensitively): "a successful deployment to this environment moves matched tasks here". The
    owner maps environments with `PATCH …/statuses/{sid}`; mapping one column unmaps the other.
  - `task_pull_requests.merge_sha`: the merge commit, stored when the PR merges (PRs merged before are
    read once from GitHub when first needed).
  - `deployments(project_id, github_repo_id, deployment_id, repo, environment, sha, state, url,
    delivery_id, created_at)`, unique on `(project_id, github_repo_id, deployment_id, state)`: one row
    per state of a deployment per project. A replayed delivery hits the row and changes nothing (it
    doesn't even call GitHub).
  - Matching is commit ancestry, never names or titles: a task matches when its merge commit is the
    deployed SHA or an ancestor of it, by `GET /compare/{merge_sha}...{deployed_sha}` = `identical` or
    `ahead`. One compare per distinct merge commit, at most 100 per deployment; the calls run outside
    the project lock.
  - Moves are forward only: candidates are tasks in an active column positioned before the target,
    re-checked under the lock. A task in a todo or done column, or already at or past the target, is
    left alone. The move is `syncer.moveTask`, so a done target (Released) queues the issue push and
    the issue closes once (ADR-B09).
  - `failure` / `error`: no move; a `deploy.failed` activity event on each task the deployment
    contained. `success`: `deploy.shipped`. Other states (`pending`, `in_progress`, `inactive`) and
    `deployment.created` are only recorded.
  - `close_on = manual`: events are recorded, nothing moves. `close_on = merge`: tasks are already
    done after the merge, so nothing matches.
  - Rate limits: a compare answered 403/429 with a reset drops the event for that project (logged,
    not recorded); the next deployment to the environment contains everything the dropped one did,
    so the task catches up then. Other GitHub errors retry through the queue.
- **Alternatives**: *Match by PR title / task key in the deployment payload* — deploy payloads carry
  no reliable key and a key can be named by an unrelated commit. *Walk the commit list ourselves* —
  the compare API answers ancestry in one call. *A per-project env → column map in `projects`* — the
  column is where the meaning lives, like `on_merge`.
- **Consequences**: + On staging / Released follow CD without anyone dragging cards. − needs the App's
  Deployments + Deployment statuses events and Deployments / Contents read permissions. − CD that
  doesn't create GitHub deployments sends nothing; the manual path (a later ticket) covers that.

### ADR-B11: Releases are rows, written with the deployment (OSF-139)
- **Context**: `deployments` says what reached an environment, activity events say which tasks moved.
  Neither answers "what went out in this deploy, and what do we go back to".
- **Decision**: Migration 000049.
  - `releases(project_id, github_repo_id, deployment_id, repo, sha, previous_sha, deployed_at, url)`: one
    row per successful production deployment, in the transaction that records the deployment, so a
    replay makes no second one. Production = the environment is named `production` or `prod`, or is
    mapped to a done column. Like every deploy signal it needs the environment mapped (ADR-B10).
  - `release_tasks(task_id PRIMARY KEY, release_id, prs)`: the key keeps a task in the first release that
    had it, even if it is reopened and ships again. `prs` are its PRs that were in that deployment.
  - Matching is ADR-B10's ancestry check, over more tasks: also those no release has yet that already sit
    in a done column (moved by hand, `close_on = merge`) or are archived. Only PRs with a stored
    `merge_sha` count there, so the first release doesn't list the project's whole history.
  - `previous_sha`: the newest successful deployment to the same environment with another SHA (from
    `deployments`), so redeploying a commit doesn't make it its own rollback target.
  - `task_pull_requests.merged_by`: GitHub login, from the PR event; empty for PRs merged before.
- **Alternatives**: *Derive releases from `deploy.shipped` events* — audit rows are pruned (audit.md), and
  tasks that were not moved have none. *Match by commit range `previous...sha`* — misses tasks after a
  rollback or a dropped event; "not in a release yet" doesn't.
- **Consequences**: + release notes need no one to write them. − A deployment dropped by a rate limit makes
  no release, and past the 100 compares the rest wait: those tasks are listed in the next release.
  − Deleting a task removes it from its release.

### ADR-B12: QA is a person's call — the manual gate (OSF-129)
- **Context**: Deploy signals (ADR-B10) move tasks only where CD creates GitHub deployments, and no
  signal says that someone checked the result. Without them a merged task is dragged by hand and nobody
  can see who judged it, or why it came back.
- **Decision**: Migration 000051, `internal/api/qa.go`.
  - `board_statuses.qa` (bool, active columns only, one per project, like `on_merge`): where a QA pass
    lands. Seeded on `QA passed`; existing boards with that column after their `on_merge` one get it.
  - The gate applies in the merged columns: the `on_merge` column and the active ones after it (without
    one, from the first active column with a `deploy_env`), the same rule as the "Merged, not released" filter.
  - Pass moves to the `qa` column, skipping those between (On staging means nothing without deployments);
    without a `qa` column, to the next active one; from the last one it is only recorded.
  - Fail needs a note. It is recorded as `task.qa` and as `pr.feedback {source: qa}`, so the next claim's
    `feedback`, the round cap (`MaxFeedbackRounds`), the watchdog and the metrics treat it like a failed
    check or review. The criteria are unticked: the fix is checked from scratch.
  - While the newest of a task's merges and QA results is a fail (`QAFailed`), a replayed event of the old
    merge or a deployment containing it doesn't move the task: its rework isn't merged yet.
  - Release moves to the first done column after QA, which closes the issue like any move to done
    (ADR-B09). With `close_on = merge` there is no release step.
  - `task_acceptance`: the criteria of the last refine hand-back. All must be ticked to pass; the owner can
    override with a reason, kept in the `task.qa` event.
- **Alternatives**: *Find the column by its name* — breaks on rename. *Put the criteria in the task's own
  checklist* — anyone could edit or delete them there, and the gate with them.
- **Consequences**: + who passed or failed a task, and why, is in the activity feed. − Dragging a card
  still bypasses the gate, on purpose: the board stays the members'. − Tasks refined before the migration
  have no stored criteria.

## Risks

| Risk | Mitigation |
|---|---|
| Optimistic state diverges from server (failed move) | Revert on error + toast; `refresh()` after every action. |
| Fractional keys grow unbounded | Creates rebalance the column when the new top key would pass 50 chars (same tx, `rewrite_task_positions`); moves don't yet. |
| Scope creep toward full ClickUp | Phases; phase 3 items each need their own decision. |
| Project-row lock contention once teams exist | Switch to per-status lock or advisory lock keyed by status id. |
| XSS through markdown | **Mitigated**: rendered with `react-markdown` + `remark-gfm`, raw HTML disabled (no `rehype-raw`, no `dangerouslySetInnerHTML`), default URL transform blocks `javascript:` links, links open with `target="_blank"` and `rel="noopener noreferrer"`. |
| Status delete with tasks | FK `RESTRICT` + 409 + UI "move tasks to" flow. |

## Build order

1. ✅ Migration 000002 + sqlc queries + fractional-key func with tests (`internal/board`).
2. ✅ Board endpoints (statuses, tasks, tags, move) in `internal/api/board.go` + `api_test.go` cases: authz cross-project ids,
   concurrent moves, status delete 409, seeded statuses on project create.
3. ✅ Storefront `board/page.js` + `components/factory/board/`: columns, cards, quick add, dnd-kit (pointer, touch, keyboard incl. ←/→ across columns), optimistic actions, column add/rename/move/collapse/delete.
4. ✅ Task detail sheet (`?task=KEY`, fields save on blur/change) + tags (create/attach/detach) + filters in URL (`q`, `priority`, `tag`, `due`; `archived=1` server-side) + column settings dialog (colour, category, WIP). Description is stored Markdown and rendered in the sheet with `react-markdown` + `remark-gfm` (raw HTML disabled, links open in a new tab with `rel="noopener noreferrer"`).
5. Phase 2 items, one PR each. Done: ✅ group-by (`?group=`), ✅ subtasks.
