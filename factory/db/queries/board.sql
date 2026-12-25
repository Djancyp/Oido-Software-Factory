-- Board (docs/architecture/board.md). Writes run in a tx that first calls
-- LockProject (owner check + serialises moves, ADR-B02); later statements are
-- then scoped by project_id alone. Reads join projects for owner_id.

-- name: LockProject :one
SELECT id, key FROM projects WHERE id = $1 AND id IN (SELECT project_id FROM project_members WHERE user_id = $2) FOR UPDATE;

-- Owner check + next task number in one statement; also locks the row.
-- name: NextTaskNumber :one
UPDATE projects SET next_task_number = next_task_number + 1
WHERE id = $1 AND id IN (SELECT project_id FROM project_members WHERE user_id = $2)
RETURNING next_task_number - 1 AS number;

-- ---------- statuses ----------

-- name: ListStatuses :many
SELECT s.* FROM board_statuses s
JOIN projects p ON p.id = s.project_id
WHERE s.project_id = $1 AND p.id IN (SELECT project_id FROM project_members WHERE user_id = $2)
ORDER BY s.position;

-- name: GetStatus :one
SELECT * FROM board_statuses WHERE id = $1 AND project_id = $2;

-- name: LastStatusPosition :one
SELECT COALESCE(max(position), '')::text FROM board_statuses WHERE project_id = $1;

-- name: CreateStatus :one
INSERT INTO board_statuses (project_id, name, color, category, wip_limit, position, wip_enforce)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: UpdateStatus :one
UPDATE board_statuses SET name = $3, color = $4, category = $5, wip_limit = $6, agent_role = $7, on_merge = $8, deploy_env = $9, qa = $10, wip_enforce = $11
WHERE id = $1 AND project_id = $2
RETURNING *;

-- At most one on_merge column per project (partial unique index): setting
-- the flag on one column first clears it on the others.
-- name: ClearOnMerge :exec
UPDATE board_statuses SET on_merge = false WHERE project_id = $1 AND id <> $2 AND on_merge;

-- At most one qa column per project (OSF-129), like on_merge.
-- name: ClearQA :exec
UPDATE board_statuses SET qa = false WHERE project_id = $1 AND id <> $2 AND qa;

-- At most one column per deploy environment (OSF-128): mapping an
-- environment to one column first unmaps it from the others.
-- name: ClearDeployEnv :exec
UPDATE board_statuses SET deploy_env = NULL
WHERE project_id = $1 AND id <> $2 AND lower(deploy_env) = lower(sqlc.arg(env)::text);

-- name: MoveStatus :one
UPDATE board_statuses SET position = $3 WHERE id = $1 AND project_id = $2 RETURNING *;

-- name: CountStatuses :one
SELECT count(*) FROM board_statuses WHERE project_id = $1;

-- FK RESTRICT raises 23503 if tasks (incl. archived) still use it.
-- name: DeleteStatus :execrows
DELETE FROM board_statuses WHERE id = $1 AND project_id = $2;

-- ---------- tasks ----------

-- Board payload: no description (loaded with the detail sheet, ADR-B06).
-- ListBoardTasks and ListStatusTaskPage share this projection; keep them in
-- step. The page rows are picked first (keyset on status + position), then
-- tags, assignees and subtask totals are looked up per row, so neither the
-- order nor the LIMIT depends on those joins.

-- Bootstrap: the first per_status tasks of every status (the handler asks for
-- one more than it returns, to tell has_more), ordered by status, position.
-- name: ListBoardTasks :many
SELECT t.id, t.number, t.status_id, t.position, t.title, t.priority, t.actionable,
       t.blast_radius, (t.approval_required AND t.approved_at IS NULL)::bool AS awaiting_approval,
       t.start_at, t.due_at, t.estimate_min, t.archived_at, t.completed_at,
       t.created_at, t.updated_at, t.parent_id,
       st.total::int AS subtask_total, st.done::int AS subtask_done,
       COALESCE((SELECT array_agg(tt.tag_id ORDER BY tt.tag_id) FROM task_tags tt WHERE tt.task_id = t.id), '{}')::uuid[] AS tag_ids,
       COALESCE((SELECT array_agg(ta.user_id ORDER BY ta.user_id) FROM task_assignees ta WHERE ta.task_id = t.id), '{}')::uuid[] AS assignee_ids
