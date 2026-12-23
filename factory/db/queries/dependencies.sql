-- Task dependencies (docs/architecture/agent-queue.md). Writes run inside
-- inProject (project lock), so the cycle check and insert can't race.

-- The board's deps: each edge with what it needs to show it without the
-- tasks being loaded (its columns are paged). blocker_done is the queue
-- gate's rule: only a done column unblocks, archived or not.
-- name: ListDependencies :many
SELECT d.task_id, d.blocker_id, (bs.category = 'done')::bool AS blocker_done,
       (b.archived_at IS NOT NULL)::bool AS blocker_archived,
       b.number AS blocker_number, b.title AS blocker_title, t.number AS task_number, t.title AS task_title
FROM task_dependencies d
JOIN tasks b ON b.id = d.blocker_id
JOIN board_statuses bs ON bs.id = b.status_id
JOIN tasks t ON t.id = d.task_id
WHERE d.project_id = $1;

-- name: ListTaskBlockers :many
SELECT blocker_id FROM task_dependencies WHERE task_id = $1 ORDER BY created_at;

-- True when blocker already (transitively) depends on task: adding
-- task → blocker would close a cycle.
-- name: WouldCycle :one
WITH RECURSIVE up AS (
    SELECT d.blocker_id FROM task_dependencies d WHERE d.task_id = sqlc.arg(blocker_id)::uuid
    UNION
    SELECT d.blocker_id FROM task_dependencies d JOIN up ON d.task_id = up.blocker_id
)
SELECT EXISTS (SELECT 1 FROM up WHERE blocker_id = sqlc.arg(task_id)::uuid);

-- name: AddDependency :execrows
INSERT INTO task_dependencies (project_id, task_id, blocker_id, source)
VALUES ($1, $2, $3, $4)
ON CONFLICT (task_id, blocker_id) DO NOTHING;

-- name: RemoveDependency :execrows
DELETE FROM task_dependencies d USING projects p
WHERE d.project_id = p.id AND d.task_id = $1 AND d.blocker_id = $2 AND p.id = $3 AND p.id IN (SELECT project_id FROM project_members WHERE user_id = $4);
