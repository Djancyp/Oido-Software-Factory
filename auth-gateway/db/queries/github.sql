-- name: UpsertInstallation :exec
INSERT INTO github_installations (id, account_login, account_type, suspended_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (id) DO UPDATE
SET account_login = EXCLUDED.account_login,
    account_type  = EXCLUDED.account_type,
    suspended_at  = EXCLUDED.suspended_at;

-- name: DeleteInstallation :exec
DELETE FROM github_installations WHERE id = $1;

-- name: DeleteUserInstallations :exec
DELETE FROM user_installations WHERE user_id = $1;

-- name: AddUserInstallation :exec
INSERT INTO user_installations (user_id, installation_id) VALUES ($1, $2)
ON CONFLICT DO NOTHING;

-- Drops only repos no longer granted: a delete cascades to factory's
-- project_repos, so unchanged repos must keep their rows.
-- name: PruneInstallationRepos :exec
DELETE FROM installation_repos
WHERE installation_id = sqlc.arg(installation_id)
  AND NOT (repo_id = ANY(sqlc.arg(keep_ids)::bigint[]));

-- repos: JSON array of GitHub repo objects (+ "languages"), one round trip.
-- name: UpsertInstallationRepos :exec
INSERT INTO installation_repos
    (installation_id, repo_id, full_name, private, description, stargazers_count, forks_count, language, languages)
SELECT sqlc.arg(installation_id)::bigint, r.id, r.full_name, r.private, r.description,
       r.stargazers_count, r.forks_count, r.language, COALESCE(r.languages, '{}')
FROM jsonb_to_recordset(sqlc.arg(repos)::jsonb) AS r(
    id bigint, full_name text, private boolean, description text,
    stargazers_count integer, forks_count integer, language text, languages jsonb)
ON CONFLICT (installation_id, repo_id) DO UPDATE
SET full_name = EXCLUDED.full_name, private = EXCLUDED.private,
    description = EXCLUDED.description, stargazers_count = EXCLUDED.stargazers_count,
    forks_count = EXCLUDED.forks_count, language = EXCLUDED.language, languages = EXCLUDED.languages;

-- name: ListUserInstallations :many
SELECT gi.*
FROM github_installations gi
JOIN user_installations ui ON ui.installation_id = gi.id
WHERE ui.user_id = $1
ORDER BY gi.account_login;

-- name: ListUserInstallationRepos :many
SELECT ir.*
FROM installation_repos ir
JOIN user_installations ui ON ui.installation_id = ir.installation_id
WHERE ui.user_id = $1
ORDER BY ir.full_name;


-- name: InstallationActive :one
SELECT EXISTS (SELECT 1 FROM github_installations WHERE id = $1 AND suspended_at IS NULL);
