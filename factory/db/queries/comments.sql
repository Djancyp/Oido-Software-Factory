-- Task comments (docs/architecture/board.md). The author's name is looked up
-- at write time, like the audit trail's (audit.sql).

-- name: AddComment :one
INSERT INTO task_comments (project_id, task_id, author_kind, author_id, author_name, body)
SELECT sqlc.arg(project_id), sqlc.arg(task_id), sqlc.arg(author_kind), sqlc.arg(author_id),
  CASE sqlc.arg(author_kind)::audit_actor
    WHEN 'agent' THEN (SELECT k.name || ' · ' || u.name FROM agent_tokens k JOIN users u ON u.id = k.user_id WHERE k.id = sqlc.arg(author_id))
    ELSE (SELECT u.name FROM users u WHERE u.id = sqlc.arg(author_id)) END,
  sqlc.arg(body)
RETURNING id, author_kind, author_name, body, created_at;

-- The newest `lim` comments of a task, newest first.
-- name: ListTaskComments :many
SELECT id, author_kind, author_name, body, created_at FROM task_comments
WHERE task_id = sqlc.arg(task_id) ORDER BY created_at DESC, id DESC LIMIT sqlc.arg(lim);

-- name: CountRecentComments :one
SELECT count(*) FROM task_comments WHERE author_id = $1 AND created_at > now() - interval '24 hours';
