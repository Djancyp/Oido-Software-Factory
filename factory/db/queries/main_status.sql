-- Main-green gate (OSF-134, pipeline.md ADR-P10).

-- Every repo of the project with the CI state of its base branch ('' = never
-- read, or no checks). The gate itself is queue.Gate.
-- name: ProjectMains :many
SELECT ir.full_name, p.main_gate, COALESCE(ms.branch, '')::text AS branch, COALESCE(ms.sha, '')::text AS sha,
       COALESCE(ms.state, '')::text AS state, COALESCE(ms.url, '')::text AS url, ms.since
FROM project_repos pr
JOIN projects p ON p.id = pr.project_id
JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
LEFT JOIN repo_main_status ms ON ms.project_id = pr.project_id AND ms.github_repo_id = pr.github_repo_id
WHERE pr.project_id = $1 ORDER BY ir.full_name;

-- Projects that have the repo, with the branch each one's agents start from
-- (NULL = the repo's default branch).
-- name: MainProjects :many
SELECT project_id, github_repo_id, installation_id, base_branch FROM project_repos WHERE github_repo_id = $1;

-- Not read from GitHub for 15 minutes (never-read first, then oldest).
-- name: MainsDueForRead :many
SELECT pr.project_id, pr.github_repo_id, pr.installation_id, pr.base_branch
FROM project_repos pr
LEFT JOIN repo_main_status ms ON ms.project_id = pr.project_id AND ms.github_repo_id = pr.github_repo_id
WHERE ms.updated_at IS NULL OR ms.updated_at < now() - interval '15 minutes'
ORDER BY ms.updated_at NULLS FIRST
LIMIT $1;

-- Stores one read unless a later one is stored already. Red is sticky: only a
-- success on the same branch clears it, not a new push whose checks haven't
-- finished (or that has none); sha, url and since then keep naming the failure.
-- No row for a repo unallocated meanwhile.
-- name: SetMainStatus :exec
INSERT INTO repo_main_status AS ms (project_id, github_repo_id, branch, sha, state, url, updated_at)
SELECT pr.project_id, pr.github_repo_id, sqlc.arg(branch)::text, sqlc.arg(sha)::text, sqlc.arg(state)::text, sqlc.arg(url)::text, sqlc.arg(read_at)::timestamptz
FROM project_repos pr WHERE pr.project_id = sqlc.arg(project_id) AND pr.github_repo_id = sqlc.arg(github_repo_id)
ON CONFLICT (project_id, github_repo_id) DO UPDATE SET
    branch = EXCLUDED.branch,
    sha = CASE WHEN ms.state = 'failure' AND ms.branch = EXCLUDED.branch AND EXCLUDED.state IN ('', 'pending') THEN ms.sha ELSE EXCLUDED.sha END,
    url = CASE WHEN ms.state = 'failure' AND ms.branch = EXCLUDED.branch AND EXCLUDED.state IN ('', 'pending') THEN ms.url ELSE EXCLUDED.url END,
    state = CASE WHEN ms.state = 'failure' AND ms.branch = EXCLUDED.branch AND EXCLUDED.state IN ('', 'pending') THEN ms.state ELSE EXCLUDED.state END,
    since = CASE WHEN ms.branch = EXCLUDED.branch AND (ms.state = EXCLUDED.state
                   OR (ms.state = 'failure' AND EXCLUDED.state IN ('', 'pending'))) THEN ms.since ELSE now() END,
    updated_at = EXCLUDED.updated_at
WHERE ms.updated_at <= EXCLUDED.updated_at;

-- A failed read: keep what is known, try again in 15 minutes.
-- name: TouchMainStatus :exec
INSERT INTO repo_main_status (project_id, github_repo_id)
SELECT pr.project_id, pr.github_repo_id FROM project_repos pr WHERE pr.project_id = $1 AND pr.github_repo_id = $2
ON CONFLICT (project_id, github_repo_id) DO UPDATE SET updated_at = now();

-- The base branch changed: what was read is about another branch. The next
-- poll (once a minute) reads the new one.
-- name: ForgetMainStatus :exec
DELETE FROM repo_main_status WHERE project_id = $1 AND github_repo_id = $2;
