-- Ticket triage (docs/architecture/triage.md). Worker queries run without a
-- user: the worker locks the project row first (LockProjectByID). API queries
-- join projects for owner_id.

-- ---- key (API)

-- name: SetTriageKey :execrows
INSERT INTO project_triage (project_id, key_enc)
SELECT p.id, sqlc.arg(key_enc) FROM projects p WHERE p.id = sqlc.arg(project_id) AND p.owner_id = sqlc.arg(owner_id)
ON CONFLICT (project_id) DO UPDATE SET key_enc = EXCLUDED.key_enc, created_at = now();

-- name: DeleteTriageKey :execrows
DELETE FROM project_triage pt USING projects p
WHERE pt.project_id = p.id AND p.id = $1 AND p.owner_id = $2;

-- name: TriageEnabled :one
SELECT EXISTS (SELECT 1 FROM project_triage WHERE project_id = $1);

-- name: TriageKey :one
SELECT key_enc, auto_apply FROM project_triage WHERE project_id = $1;

-- name: TriageAutoApply :one
SELECT auto_apply FROM project_triage WHERE project_id = $1;

-- name: SetTriageAutoApply :execrows
UPDATE project_triage pt SET auto_apply = sqlc.arg(auto_apply)
FROM projects p
WHERE pt.project_id = p.id AND p.id = sqlc.arg(project_id) AND p.owner_id = sqlc.arg(owner_id);

-- ---- hints (API; NULL clears)

-- name: SetStatusHint :execrows
UPDATE board_statuses s SET triage_hint = sqlc.narg(hint)
FROM projects p
WHERE s.project_id = p.id AND s.id = sqlc.arg(id) AND p.id = sqlc.arg(project_id) AND p.id IN (SELECT project_id FROM project_members WHERE user_id = sqlc.arg(user_id));

-- name: SetTagHint :execrows
UPDATE tags g SET triage_hint = sqlc.narg(hint)
FROM projects p
WHERE g.project_id = p.id AND g.id = sqlc.arg(id) AND p.id = sqlc.arg(project_id) AND p.id IN (SELECT project_id FROM project_members WHERE user_id = sqlc.arg(user_id));

-- ---- jobs

-- Queue (or re-queue) one task; only if triage is on for its project.
-- name: EnqueueTriage :execrows
INSERT INTO triage_jobs (task_id)
SELECT t.id FROM tasks t
JOIN projects p ON p.id = t.project_id
JOIN project_triage pt ON pt.project_id = p.id
WHERE t.id = $1 AND p.id = $2 AND p.id IN (SELECT project_id FROM project_members WHERE user_id = $3)
ON CONFLICT (task_id) DO UPDATE SET next_attempt = now(), attempts = 0, last_error = NULL, enqueued_at = now();

-- Open tasks never triaged and not queued, oldest first.
-- name: EnqueueUntriaged :execrows
INSERT INTO triage_jobs (task_id)
SELECT t.id FROM tasks t
JOIN projects p ON p.id = t.project_id
JOIN project_triage pt ON pt.project_id = p.id
JOIN board_statuses s ON s.id = t.status_id
WHERE p.id = sqlc.arg(project_id) AND p.id IN (SELECT project_id FROM project_members WHERE user_id = sqlc.arg(user_id))
  AND t.archived_at IS NULL AND s.category <> 'done'
  AND NOT EXISTS (SELECT 1 FROM triage_runs r WHERE r.task_id = t.id)
ORDER BY t.number
LIMIT sqlc.arg(max_tasks)
ON CONFLICT (task_id) DO NOTHING;

-- Queue (or re-queue) every open task in one column. Re-runs are safe:
-- triage fills blanks only and skips dismissed suggestions.
-- name: EnqueueStatus :execrows
INSERT INTO triage_jobs (task_id)
SELECT t.id FROM tasks t
JOIN projects p ON p.id = t.project_id
JOIN project_triage pt ON pt.project_id = p.id
JOIN board_statuses s ON s.id = t.status_id
WHERE p.id = sqlc.arg(project_id) AND p.id IN (SELECT project_id FROM project_members WHERE user_id = sqlc.arg(user_id)) AND s.id = sqlc.arg(status_id)
  AND t.archived_at IS NULL AND s.category <> 'done'
