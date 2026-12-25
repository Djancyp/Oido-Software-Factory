-- Release notes (OSF-139, board.md ADR-B11).

-- What the environment ran before this SHA. Read from deployments, so a
-- redeploy of the same commit still points at a different one.
-- name: PreviousSha :one
SELECT sha FROM deployments
WHERE project_id = $1 AND github_repo_id = $2 AND sha <> $3 AND state = 'success'
  AND lower(environment) = lower(sqlc.arg(environment)::text)
ORDER BY id DESC
LIMIT 1;

-- name: CreateRelease :one
INSERT INTO releases (project_id, github_repo_id, deployment_id, repo, sha, previous_sha, url)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING id;

-- A task an earlier release has stays there; one deleted meanwhile is skipped.
-- name: AddReleaseTask :exec
INSERT INTO release_tasks (task_id, release_id, prs)
SELECT t.id, sqlc.arg(release_id)::uuid, sqlc.arg(prs)::int[]
FROM tasks t WHERE t.id = $1 AND t.project_id = $2
ON CONFLICT (task_id) DO NOTHING;

-- Newest first.
-- name: ListReleases :many
SELECT id, repo, sha, previous_sha, deployed_at, url FROM releases
WHERE project_id = $1
ORDER BY deployed_at DESC, id
LIMIT $2;

-- name: ListReleaseTasks :many
SELECT rt.release_id, t.id AS task_id, t.number, t.title
FROM release_tasks rt JOIN tasks t ON t.id = rt.task_id
WHERE rt.release_id = ANY(sqlc.arg(release_ids)::uuid[])
ORDER BY t.number;

-- name: ListReleasePRs :many
SELECT rt.task_id, tp.number, tp.title, tp.url, COALESCE(tp.merged_by, '')::text AS merged_by
FROM release_tasks rt
JOIN releases r ON r.id = rt.release_id
JOIN task_pull_requests tp ON tp.task_id = rt.task_id AND tp.github_repo_id = r.github_repo_id AND tp.number = ANY(rt.prs)
WHERE rt.release_id = ANY(sqlc.arg(release_ids)::uuid[])
ORDER BY tp.number;

-- The release a task went out in. No row: not released.
-- name: TaskRelease :one
SELECT r.id, r.sha, r.deployed_at
FROM release_tasks rt JOIN releases r ON r.id = rt.release_id
WHERE rt.task_id = $1;
