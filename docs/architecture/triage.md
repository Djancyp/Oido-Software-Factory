# Ticket Triage — Design

Status: **Accepted** (2026-12-19). Built: steps 1–5.
Builds on board.md (tasks, statuses, tags) and github-issues.md (imported issues, label sync).

Goal: new tickets on a project board get sorted automatically, with a column, tags, a priority and
duplicate detection, by TypeSafe's Jev. The feature is available to projects whose owner has saved a
TypeSafe API key.

## Requirements

Decided with the user (2026-12-19):
- **Outputs:** column (status), tags, priority, duplicate.
- **Auto-apply when sure.** Clear answers are written; unsure ones become suggestions with Accept and
  Dismiss. Every run can be undone.
- **Trigger:** every new task, including imported GitHub issues. Also a "Triage now / again" button on
  a task and "Triage untriaged tasks" in project settings.
- **Key:** each project owner pastes their own TypeSafe key. It is checked, stored encrypted and never
  returned. No key means triage is off.
- **Targets:** only columns and tags with a `triage_hint`.
- **Imported issues:** fill blanks only. Labels are never removed.
- **Duplicates:** archive when sure, otherwise flag.
- **Not a ticket:** entries such as "test" or "asdf" are archived when sure, otherwise flagged. They
  are archived, not deleted, so undo brings them back. Vague tickets such as "Slow" are kept and go
  to "Needs info".

Defaults taken where the user didn't answer:
- A sure duplicate that is linked to a GitHub issue is **only flagged**. Archiving doesn't close the
  issue, and closing it would be an outward action.
- Human edits lock a field (ADR-T05).

### Non-functional
- A TypeSafe failure is an error with a retry, never read as "no". After 8 attempts, or on 401/400/422,
  the job gives up and shows the error in the task panel.
- Every run stores the exact request and response, for audit and replay.
- The key is never in an API response or a log line. It is sealed at rest with the project id as AEAD
  associated data.
- Cost: one request per task. Bulk runs are capped at 500 tasks per click.

## Architecture

```mermaid
graph TD
    API["factory API<br/>POST task / imported issue"] -- "INSERT tasks" --> T[("tasks")]
    T -- "trigger triage_enqueue<br/>(project has a key)" --> J[("triage_jobs")]
    W["triage worker<br/>(goroutine in factory)"] -- "lease SKIP LOCKED" --> J
    W -- "POST /v1/systemone<br/>Bearer project key" --> TS["TypeSafe Jev 1.16"]
    W -- "project lock: apply, store run" --> R[("tasks, task_tags,<br/>triage_runs")]
    R -- "tag added → github_outbox trigger" --> GH["GitHub sync (labels)"]
    UI["task panel"] -- "accept / dismiss / undo" --> API
```

1. A task insert queues a job in `triage_jobs`, through a trigger so every insert path is covered,
   whether from the API or the syncer.
2. The worker leases the job and reads the task, the hinted columns and tags, and up to 10 duplicate
   candidates from Postgres full-text search. It then sends **one** request (questions.go).
3. Under the project row lock, the same lock the board API takes, the worker re-reads the task.
   `Decide` (decide.go) maps the answers to actions, the worker applies the sure ones and stores the
   run.

## Questions (internal/triage/questions.go)

The state is `{ticket: {key, title, description (≤ 8 000 chars), source}}`, where source is "created on
the project board" or "GitHub issue in owner/repo".

| id | type | asks |
|---|---|---|
| `status` | choice over hinted columns (name → hint) | Which board column does `ticket` belong in? |
| `status_fits` | noul, columns embedded | Does `ticket` match the description of any column? (the companion Noul, because a Choice always picks one) |
| `tag_<id>` | noul per hinted tag | Does `label.applies_to` describe `ticket`? |
| `priority` | score, 4 situational levels (low…urgent) | How urgent is the work `ticket` asks for? |
| `work_item` | noul | Is `ticket` a work item for the project? Vague tickets count; placeholders, test entries and remarks don't. |
| `concrete` | noul, companion to `priority` | Does `ticket` describe a concrete problem or request? (A Score always picks a level: "test" came back 96% "low".) |
| `dup_<id>` | noul per candidate, candidate embedded | Does `ticket` report the same problem or request as `existing_ticket`? |
| `actionable` | noul | Could an engineer start work on `ticket` without asking anyone a question, and tell when it is done? (agent-queue.md) |
| `dep_<id>` | noul per duplicate candidate | Must `existing_ticket` be finished before work on `ticket` can start? (agent-queue.md) |

