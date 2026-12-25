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

-- In-flight tickets for the Work view (board.md): claimed, or in an active
-- column until merged (as BusyTouches). The developer is the claim holder,
-- else the last coding claim, else an assignee. branch is the last one handed
-- back. repo is that of the newest PR (open first), else of the linked issue.
-- name: ListWork :many
SELECT t.id, t.number, t.title, t.status_id, s.name AS status, t.blast_radius, t.touches,
       COALESCE(u.id::text, '')::text AS user_id, COALESCE(u.name, '')::text AS user_name,
       COALESCE((SELECT e.detail->>'branch' FROM audit_events e
        WHERE e.task_id = t.id AND e.action = 'agent.complete' AND e.detail->>'branch' <> ''
        ORDER BY e.id DESC LIMIT 1), '')::text AS branch,
       (SELECT count(*) FROM audit_events e WHERE e.task_id = t.id AND e.action = 'pr.feedback')::int AS feedback_rounds,
       COALESCE((SELECT ir.full_name FROM task_pull_requests tp
        JOIN project_repos pr ON pr.project_id = tp.project_id AND pr.github_repo_id = tp.github_repo_id
        JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
        WHERE tp.task_id = t.id ORDER BY (tp.state = 'open') DESC, tp.updated_at DESC LIMIT 1),
       (SELECT ir.full_name FROM task_github l
        JOIN project_repos pr ON pr.project_id = l.project_id AND pr.github_repo_id = l.github_repo_id
        JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
        WHERE l.task_id = t.id), '')::text AS repo
FROM tasks t
JOIN board_statuses s ON s.id = t.status_id
LEFT JOIN task_claims c ON c.task_id = t.id
LEFT JOIN agent_tokens k ON k.id = c.token_id
LEFT JOIN users u ON u.id = COALESCE(k.user_id,
    (SELECT e.actor_user FROM audit_events e
     WHERE e.task_id = t.id AND e.action = 'agent.claim' AND e.detail->>'role' = 'code'
     ORDER BY e.id DESC LIMIT 1),
    (SELECT a.user_id FROM task_assignees a WHERE a.task_id = t.id ORDER BY a.user_id LIMIT 1))
WHERE t.project_id = $1
  AND (c.task_id IS NOT NULL
       OR (t.archived_at IS NULL AND s.category = 'active'
           AND (EXISTS (SELECT 1 FROM task_pull_requests o WHERE o.task_id = t.id AND o.state = 'open')
                OR NOT EXISTS (SELECT 1 FROM task_pull_requests o WHERE o.task_id = t.id))))
ORDER BY t.number;

-- Ticket branches (osf-9-...) an agent handed back that have no open PR,
-- newest first. A merged PR settles the branch, and a reported PR the factory
-- never saw has an unknown state: neither is listed.
-- name: ListOrphanBranches :many
SELECT t.id AS task_id, (p.key || '-' || t.number)::text AS key, h.branch::text AS branch, h.created_at AS reported_at,
       COALESCE(k.name, '')::text AS agent, COALESCE(u.name, '')::text AS user_name
FROM tasks t
JOIN projects p ON p.id = t.project_id
JOIN LATERAL (
    SELECT e.detail->>'branch' AS branch, COALESCE(e.detail->>'pr_url', '') AS pr_url, e.actor_id, e.actor_user, e.created_at
    FROM audit_events e
    WHERE e.task_id = t.id AND e.action = 'agent.complete' AND e.detail->>'branch' LIKE lower(p.key) || '-%'
    ORDER BY e.id DESC LIMIT 1
) h ON true
LEFT JOIN agent_tokens k ON k.id = h.actor_id
LEFT JOIN users u ON u.id = h.actor_user
WHERE t.project_id = $1
  AND NOT EXISTS (SELECT 1 FROM task_pull_requests o WHERE o.task_id = t.id AND o.state <> 'closed')
  AND (h.pr_url = '' OR EXISTS (SELECT 1 FROM task_pull_requests o WHERE o.task_id = t.id))
ORDER BY h.created_at DESC
LIMIT 100;
