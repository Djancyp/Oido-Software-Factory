-- Read-only lookups for agent tokens (GET /agent/tasks, agent-queue.md). A
-- token has no user, so these are scoped by the token's project_id alone; the
-- board's own queries are gated on project_members and return nothing here.

-- name: GetTaskByProjectNumber :one
SELECT * FROM tasks WHERE project_id = $1 AND number = $2;

-- name: AgentStatuses :many
SELECT id, name FROM board_statuses WHERE project_id = $1 ORDER BY position;

-- Newest first, keyset on number (before = 0: from the newest). Archived
-- tasks are left out. pattern is an ILIKE pattern the handler has escaped.
-- name: AgentListTasks :many
SELECT t.number, t.title, t.priority, t.updated_at, t.status_id, s.name AS status
FROM tasks t JOIN board_statuses s ON s.id = t.status_id
WHERE t.project_id = sqlc.arg(project_id) AND t.archived_at IS NULL
  AND (sqlc.narg(status_id)::uuid IS NULL OR t.status_id = sqlc.narg(status_id)::uuid)
  AND (sqlc.narg(priority)::task_priority IS NULL OR t.priority = sqlc.narg(priority)::task_priority)
  AND (sqlc.narg(pattern)::text IS NULL OR t.title ILIKE sqlc.narg(pattern)::text OR t.description ILIKE sqlc.narg(pattern)::text)
  AND (sqlc.arg(before)::int = 0 OR t.number < sqlc.arg(before)::int)
ORDER BY t.number DESC
LIMIT sqlc.arg(lim);

-- Blockers of a task with their column, so an agent sees what is still open.
-- name: AgentTaskBlockers :many
SELECT b.number, b.title, s.name AS status, (s.category = 'done')::bool AS done
FROM task_dependencies d
JOIN tasks b ON b.id = d.blocker_id
JOIN board_statuses s ON s.id = b.status_id
WHERE d.task_id = $1 ORDER BY b.number;
