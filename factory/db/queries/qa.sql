-- Manual QA gate (OSF-129, board.md ADR-B12). Writes run under the project lock.

-- name: ListAcceptance :many
SELECT ord, text, done FROM task_acceptance WHERE task_id = $1 ORDER BY ord;

-- name: CountOpenAcceptance :one
SELECT count(*) FROM task_acceptance WHERE task_id = $1 AND NOT done;

-- name: ClearAcceptance :exec
DELETE FROM task_acceptance WHERE task_id = $1;

-- name: AddAcceptance :exec
INSERT INTO task_acceptance (task_id, project_id, ord, text) VALUES ($1, $2, $3, $4);

-- name: SetAcceptanceDone :execrows
UPDATE task_acceptance SET done = $4 WHERE task_id = $1 AND project_id = $2 AND ord = $3;

-- A failed QA: every criterion is checked again after the fix.
-- name: UntickAcceptance :exec
UPDATE task_acceptance SET done = false WHERE task_id = $1 AND done;

-- name: ProjectCloseOn :one
SELECT close_on FROM projects WHERE id = $1;

-- name: FirstDoneStatus :one
SELECT id FROM board_statuses WHERE project_id = $1 AND category = 'done' ORDER BY position LIMIT 1;

-- True while the newest of a task's merges and QA results is a failed QA: the
-- merged code is being reworked, so that merge (a replayed event, a later
-- deployment of it) must not move the task on again.
-- name: QAFailed :one
SELECT COALESCE((SELECT action = 'task.qa' AND detail->>'result' = 'fail' FROM audit_events
    WHERE task_id = $1 AND action IN ('task.qa', 'pr.merged') ORDER BY id DESC LIMIT 1), false)::bool AS failed;
