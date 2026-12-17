-- Every query is scoped by owner_id: a project of another user is "not found".

-- name: ListProjects :many
SELECT * FROM projects WHERE owner_id = $1 ORDER BY created_at DESC;

-- name: CreateProject :one
INSERT INTO projects (owner_id, name) VALUES ($1, $2) RETURNING *;

-- name: GetProject :one
SELECT * FROM projects WHERE id = $1 AND owner_id = $2;

-- name: RenameProject :one
UPDATE projects SET name = $3, updated_at = now()
WHERE id = $1 AND owner_id = $2
RETURNING *;

-- name: DeleteProject :execrows
DELETE FROM projects WHERE id = $1 AND owner_id = $2;

-- name: ListProjectRepos :many
SELECT ir.repo_id, ir.full_name, ir.private, ir.installation_id,
       ir.description, ir.stargazers_count, ir.forks_count, ir.language, ir.languages
FROM project_repos pr
JOIN projects p ON p.id = pr.project_id
JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
WHERE pr.project_id = $1 AND p.owner_id = $2
ORDER BY ir.full_name;

-- Allocates only if the project is the user's AND the repo is granted to an
-- unsuspended installation the user can use. 0 rows → not allowed / not found.
-- name: AllocateRepo :execrows
INSERT INTO project_repos (project_id, installation_id, github_repo_id)
SELECT p.id, ir.installation_id, ir.repo_id
FROM projects p
JOIN installation_repos ir ON ir.repo_id = sqlc.arg(repo_id)
JOIN user_installations ui ON ui.installation_id = ir.installation_id AND ui.user_id = p.owner_id
JOIN github_installations gi ON gi.id = ir.installation_id AND gi.suspended_at IS NULL
WHERE p.id = sqlc.arg(project_id) AND p.owner_id = sqlc.arg(owner_id)
LIMIT 1
ON CONFLICT (project_id, github_repo_id) DO UPDATE SET installation_id = EXCLUDED.installation_id;

-- name: UnallocateRepo :execrows
DELETE FROM project_repos pr
USING projects p
WHERE pr.project_id = p.id AND p.id = $1 AND p.owner_id = $2 AND pr.github_repo_id = $3;