## Truth table (internal/triage/decide.go)

| Field | Applied when | Suggested when | Never |
|---|---|---|---|
| Not a ticket | P(work item) ≤ 0.1 and task not linked → archive, nothing else applied | P(work item) < 0.3 | — |
| Duplicate | best P ≥ 0.9 and task not linked to an issue → archive, nothing else applied | P ≥ 0.6 | — |
| Column | task in a `todo` column, P(choice) ≥ 0.8 and fit ≥ 0.7 | P ≥ 0.5 and fit ≥ 0.3 | `done` columns, or a task already started |
| Tag | P ≥ 0.8 | P ≥ 0.5 | removing a tag |
| Priority | priority is `none`, concrete ≥ 0.7 and P(top level) ≥ 0.6 | concrete ≥ 0.3 and P ≥ 0.4 | overriding a set priority, or a placeholder ticket |
| Actionable | not judged yet and P ≥ 0.7 (true) or ≤ 0.3 (false) | between: the nearer side | overriding a person's value |
| Dependency | P ≥ 0.85, candidate not a duplicate, edge not there yet, no cycle; Undo removes the edge | P ≥ 0.7, or a sure one that would close a cycle | accepting a cycle (409) |

A ticket marked not actionable is cleared and queued again when its title or description changes
(trigger `actionable_retriage`, migration 000008).

The priority rule reads the most likely level rather than the Score mean, because the mean hides
two-peaked answers. A suggestion that was dismissed is never made again for that task.

## API (factory service paths)

| Method | Path | Purpose |
|---|---|---|
| GET | `/projects/{id}/triage` | `{available, enabled, auto_apply}`. Never the key. |
| PATCH | `/projects/{id}/triage` | `{"auto_apply": bool}`. Off: every change becomes a suggestion. Default on. 204. |
| PUT | `/projects/{id}/triage-key` | `{key}`, checked with `GET /v1/models`. 204. 400 if TypeSafe rejects it, 502 if TypeSafe can't be reached. |
| DELETE | `/projects/{id}/triage-key` | 204, idempotent. Triage turns off and queued jobs are dropped. |
| PATCH | `/projects/{id}/statuses/{sid}` and `/tags/{tag_id}` | `triage_hint` (≤ 500 chars). `""` or `null` clears it. |
| POST | `/projects/{id}/tasks/{tid}/triage` | Queues the task again. 202. 409 if there's no key. |
| POST | `/projects/{id}/triage` | Queues open, never-triaged tasks, at most 500. Returns 202 `{queued}`. |
| POST | `/projects/{id}/statuses/{sid}/triage` | Queues every open task in the column again, triaged or not, at most 500. Skips done columns. Returns 202 `{queued}`. |
| GET | `/projects/{id}/tasks/{tid}/triage` | `{run: {id, applied, suggested, …}, job: {attempts, error, gave_up}}` |
| POST | `/projects/{id}/triage-runs/{rid}/suggestions/{i}/accept\|dismiss` | 204. 409 if no longer open. |
| POST | `/projects/{id}/triage-runs/{rid}/undo` | Reverts the run's applied actions, each only if a person hasn't changed that field since. 204. 409 if already undone. |

`GET /board` adds `triage: {enabled, tasks: {task_id: open_suggestions}}` for the card badges.
Without `TRIAGE_KEY_FILE` the server answers 503 on writes, and `available` is false.

## Data model (factory migration 000004)

- `project_triage(project_id PK, key_enc BYTEA)`. This is a separate table, not a `projects` column,
  because project rows are serialised whole (`SELECT *`).
- `board_statuses.triage_hint` and `tags.triage_hint` (TEXT, 1–500 chars, nullable).
- `triage_jobs(task_id PK, attempts, next_attempt, last_error)`. A `next_attempt` of `infinity` means
  the job gave up.
- `triage_runs(id, project_id, task_id, model, request, response, applied, suggested, undone_at)`.
- Trigger `triage_enqueue` on `INSERT tasks`.

