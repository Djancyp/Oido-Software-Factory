-- name: CreateNotification :one
INSERT INTO notifications (recipient_id, project_id, task_id, kind, payload)
VALUES (sqlc.arg(recipient_id), sqlc.arg(project_id), sqlc.narg(task_id), sqlc.arg(kind), sqlc.arg(payload))
RETURNING id, recipient_id, project_id, task_id, kind, payload, read_at, created_at;

-- name: ListNotifications :many
SELECT n.id, n.recipient_id, n.project_id, n.task_id, n.kind, n.payload, n.read_at, n.created_at
FROM notifications n
WHERE n.recipient_id = sqlc.arg(recipient_id)
  AND EXISTS (
      SELECT 1 FROM project_members pm
      WHERE pm.project_id = n.project_id AND pm.user_id = n.recipient_id
  )
  AND (sqlc.narg(project_id)::uuid IS NULL OR n.project_id = sqlc.narg(project_id))
  AND (sqlc.narg(task_id)::uuid IS NULL OR n.task_id = sqlc.narg(task_id))
  AND (NOT sqlc.arg(unread_only)::bool OR n.read_at IS NULL)
  AND (sqlc.narg(before_id)::bigint IS NULL OR n.id < sqlc.narg(before_id))
ORDER BY n.id DESC
LIMIT sqlc.arg(lim);

-- name: CountUnreadNotifications :one
SELECT count(*)::bigint AS count
FROM notifications n
WHERE n.recipient_id = sqlc.arg(recipient_id)
  AND n.read_at IS NULL
  AND EXISTS (
      SELECT 1 FROM project_members pm
      WHERE pm.project_id = n.project_id AND pm.user_id = n.recipient_id
  )
  AND (sqlc.narg(project_id)::uuid IS NULL OR n.project_id = sqlc.narg(project_id))
  AND (sqlc.narg(task_id)::uuid IS NULL OR n.task_id = sqlc.narg(task_id));

-- name: MarkNotificationRead :one
UPDATE notifications n
SET read_at = COALESCE(n.read_at, now())
WHERE n.id = sqlc.arg(id)
  AND n.recipient_id = sqlc.arg(recipient_id)
  AND EXISTS (
      SELECT 1 FROM project_members pm
      WHERE pm.project_id = n.project_id AND pm.user_id = n.recipient_id
  )
  AND (sqlc.narg(project_id)::uuid IS NULL OR n.project_id = sqlc.narg(project_id))
  AND (sqlc.narg(task_id)::uuid IS NULL OR n.task_id = sqlc.narg(task_id))
RETURNING n.id;

-- name: MarkNotificationsRead :execrows
UPDATE notifications n
SET read_at = COALESCE(n.read_at, now())
WHERE n.recipient_id = sqlc.arg(recipient_id)
  AND n.read_at IS NULL
  AND EXISTS (
      SELECT 1 FROM project_members pm
      WHERE pm.project_id = n.project_id AND pm.user_id = n.recipient_id
  )
  AND (sqlc.narg(project_id)::uuid IS NULL OR n.project_id = sqlc.narg(project_id))
  AND (sqlc.narg(task_id)::uuid IS NULL OR n.task_id = sqlc.narg(task_id));