FROM board_statuses s
JOIN projects p ON p.id = s.project_id
CROSS JOIN LATERAL (
    SELECT x.* FROM tasks x
    WHERE x.project_id = sqlc.arg(project_id) AND x.status_id = s.id
      AND (sqlc.arg(include_archived)::bool OR x.archived_at IS NULL)
    ORDER BY x.position
    LIMIT sqlc.arg(per_status)
) t
CROSS JOIN LATERAL (
    SELECT count(*) AS total, count(c.completed_at) AS done FROM tasks c
    WHERE c.project_id = t.project_id AND c.parent_id = t.id AND c.archived_at IS NULL
) st
WHERE s.project_id = sqlc.arg(project_id)
  AND p.id IN (SELECT pm.project_id FROM project_members pm WHERE pm.user_id = sqlc.arg(user_id))
ORDER BY t.status_id, t.position;

-- One column page after a cursor position ('' = from the top), max_tasks rows
-- (the handler asks for one more than it returns, to tell has_more).
-- name: ListStatusTaskPage :many
SELECT t.id, t.number, t.status_id, t.position, t.title, t.priority, t.actionable,
       t.blast_radius, (t.approval_required AND t.approved_at IS NULL)::bool AS awaiting_approval,
       t.start_at, t.due_at, t.estimate_min, t.archived_at, t.completed_at,
       t.created_at, t.updated_at, t.parent_id,
       st.total::int AS subtask_total, st.done::int AS subtask_done,
       COALESCE((SELECT array_agg(tt.tag_id ORDER BY tt.tag_id) FROM task_tags tt WHERE tt.task_id = t.id), '{}')::uuid[] AS tag_ids,
       COALESCE((SELECT array_agg(ta.user_id ORDER BY ta.user_id) FROM task_assignees ta WHERE ta.task_id = t.id), '{}')::uuid[] AS assignee_ids
FROM (
    SELECT x.* FROM tasks x
    WHERE x.project_id = sqlc.arg(project_id) AND x.status_id = sqlc.arg(status_id)
      AND x.position > sqlc.arg(after)::text
      AND (sqlc.arg(include_archived)::bool OR x.archived_at IS NULL)
      AND x.project_id IN (SELECT pm.project_id FROM project_members pm WHERE pm.user_id = sqlc.arg(user_id))
    ORDER BY x.position
    LIMIT sqlc.arg(max_tasks)
) t
CROSS JOIN LATERAL (
    SELECT count(*) AS total, count(c.completed_at) AS done FROM tasks c
    WHERE c.project_id = t.project_id AND c.parent_id = t.id AND c.archived_at IS NULL
) st
ORDER BY t.position;

-- Tasks per status for the board's task_counts; the caller has checked membership.
-- live leaves archived tasks out: it is what counts against a WIP limit.
-- name: CountBoardTasks :many
SELECT status_id, count(*)::int AS total, (count(*) FILTER (WHERE archived_at IS NULL))::int AS live FROM tasks
WHERE project_id = sqlc.arg(project_id) AND (sqlc.arg(include_archived)::bool OR archived_at IS NULL)
GROUP BY status_id;

-- Tasks that count against a column's WIP limit; read under the project lock.
-- name: CountStatusTasks :one
SELECT count(*) FROM tasks WHERE status_id = $1 AND archived_at IS NULL;

-- name: GetTaskByNumber :one
SELECT t.* FROM tasks t
JOIN projects p ON p.id = t.project_id
WHERE t.project_id = $1 AND p.id IN (SELECT project_id FROM project_members WHERE user_id = $2) AND t.number = $3;

-- name: GetTask :one
SELECT * FROM tasks WHERE id = $1 AND project_id = $2;

-- name: ListTaskTagIDs :many
SELECT tag_id FROM task_tags WHERE task_id = $1 ORDER BY tag_id;