## Security
- The key arrives once over a server action, the owner check runs before it goes to TypeSafe, and it
  is sealed with AES-256-GCM. The master key is `secrets/triage.key`, mounted read-only at
  `TRIAGE_KEY_FILE`. The project id is the associated data, so a sealed blob copied to another
  project's row won't open.
- The key leaves the factory only in `Authorization` headers to `TYPESAFE_API_URL`.
- The ticket text that goes to TypeSafe is the title, the description and the titles and descriptions
  of candidate tasks in the same project. Owners opt in by saving their own key.
- Accept, dismiss and undo are owner-scoped through the project lock, so another user's run id
  returns 404.

## Decisions

### ADR-T01: Triage worker inside factory, Postgres job table
- **Context:** Triage changes tasks under the same lock and authorization as the board. Jobs must
  survive restarts, and retries must back off.
- **Decision:** a `triage_jobs` table filled by a trigger and leased with `SKIP LOCKED`, the same
  pattern as `github_outbox`. A goroutine in factory runs the jobs.
- **Alternatives:**
  - *RabbitMQ queue:* already deployed, but jobs are born in a DB transaction, so they would need an
    outbox anyway.
  - *Separate service:* duplicates authorization and the project lock.
- **Consequences:**
  - Plus: no new infrastructure, the job is atomic with the task insert, and it's easy to inspect.
  - Minus: it polls every 2 s, which is fine at this scale.

### ADR-T02: Raw HTTP, pinned model, one request per task
- **Context:** TypeSafe has Python and JS SDKs but none for Go. Model aliases move, and thresholds are
  tuned per version.
- **Decision:** a small `net/http` client and `Model = "jev-1.16.0"` (LTS, supported 24 months).
  Every question shares one state in one request, the speculative fan-out pattern.
- **Alternatives:**
  - *A request per field:* the state is paid for several times, with no accuracy gain.
  - *The `jev-latest` alias:* thresholds would drift silently.
- **Consequences:**
  - Plus: about 1 call per ticket, at fractions of a cent.
  - Minus: a model bump means re-running the probe (step 4) and re-checking the thresholds.

### ADR-T03: Hints opt columns and tags in
- **Context:** Names like "Review" are ambiguous to a model, and some columns are workflow states
  that no ticket should start in.
- **Decision:** only statuses and tags with a `triage_hint` become options. `done` columns are
  excluded, because moving a task there would close its issue.
- **Alternatives:**
  - *Names only:* no setup, but mis-sorts.
  - *All targets with optional hints:* surprises users with moves they never set up.
- **Consequences:**
  - Plus: explicit and auditable.
  - Minus: some setup before column and tag triage does anything. Priority and duplicate detection
    work without it.

### ADR-T04: Judgments from Jev, decisions in code
- **Context:** TypeSafe's guidance is to ask atomic, observable questions and keep the decision logic
  in code.
- **Decision:**
  - A Choice for the column plus a companion Noul ("does any fit?") instead of a "none" option.
  - A Noul per tag, because several tags can be true at once.
  - A Score with situational levels for priority.
  - A Noul per duplicate candidate.
  - The thresholds and truth table live in `decide.go`, which has a table test.
- **Consequences:**
  - Plus: every outcome can be tested without the API, and the thresholds sit in one file.
  - Minus: the thresholds are starting points from the docs, not tuned values (step 4 tunes them).

### ADR-T05: Fill blanks only; dismissals stick
- **Context:** Auto-apply must not fight a person's edits, especially on GitHub-synced tasks, where
  tags are labels.
- **Decision:**
  - Triage sets priority only while it is `none`.
  - It moves a task only while the task is in a `todo` column.
  - It adds tags and never removes them.
  - It never re-suggests something that was dismissed.
  - Undo reverts a field only if it still holds triage's value.
- **Alternatives:**
  - *Per-field "touched by a human" flags:* exact, but needs a column per field and a hook on every
    write path.
- **Consequences:**
  - Plus: no new columns, and the same rule covers board and imported tickets.
  - Minus: a person who sets priority back to `none` re-opens it to triage, which is acceptable.

## Risks

