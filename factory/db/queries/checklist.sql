-- Checklist items (docs/architecture/board.md, phase 2). Writes run inside
-- inProject (project lock), so positions can't race.

-- name: ListChecklist :many
SELECT * FROM checklist_items WHERE task_id = $1 ORDER BY position;

-- name: ChecklistCounts :many
SELECT task_id, (count(*) FILTER (WHERE done))::int AS done, count(*)::int AS total
FROM checklist_items WHERE project_id = $1 GROUP BY task_id;

-- name: CountChecklist :one
SELECT count(*) FROM checklist_items WHERE task_id = $1;

-- name: ChecklistItemPosition :one
SELECT position FROM checklist_items WHERE id = $1 AND task_id = $2 AND project_id = $3;

-- name: LastChecklistPosition :one
SELECT COALESCE(max(position), '')::text FROM checklist_items WHERE task_id = $1;

-- First position after "after" in a task, skipping the item being moved
-- (NULL when adding); empty = end of the list.
-- name: NextChecklistPosition :one
SELECT COALESCE(min(position), '')::text FROM checklist_items
WHERE task_id = sqlc.arg(task_id) AND position > sqlc.arg(after)::text AND id IS DISTINCT FROM sqlc.narg(moving_id)::uuid;

-- name: CreateChecklistItem :one
INSERT INTO checklist_items (project_id, task_id, text, position) VALUES ($1, $2, $3, $4) RETURNING *;

-- NULL arg = keep current value.
-- name: UpdateChecklistItem :one
UPDATE checklist_items SET text = COALESCE(sqlc.narg(text), text), done = COALESCE(sqlc.narg(done), done), updated_at = now()
WHERE id = sqlc.arg(id) AND task_id = sqlc.arg(task_id) AND project_id = sqlc.arg(project_id)
RETURNING *;

-- name: MoveChecklistItem :one
UPDATE checklist_items SET position = sqlc.arg(position), updated_at = now()
WHERE id = sqlc.arg(id) AND task_id = sqlc.arg(task_id) AND project_id = sqlc.arg(project_id)
RETURNING *;

-- name: DeleteChecklistItem :execrows
DELETE FROM checklist_items WHERE id = $1 AND task_id = $2 AND project_id = $3;
