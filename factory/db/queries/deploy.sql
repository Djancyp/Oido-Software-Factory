-- Deploy signals (OSF-128, board.md ADR-B10).

-- Projects that have the repo and map this environment to a column. No row:
-- no CD configured for it, nothing happens.
-- name: DeployProjects :many
SELECT p.id AS project_id, p.close_on, pr.installation_id,
       s.id AS status_id, s.name AS status_name, s.category, s.position
FROM project_repos pr
JOIN projects p ON p.id = pr.project_id
JOIN board_statuses s ON s.project_id = p.id AND lower(s.deploy_env) = lower(sqlc.arg(environment)::text)
WHERE pr.github_repo_id = $1
ORDER BY p.id;

-- name: DeploymentSeen :one
SELECT EXISTS (SELECT 1 FROM deployments
               WHERE project_id = $1 AND github_repo_id = $2 AND deployment_id = $3 AND state = $4);

-- 0 rows: this state of this deployment was applied already (a replay).
-- name: RecordDeployment :execrows
INSERT INTO deployments (project_id, github_repo_id, deployment_id, repo, environment, sha, state, url, delivery_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (project_id, github_repo_id, deployment_id, state) DO NOTHING;

-- Tasks a deployment may ship: in an active column before the target
-- (forward only), not archived, with a PR merged in this repo.
-- name: DeployCandidates :many
SELECT t.id AS task_id, tp.number, COALESCE(tp.merge_sha, '')::text AS merge_sha
FROM task_pull_requests tp
JOIN tasks t ON t.id = tp.task_id
JOIN board_statuses s ON s.id = t.status_id
WHERE tp.project_id = $1 AND tp.github_repo_id = $2 AND tp.state = 'merged'
  AND t.archived_at IS NULL AND s.category = 'active' AND s.position < sqlc.arg(before)::text
ORDER BY t.id, tp.number;

-- Backfill for PRs merged before merge_sha was stored.
-- name: SetMergeSha :exec
UPDATE task_pull_requests SET merge_sha = $3 WHERE github_repo_id = $1 AND number = $2 AND state = 'merged';

-- The task's column, re-read under the project lock before a move.
-- name: TaskColumn :one
SELECT s.category, s.position FROM tasks t JOIN board_statuses s ON s.id = t.status_id
WHERE t.id = $1 AND t.project_id = $2 AND t.archived_at IS NULL;

-- The board's release chips (OSF-130): per task and environment, the
-- newest deploy event (deploy.shipped or deploy.failed).
-- name: TaskDeploys :many
SELECT DISTINCT ON (task_id, detail->>'environment')
       task_id, COALESCE(detail->>'environment', '')::text AS environment, action, created_at
FROM audit_events
WHERE project_id = $1 AND task_id IS NOT NULL AND action IN ('deploy.shipped', 'deploy.failed')
ORDER BY task_id, detail->>'environment', created_at DESC, id DESC;