| Risk | Mitigation |
|---|---|
| Wrong auto-applied tag pushes a GitHub label | High tag threshold (0.8), undo removes it again and pushes the removal |
| Thresholds untuned on real tickets | Step 4 probe, exact payloads kept in `triage_runs` for replay |
| Key leak | Separate table, sealed, never in responses; test asserts no endpoint returns it |
| Runaway cost (bulk) | 500-task cap per click, one request per task, jobs dedupe per task |
| Master key lost/rotated | Jobs fail with "can't be decrypted"; owners re-paste keys |
| Duplicate search misses (FTS on title words) | Ceiling noted in the query; swap for embeddings/rerank if recall is poor |

## Build order

1. ✅ Migration 000004, key sealing (`seal.go`), key endpoints.
2. ✅ Client, questions, decide, and their table test (`internal/triage/triage_test.go`).
3. ✅ Worker, trigger, runs, accept/dismiss/undo, and the API flow test (`internal/api/triage_test.go`).
4. ✅ Live probe, run in the factory container: `go run ./cmd/triage-probe <project-id>`. It uses that
   project's stored key, so the key never leaves the server, and sends 17 synthetic tickets. Payloads
   go to the git-ignored `internal/triage/testdata/live/`.
   - First run on jev-1.16.0, 2026-12-19: every column, tag, priority and duplicate answer pointed the
     expected way.
   - Real tickets such as "test" exposed a gap: they were given a priority. The fix was the `concrete`
     companion Noul.
   - The 0.7/0.3 and 0.8/0.5 starting thresholds were kept. Clear answers came in at 0.95 or above,
     and unsure tags at 0.5–0.8 became suggestions.
5. ✅ Storefront: key and hints in project settings, card badge, triage section in the task panel.

## Refinement check (shadow, OSF-119)

Jev also reads what a refiner hands back, so bad refinements can be measured before anything enforces
them. Migration 000044: `refine_check_jobs` (the spec and acceptance as handed back, same lease and
backoff as `triage_jobs`) and `refine_check_runs` (exact request and response, three probabilities).

- `complete` on a refine claim queues a job in the same transaction, only for a project with a key.
  The worker (`internal/triage/refine_check.go`, run by the triage loop) sends one request of four
  Noul questions over `{ticket, spec, acceptance, touches}`: `spec_addresses_ticket`, `acceptance_observable`,
  `no_scope_creep` and `touches_sensitive` (`touches_sensitive` and `spec_addresses_ticket` feed the opt-in auto-approve, pipeline.md ADR-P09). A missing answer is an error, never a "no".
- `acceptance_observable` and `no_scope_creep` are stored only: no gate, column or approval reads them. Only the
  auto-approve reads the other two, and only if the owner turned it on. A failing TypeSafe leaves only a
  job error. `GET /projects/{id}/tasks/{tid}/triage` adds `refine_check`; the task panel shows the
  percentages. A re-refine clears `approved_at`, so each refinement needs its own approval.
- Enforcement is a later decision, after about 30 checked refinements can be compared with what
  happened to those tickets (changes requested, quality rounds, human edits).

### Tuning, 2026-12-25 (OSF-118)

Measured on the live board's `triage_runs`. Actionable suggestions between 0.5 and 0.9 (39 of them),
by bucket of the model's probability; every resolved one was accepted, none dismissed:

| P | true accepted / open | false accepted / open |
|---|---|---|
| 0.5–0.6 | 6 / 1 | 3 / 3 |
| 0.6–0.7 | 4 / 3 | 3 / 3 |
| 0.7–0.8 | 8 / 2 | 3 / 0 |

- Actionable apply lines moved from 0.8 / 0.2 to 0.7 / 0.3: all 11 resolved in the 0.7–0.8 band were
  accepted by a person (2 are still open), and a wrong "true" costs one `needs_info` release. Nothing was ever dismissed,
  so there is no data to go lower; the 0.5–0.7 bands stay suggestions.
- Dependency answers ran 0.77–0.99: 18 accepted, 1 dismissed (0.76). Apply at 0.85, suggest from 0.7.
  A wrong edge only delays work and is removed by Undo or by hand. A sure one that would close a cycle
  becomes a suggestion instead of failing the job.
- A refine `complete` marks the task's open actionable, priority and dependency suggestions
  `superseded`: the refiner reads the repo and settles them itself. Tag, column, duplicate and
  not-a-ticket suggestions are left alone.
