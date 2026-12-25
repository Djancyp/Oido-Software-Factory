-- Orphaned worktrees (agent-runner.md, Worktree report): kept by osf run
-- after a failure, reported at its start. Token-scoped on the agent side.

-- A report again (each osf run start) refreshes the row, it never adds one.
-- name: UpsertAgentWorktree :exec
INSERT INTO agent_worktrees (token_id, task_id, project_id, path, branch, ahead, dirty, reason)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (token_id, task_id) DO UPDATE SET path = EXCLUDED.path, branch = EXCLUDED.branch,
  ahead = EXCLUDED.ahead, dirty = EXCLUDED.dirty, reason = EXCLUDED.reason, reported_at = now();

-- The daemon removed the worktree, or the same token claimed the task again.
-- name: DeleteAgentWorktree :execrows
DELETE FROM agent_worktrees WHERE token_id = $1 AND task_id = $2;

-- What this token reported, with ticket keys (the daemon drops gone ones).
-- name: ListTokenWorktrees :many
SELECT (p.key || '-' || t.number)::text AS key, w.path, w.branch, w.ahead, w.dirty, w.reason, w.reported_at
FROM agent_worktrees w JOIN tasks t ON t.id = w.task_id JOIN projects p ON p.id = w.project_id
WHERE w.token_id = $1
ORDER BY t.number;

-- The project's orphans, for the board (the Work view).
-- name: ListProjectWorktrees :many
SELECT w.task_id, (p.key || '-' || t.number)::text AS key, w.path, w.branch, w.ahead, w.dirty, w.reason, w.reported_at,
       k.name AS agent, u.name AS user_name
FROM agent_worktrees w
JOIN tasks t ON t.id = w.task_id
JOIN projects p ON p.id = w.project_id
JOIN agent_tokens k ON k.id = w.token_id
JOIN users u ON u.id = k.user_id
WHERE w.project_id = $1
ORDER BY w.reported_at DESC;