ORDER BY t.number
LIMIT sqlc.arg(max_tasks)
ON CONFLICT (task_id) DO UPDATE SET next_attempt = now(), attempts = 0, last_error = NULL, enqueued_at = now();

-- Leases one due job for 2 min (SKIP LOCKED: several workers are safe).
-- name: LeaseTriage :one
UPDATE triage_jobs SET next_attempt = now() + interval '2 minutes', attempts = attempts + 1
WHERE task_id = (
    SELECT task_id FROM triage_jobs WHERE next_attempt <= now()
    ORDER BY next_attempt LIMIT 1 FOR UPDATE SKIP LOCKED
)
RETURNING task_id, attempts;

-- retry_secs < 0: give up (shown in the task panel until re-queued).
-- name: TriageFailed :exec
UPDATE triage_jobs SET last_error = sqlc.arg(error)::text,
    next_attempt = CASE WHEN sqlc.arg(retry_secs)::float8 < 0 THEN 'infinity'
                        ELSE now() + make_interval(secs => sqlc.arg(retry_secs)::float8) END
WHERE task_id = sqlc.arg(task_id);

-- name: DeleteTriageJob :exec
DELETE FROM triage_jobs WHERE task_id = $1;

-- ---- what triage reads

-- name: TriageTask :one
SELECT t.id, t.project_id, t.number, t.title, t.description, t.priority, t.status_id,
       t.archived_at, t.actionable, s.category, p.key AS project_key,
       COALESCE((SELECT ir.full_name FROM task_github l
        JOIN project_repos pr ON pr.project_id = l.project_id AND pr.github_repo_id = l.github_repo_id
        JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
        WHERE l.task_id = t.id), '')::text AS repo
FROM tasks t
JOIN board_statuses s ON s.id = t.status_id
JOIN projects p ON p.id = t.project_id
WHERE t.id = $1;

-- Only open-category statuses are targets: a move into 'done' would close
-- the linked GitHub issue.
-- name: TriageStatuses :many
SELECT id, name, triage_hint::text AS hint FROM board_statuses
WHERE project_id = $1 AND triage_hint IS NOT NULL AND category <> 'done'
ORDER BY position;

-- name: TriageTags :many
SELECT id, name, triage_hint::text AS hint FROM tags
WHERE project_id = $1 AND triage_hint IS NOT NULL
ORDER BY name;

-- Duplicate candidates: older open tasks sharing words with the title,
-- best text match first. Linked tasks (a dependency either way, parent or
-- subtask) are related work, not duplicates: a refine split's parts block
-- their parent and share its words. ponytail: no FTS index, a scan of ≤5 000 rows
-- (ADR-B06 cap); add a GIN index on the expression if boards outgrow it.
-- name: DuplicateCandidates :many
WITH q AS (
    SELECT to_tsquery('english', string_agg(quote_literal(w), ' | ')) AS query
    FROM unnest(tsvector_to_array(to_tsvector('english', sqlc.arg(title)::text))) AS w
)
SELECT t.id, t.number, t.title, t.description
FROM tasks t
JOIN board_statuses s ON s.id = t.status_id, q
WHERE t.project_id = sqlc.arg(project_id) AND t.number < sqlc.arg(number)
  AND t.archived_at IS NULL AND s.category <> 'done'
  AND q.query IS NOT NULL
  AND to_tsvector('english', t.title || ' ' || t.description) @@ q.query
  AND t.id IS DISTINCT FROM (SELECT x.parent_id FROM tasks x WHERE x.id = sqlc.arg(task_id))
  AND t.parent_id IS DISTINCT FROM sqlc.arg(task_id)
  AND NOT EXISTS (SELECT 1 FROM task_dependencies d
                  WHERE (d.task_id = sqlc.arg(task_id) AND d.blocker_id = t.id)
                     OR (d.blocker_id = sqlc.arg(task_id) AND d.task_id = t.id))
