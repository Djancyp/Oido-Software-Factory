-- Browser-approved agent login (OSF-3). See migration 000023.

-- name: CreateAgentLogin :one
INSERT INTO agent_logins (device_hash, user_code, client)
VALUES ($1, $2, $3)
RETURNING id, user_code, expires_at;

-- The login a member is about to approve: pending and not expired.
-- name: PendingAgentLogin :one
SELECT id, user_code, client, created_at, expires_at FROM agent_logins
WHERE user_code = $1 AND expires_at > now() AND approved_by IS NULL AND denied_at IS NULL;

-- Approve for a project the approver is a member of; 0 rows = unknown,
-- expired, already decided, or not their project.
-- name: ApproveAgentLogin :execrows
UPDATE agent_logins l SET approved_by = sqlc.arg(user_id), project_id = sqlc.arg(project_id), token_name = sqlc.arg(token_name),
  tasks_write = sqlc.arg(tasks_write)
WHERE l.user_code = sqlc.arg(user_code) AND l.expires_at > now() AND l.approved_by IS NULL AND l.denied_at IS NULL
  AND EXISTS (SELECT 1 FROM project_members m WHERE m.project_id = sqlc.arg(project_id) AND m.user_id = sqlc.arg(user_id));

-- name: DenyAgentLogin :execrows
UPDATE agent_logins SET denied_at = now()
WHERE user_code = $1 AND expires_at > now() AND approved_by IS NULL AND denied_at IS NULL;

-- Poll: lock the row so two polls can't both mint. polled_at is the
-- previous poll (slow_down); the caller updates it.
-- name: AgentLoginForPoll :one
SELECT id, expires_at, polled_at, approved_by, project_id, token_name, denied_at, client, tasks_write
FROM agent_logins WHERE device_hash = $1 FOR UPDATE;

-- name: TouchAgentLogin :exec
UPDATE agent_logins SET polled_at = now() WHERE id = $1;

-- The token was handed out: the login is used up.
-- name: DeleteAgentLogin :exec
DELETE FROM agent_logins WHERE id = $1;

-- name: DeleteExpiredAgentLogins :exec
DELETE FROM agent_logins WHERE expires_at < now() - interval '1 minute';

-- name: ProjectBrief :one
SELECT id, key, name FROM projects WHERE id = $1;

-- Projects of this member that have this repo (owner/name, any case): the
-- connect page preselects the one, if there is exactly one.
-- name: MemberProjectsWithRepo :many
SELECT DISTINCT pr.project_id FROM project_repos pr
JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
JOIN project_members m ON m.project_id = pr.project_id AND m.user_id = sqlc.arg(user_id)
WHERE lower(ir.full_name) = lower(sqlc.arg(full_name)::text);
