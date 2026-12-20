-- Agent work queue (docs/architecture/agent-queue.md). Facts only; the gate
-- and rank live in internal/queue (one place, table-tested). Callers do the
-- owner check (session) or token check (agents) first.

-- Every open task in an agent_ready column, with what the gate needs.
-- unblocks: open tasks that (transitively) wait on this one.
-- name: QueueFacts :many
WITH RECURSIVE down AS (
    SELECT d.blocker_id AS root, d.task_id FROM task_dependencies d WHERE d.project_id = $1
    UNION
    SELECT down.root, d.task_id FROM down JOIN task_dependencies d ON d.blocker_id = down.task_id
)
SELECT t.id, t.number, t.title, t.priority, t.due_at, t.actionable,
       s.position AS status_position, t.position,
       (SELECT count(*) FROM task_dependencies d
          JOIN tasks b ON b.id = d.blocker_id
          JOIN board_statuses bs ON bs.id = b.status_id
        WHERE d.task_id = t.id AND bs.category <> 'done')::int AS open_blockers,
       COALESCE((SELECT count(*) FROM jsonb_array_elements(r.suggested) e WHERE e->>'state' = 'open'), 0)::int AS open_suggestions,
       (SELECT count(DISTINCT down.task_id) FROM down JOIN tasks x ON x.id = down.task_id
        WHERE down.root = t.id AND x.completed_at IS NULL AND x.archived_at IS NULL)::int AS unblocks
FROM tasks t
JOIN board_statuses s ON s.id = t.status_id
LEFT JOIN LATERAL (SELECT suggested FROM triage_runs WHERE task_id = t.id ORDER BY created_at DESC LIMIT 1) r ON true
WHERE t.project_id = $1 AND s.agent_ready AND t.archived_at IS NULL;
