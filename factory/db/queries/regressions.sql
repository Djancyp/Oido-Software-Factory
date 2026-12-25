-- Post-merge regressions (OSF-135, pipeline.md stage 5).

-- What the last read stored for the repo, before this read replaces it.
-- name: MainStatusBefore :one
SELECT branch, sha, state, updated_at FROM repo_main_status WHERE project_id = $1 AND github_repo_id = $2;

-- Task PRs merged in this repo since the last read, newest first: the suspects
-- for a main that turned red. Only those with a stored merge commit.
-- name: MergedSince :many
SELECT tp.task_id, tp.number, tp.title, tp.url, tp.merge_sha::text AS merge_sha
FROM task_pull_requests tp
WHERE tp.project_id = $1 AND tp.github_repo_id = $2 AND tp.state = 'merged'
  AND tp.merge_sha IS NOT NULL AND tp.updated_at >= $3
ORDER BY tp.updated_at DESC, tp.number DESC;

-- The task's newest merged PR in this repo (a failed deploy's culprit).
-- name: TaskMergedPR :one
SELECT number, title, url, COALESCE(merge_sha, '')::text AS merge_sha FROM task_pull_requests
WHERE task_id = $1 AND github_repo_id = $2 AND state = 'merged'
ORDER BY updated_at DESC, number DESC LIMIT 1;

-- This break has a ticket already, still open: one per repo, not one per red commit.
-- name: OpenRegression :one
SELECT r.id, r.ticket_id FROM regressions r
JOIN tasks t ON t.id = r.ticket_id AND t.archived_at IS NULL
JOIN board_statuses s ON s.id = t.status_id AND s.category <> 'done'
WHERE r.project_id = $1 AND r.github_repo_id = $2 AND r.kind = $3
ORDER BY r.created_at DESC LIMIT 1;

-- name: RegressionFiled :one
SELECT EXISTS (SELECT 1 FROM regressions WHERE project_id = $1 AND github_repo_id = $2 AND kind = $3 AND sha = $4);

-- name: CreateRegression :one
INSERT INTO regressions (project_id, github_repo_id, kind, sha, ticket_id) VALUES ($1, $2, $3, $4, $5)
RETURNING id;

-- name: AddRegressionCulprit :exec
INSERT INTO regression_culprits (regression_id, task_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- Urgent and ready for an agent: the gate lets fixes-main through, but not an unjudged one.
-- name: MarkRegressionTicket :exec
UPDATE tasks SET priority = 'urgent', actionable = true, updated_at = now() WHERE id = $1;

-- name: TaskLabel :one
SELECT (p.key || '-' || t.number::text)::text AS label, t.title FROM tasks t JOIN projects p ON p.id = t.project_id WHERE t.id = $1;

-- Tasks blamed by a regression whose ticket is still open: the board's chip.
-- name: RegressedTasks :many
SELECT DISTINCT c.task_id FROM regression_culprits c
JOIN regressions r ON r.id = c.regression_id
JOIN tasks t ON t.id = r.ticket_id AND t.archived_at IS NULL
JOIN board_statuses s ON s.id = t.status_id AND s.category <> 'done'
WHERE r.project_id = $1;

-- name: RepoFullName :one
SELECT full_name FROM installation_repos WHERE installation_id = $1 AND repo_id = $2;
