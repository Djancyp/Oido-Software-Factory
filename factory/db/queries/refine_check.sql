-- Shadow check of refine hand-backs (OSF-119, triage.md). Job table like triage_jobs.

-- Queue (or re-queue) a check; no TypeSafe key on the project = no job.
-- name: EnqueueRefineCheck :exec
INSERT INTO refine_check_jobs (task_id, spec, acceptance)
SELECT sqlc.arg(task_id), sqlc.arg(spec)::text, sqlc.arg(acceptance)::text[]
FROM project_triage WHERE project_id = sqlc.arg(project_id)
ON CONFLICT (task_id) DO UPDATE SET spec = EXCLUDED.spec, acceptance = EXCLUDED.acceptance,
    next_attempt = now(), attempts = 0, last_error = NULL;

-- Leases one due job for 2 min (SKIP LOCKED: several workers are safe).
-- name: LeaseRefineCheck :one
UPDATE refine_check_jobs SET next_attempt = now() + interval '2 minutes', attempts = attempts + 1
WHERE task_id = (
    SELECT task_id FROM refine_check_jobs WHERE next_attempt <= now()
    ORDER BY next_attempt LIMIT 1 FOR UPDATE SKIP LOCKED
)
RETURNING task_id, spec, acceptance, attempts;

-- retry_secs < 0: give up (kept with its error).
-- name: RefineCheckFailed :exec
UPDATE refine_check_jobs SET last_error = sqlc.arg(error)::text,
    next_attempt = CASE WHEN sqlc.arg(retry_secs)::float8 < 0 THEN 'infinity'
                        ELSE now() + make_interval(secs => sqlc.arg(retry_secs)::float8) END
WHERE task_id = sqlc.arg(task_id);

-- name: DeleteRefineCheckJob :exec
DELETE FROM refine_check_jobs WHERE task_id = $1;

-- name: CreateRefineCheckRun :exec
INSERT INTO refine_check_runs (project_id, task_id, model, request, response,
    spec_addresses_ticket, acceptance_observable, no_scope_creep)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- Members only, like LatestTriageRun.
-- name: LatestRefineCheckRun :one
SELECT r.id, r.model, r.created_at, r.spec_addresses_ticket, r.acceptance_observable, r.no_scope_creep
FROM refine_check_runs r
WHERE r.task_id = sqlc.arg(task_id) AND r.project_id = sqlc.arg(project_id)
  AND r.project_id IN (SELECT project_id FROM project_members WHERE user_id = sqlc.arg(user_id))
ORDER BY r.created_at DESC LIMIT 1;