-- Position of a neighbour, only if it sits in the given status of this project.
-- name: TaskPosition :one
SELECT position FROM tasks WHERE id = $1 AND project_id = $2 AND status_id = $3;

-- name: StatusPosition :one
SELECT position FROM board_statuses WHERE id = $1 AND project_id = $2;

-- First position after $2 in a status, skipping the task being moved;
-- '' = none (end of column). Archived tasks count: they keep their slot.
-- name: NextTaskPosition :one
SELECT COALESCE(min(position), '')::text FROM tasks
WHERE status_id = sqlc.arg(status_id) AND position > sqlc.arg(after)::text AND id <> sqlc.arg(moving_id);

-- name: NextStatusPosition :one
SELECT COALESCE(min(position), '')::text FROM board_statuses
WHERE project_id = sqlc.arg(project_id) AND position > sqlc.arg(after)::text AND id <> sqlc.arg(moving_id);

-- A status changed category: its tasks' completed_at follows (as MoveTask).
-- name: SyncCompleted :exec
UPDATE tasks SET completed_at = CASE WHEN sqlc.arg(category)::status_category = 'done'
                                     THEN COALESCE(completed_at, now()) END
WHERE status_id = sqlc.arg(status_id);

-- name: LastTaskPosition :one
SELECT COALESCE(max(position), '')::text FROM tasks WHERE status_id = $1;

-- Top of a column, archived included ('' = empty); new tasks go before it.
-- name: FirstTaskPosition :one
SELECT COALESCE(min(position), '')::text FROM tasks WHERE status_id = $1;

-- Fresh short keys for one column (migration 000033); the caller holds the
-- project lock. newest_first = false keeps the current order (rebalance).
-- name: RewriteTaskPositions :exec
SELECT rewrite_task_positions(sqlc.arg(status_id)::uuid, sqlc.arg(newest_first)::bool);

-- name: CreateTask :one
INSERT INTO tasks (project_id, number, status_id, position, title, description,
                   priority, start_at, due_at, estimate_min, parent_id, completed_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11,
        CASE WHEN (SELECT category FROM board_statuses WHERE id = $3) = 'done' THEN now() END)
RETURNING *;

-- Full-row write; the handler merges a PATCH onto GetTask first.
-- name: UpdateTask :one
UPDATE tasks SET title = $3, description = $4, priority = $5, start_at = $6,
                 due_at = $7, estimate_min = $8, archived_at = $9, actionable = $10,
                 parent_id = $11, updated_at = now()
WHERE id = $1 AND project_id = $2
RETURNING *;

-- Children for the task sheet; archived subtasks are hidden like on the board.
-- name: ListSubtasks :many
SELECT id, number, title, status_id, completed_at
FROM tasks
WHERE project_id = $1 AND parent_id = $2 AND archived_at IS NULL
ORDER BY number;

-- Used before reparenting: any child (archived included) blocks becoming a subtask,
-- matching the tasks_one_level trigger.
-- name: TaskHasChildren :one
SELECT EXISTS (
    SELECT 1 FROM tasks WHERE project_id = $1 AND parent_id = $2
);

-- completed_at follows the target status' category: set on entering 'done'
-- (kept if already done), cleared on leaving it.
-- name: MoveTask :one
UPDATE tasks t SET status_id = s.id, position = sqlc.arg(position), updated_at = now(),
    completed_at = CASE WHEN s.category = 'done' THEN COALESCE(t.completed_at, now()) END
FROM board_statuses s
WHERE t.id = sqlc.arg(id) AND t.project_id = sqlc.arg(project_id)
  AND s.id = sqlc.arg(status_id) AND s.project_id = t.project_id
RETURNING t.*;

-- Any member approves a refined task the policy held back.
-- name: ApproveTask :one
UPDATE tasks SET approved_at = now(), approved_by = sqlc.arg(user_id), updated_at = now()
WHERE id = sqlc.arg(id) AND project_id = sqlc.arg(project_id) AND approval_required AND approved_at IS NULL
RETURNING *;

-- name: DeleteTask :execrows
DELETE FROM tasks t USING projects p
WHERE t.project_id = p.id AND t.id = $1 AND p.id = $2 AND p.id IN (SELECT project_id FROM project_members WHERE user_id = $3);

