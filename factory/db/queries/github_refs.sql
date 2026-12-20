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
-- name: UpsertTaskPR :exec
INSERT INTO task_pull_requests (task_id, project_id, github_repo_id, number, title, url, state, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (task_id, github_repo_id, number) DO UPDATE
SET title = EXCLUDED.title, url = EXCLUDED.url, state = EXCLUDED.state, updated_at = EXCLUDED.updated_at
WHERE task_pull_requests.updated_at <= EXCLUDED.updated_at;

-- name: ListProjectPRs :many
SELECT task_id, number, title, url, state FROM task_pull_requests
WHERE project_id = $1 ORDER BY task_id, number;