ORDER BY ts_rank(to_tsvector('english', t.title || ' ' || t.description), q.query) DESC, t.number DESC
LIMIT 10;

-- ---- what triage writes (under the project lock)

-- name: TaskHasTag :one
SELECT EXISTS (SELECT 1 FROM task_tags WHERE task_id = $1 AND tag_id = $2);

-- name: AddTaskTag :execrows
INSERT INTO task_tags (project_id, task_id, tag_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: RemoveTaskTag :exec
DELETE FROM task_tags WHERE task_id = $1 AND tag_id = $2;

-- name: SetTaskPriority :exec
UPDATE tasks SET priority = $2, updated_at = now() WHERE id = $1;

-- name: SetTaskActionable :exec
UPDATE tasks SET actionable = $2, updated_at = now() WHERE id = $1;

-- name: SetTaskArchived :exec
UPDATE tasks SET archived_at = CASE WHEN sqlc.arg(archived)::bool THEN COALESCE(archived_at, now()) END,
                 updated_at = now()
WHERE id = sqlc.arg(id);

-- name: StatusCategory :one
SELECT category FROM board_statuses WHERE id = $1 AND project_id = $2;

-- name: CreateTriageRun :one
INSERT INTO triage_runs (project_id, task_id, model, request, response, applied, suggested)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING id;

-- ---- runs (API)

-- name: LatestTriageRun :one
SELECT r.* FROM triage_runs r
JOIN projects p ON p.id = r.project_id
WHERE r.task_id = $1 AND p.id = $2 AND p.id IN (SELECT project_id FROM project_members WHERE user_id = $3)
ORDER BY r.created_at DESC LIMIT 1;

-- name: GetTriageRunForUpdate :one
SELECT * FROM triage_runs WHERE id = $1 AND project_id = $2 FOR UPDATE;

-- name: UpdateTriageRun :exec
UPDATE triage_runs SET applied = $2, suggested = $3, undone_at = $4 WHERE id = $1;

-- name: TriageJobState :one
SELECT j.attempts, j.last_error, j.next_attempt = 'infinity' AS gave_up
FROM triage_jobs j WHERE j.task_id = $1;

-- Board badges: per triaged task, open suggestions in its latest run.
-- name: TriageBadges :many
SELECT DISTINCT ON (r.task_id) r.task_id,
       (SELECT count(*) FROM jsonb_array_elements(r.suggested) e WHERE e->>'state' = 'open')::int AS open_suggestions
FROM triage_runs r
WHERE r.project_id = $1
ORDER BY r.task_id, r.created_at DESC;

-- Every suggestion made for a task so far (dismissals are remembered).
-- name: PastSuggestions :many
SELECT suggested FROM triage_runs WHERE task_id = $1;

-- A refiner reads the repo and settles actionable, priority and blockers
-- itself, so triage's open guesses on those are superseded (pipeline.md).
-- Only the newest run matters to the gate. Rows touched = 0 when none was open.
-- name: SupersedeTriageSuggestions :execrows
UPDATE triage_runs SET suggested = (
    SELECT jsonb_agg(CASE WHEN e->>'state' = 'open' AND e->>'kind' IN ('actionable', 'priority', 'dependency')
                          THEN jsonb_set(e, '{state}', '"superseded"') ELSE e END ORDER BY ord)
    FROM jsonb_array_elements(suggested) WITH ORDINALITY AS x(e, ord))
WHERE id = (SELECT r.id FROM triage_runs r WHERE r.task_id = $1 ORDER BY r.created_at DESC LIMIT 1)
  AND EXISTS (SELECT 1 FROM jsonb_array_elements(suggested) e
              WHERE e->>'state' = 'open' AND e->>'kind' IN ('actionable', 'priority', 'dependency'));

-- Undo of an applied dependency: only an edge triage itself made.
-- name: RemoveTriageDependency :exec
DELETE FROM task_dependencies WHERE task_id = $1 AND blocker_id = $2 AND source = 'triage';