-- ---------- tags ----------

-- name: ListTags :many
SELECT g.* FROM tags g
JOIN projects p ON p.id = g.project_id
WHERE g.project_id = $1 AND p.id IN (SELECT project_id FROM project_members WHERE user_id = $2)
ORDER BY g.name;

-- name: CreateTag :one
INSERT INTO tags (project_id, name, color)
SELECT p.id, sqlc.arg(name), sqlc.arg(color) FROM projects p
WHERE p.id = sqlc.arg(project_id) AND p.id IN (SELECT project_id FROM project_members WHERE user_id = sqlc.arg(user_id))
RETURNING *;

-- NULL arg = keep current value.
-- name: UpdateTag :one
UPDATE tags g SET name = COALESCE(sqlc.narg(name), g.name), color = COALESCE(sqlc.narg(color), g.color)
FROM projects p
WHERE g.project_id = p.id AND g.id = sqlc.arg(id) AND p.id = sqlc.arg(project_id) AND p.id IN (SELECT project_id FROM project_members WHERE user_id = sqlc.arg(user_id))
RETURNING g.*;

-- name: DeleteTag :execrows
DELETE FROM tags g USING projects p
WHERE g.project_id = p.id AND g.id = $1 AND p.id = $2 AND p.id IN (SELECT project_id FROM project_members WHERE user_id = $3);

-- Composite FKs reject a task or tag of another project (23503 → 404).
-- name: AttachTag :execrows
INSERT INTO task_tags (project_id, task_id, tag_id)
SELECT p.id, sqlc.arg(task_id), sqlc.arg(tag_id) FROM projects p
WHERE p.id = sqlc.arg(project_id) AND p.id IN (SELECT project_id FROM project_members WHERE user_id = sqlc.arg(user_id))
ON CONFLICT (task_id, tag_id) DO UPDATE SET tag_id = EXCLUDED.tag_id; -- idempotent: 1 row either way

-- Bulk attach. The caller holds the project lock and has checked the tasks;
-- the composite FK rejects a tag of another project (23503). Idempotent.
-- name: AttachTagToTasks :exec
INSERT INTO task_tags (project_id, task_id, tag_id)
SELECT sqlc.arg(project_id), unnest(sqlc.arg(task_ids)::uuid[]), sqlc.arg(tag_id)
ON CONFLICT (task_id, tag_id) DO NOTHING;

-- name: DetachTag :execrows
DELETE FROM task_tags tt USING projects p
WHERE tt.project_id = p.id AND tt.task_id = $1 AND tt.tag_id = $2 AND p.id = $3 AND p.id IN (SELECT project_id FROM project_members WHERE user_id = $4);

-- ---------- assignees & watchers (board.md phase 3) ----------
-- The caller holds the project lock and has checked the task; the composite
-- FK to project_members rejects a non-member (23503 → 422). Idempotent.

-- name: AddAssignee :execrows
INSERT INTO task_assignees (project_id, task_id, user_id) VALUES ($1, $2, $3)
ON CONFLICT (task_id, user_id) DO NOTHING;

-- name: RemoveAssignee :exec
DELETE FROM task_assignees WHERE project_id = $1 AND task_id = $2 AND user_id = $3;

-- name: AddWatcher :exec
INSERT INTO task_watchers (project_id, task_id, user_id) VALUES ($1, $2, $3)
ON CONFLICT (task_id, user_id) DO NOTHING;

-- name: RemoveWatcher :exec
DELETE FROM task_watchers WHERE project_id = $1 AND task_id = $2 AND user_id = $3;

-- name: ListTaskAssigneeIDs :many
SELECT user_id FROM task_assignees WHERE task_id = $1 ORDER BY user_id;

-- name: ListTaskWatcherIDs :many
SELECT user_id FROM task_watchers WHERE task_id = $1 ORDER BY user_id;

-- name: GetAgentTokenOwner :one
SELECT user_id FROM agent_tokens WHERE id = sqlc.arg(id) AND project_id = sqlc.arg(project_id);
