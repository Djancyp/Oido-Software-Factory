-- Issue-body dependencies and PR links (agent-queue.md step 5).

-- name: GithubBlockers :many
SELECT blocker_id FROM task_dependencies WHERE task_id = $1 AND source = 'github';

-- name: DeleteDependency :exec
DELETE FROM task_dependencies WHERE task_id = $1 AND blocker_id = $2;

-- Projects that have the repo allocated (issue sync or not): a PR naming
-- OSF-42 links to task 42 of the project keyed OSF.
-- name: ProjectsWithRepo :many
SELECT p.id, p.key FROM project_repos pr JOIN projects p ON p.id = pr.project_id
WHERE pr.github_repo_id = $1;

-- name: TaskForPR :one
SELECT t.id, s.category FROM tasks t JOIN board_statuses s ON s.id = t.status_id
WHERE t.project_id = $1 AND t.number = $2;

-- Upsert unless the stored row is newer (out-of-order delivery).
-- name: TaskPRState :one
SELECT state FROM task_pull_requests WHERE task_id = $1 AND github_repo_id = $2 AND number = $3;

-- name: UpsertTaskPR :execrows
INSERT INTO task_pull_requests (task_id, project_id, github_repo_id, number, title, url, state, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (task_id, github_repo_id, number) DO UPDATE
SET title = EXCLUDED.title, url = EXCLUDED.url, state = EXCLUDED.state, updated_at = EXCLUDED.updated_at
WHERE task_pull_requests.updated_at <= EXCLUDED.updated_at;

-- checks: failure if any app failed, pending if any is running, success if
-- all passed, '' if no CI reported.
-- name: ListProjectPRs :many
SELECT tp.task_id, tp.number, tp.title, tp.url, tp.state, COALESCE(tp.review_state, '')::text AS review_state,
       COALESCE((SELECT CASE WHEN bool_or(c.conclusion IN ('failure', 'timed_out', 'action_required', 'startup_failure')) THEN 'failure'
                             WHEN bool_or(c.conclusion IS NULL) THEN 'pending' ELSE 'success' END
                 FROM pr_checks c WHERE c.github_repo_id = tp.github_repo_id AND c.pr_number = tp.number), '')::text AS checks
FROM task_pull_requests tp
WHERE tp.project_id = $1 ORDER BY tp.task_id, tp.number;

-- ---------- quality feedback (pipeline.md step 6) ----------

-- Upsert unless the stored row is newer (out-of-order delivery).
-- name: UpsertPRCheck :execrows
INSERT INTO pr_checks (github_repo_id, pr_number, app, head_sha, conclusion, updated_at)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (github_repo_id, pr_number, app) DO UPDATE
SET head_sha = EXCLUDED.head_sha, conclusion = EXCLUDED.conclusion, updated_at = EXCLUDED.updated_at
WHERE pr_checks.updated_at <= EXCLUDED.updated_at;

-- Tasks a PR is linked to, with what feedback routing needs.
-- name: TasksForPR :many
SELECT tp.task_id, tp.project_id, tp.url, s.category,
       EXISTS (SELECT 1 FROM task_claims c WHERE c.task_id = tp.task_id) AS claimed
FROM task_pull_requests tp
JOIN tasks t ON t.id = tp.task_id
JOIN board_statuses s ON s.id = t.status_id
WHERE tp.github_repo_id = $1 AND tp.number = $2;

-- name: SetPRReview :exec
UPDATE task_pull_requests SET review_state = $3 WHERE github_repo_id = $1 AND number = $2;

-- name: CountFeedback :one
SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'pr.feedback';

