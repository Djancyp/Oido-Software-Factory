-- Audit trail (docs/architecture/audit.md). Names and the task key are
-- copied in at write time, so the record still reads right after a rename,
-- a revoked token or a deleted task. agent: actor_id is the token; user:
-- the user; others: actor_id NULL and actor_name given.
-- name: RecordAudit :exec
INSERT INTO audit_events (project_id, task_id, task_key, actor_kind, actor_id, actor_user, actor_name, action, detail)
SELECT sqlc.arg(project_id), sqlc.narg(task_id),
  (SELECT p.key || '-' || t.number FROM tasks t JOIN projects p ON p.id = t.project_id WHERE t.id = sqlc.narg(task_id)),
  sqlc.arg(actor_kind), sqlc.narg(actor_id),
  CASE sqlc.arg(actor_kind)::audit_actor
    WHEN 'agent' THEN (SELECT k.user_id FROM agent_tokens k WHERE k.id = sqlc.narg(actor_id))
    WHEN 'user' THEN sqlc.narg(actor_id) END,
  COALESCE(CASE sqlc.arg(actor_kind)::audit_actor
    WHEN 'agent' THEN (SELECT k.name || ' · ' || u.name FROM agent_tokens k JOIN users u ON u.id = k.user_id WHERE k.id = sqlc.narg(actor_id))
    WHEN 'user' THEN (SELECT u.name FROM users u WHERE u.id = sqlc.narg(actor_id)) END,
    sqlc.arg(actor_name)::text),
  sqlc.arg(action), sqlc.arg(detail);

-- name: EnsureAuditPartitions :exec
SELECT audit_ensure_partitions();

-- Project activity, newest first: one page of up to `lim` rows with id in
-- (after, before) — after = 0 / before = NULL mean unbounded. Filters are
-- optional. Served by audit_events_project (project_id, id) in each
-- partition (a merge of per-month index scans).
-- ponytail: filters are applied while scanning that index; add
-- (project_id, actor_id, id)-style indexes if filtered views get slow.
-- name: ListActivity :many
SELECT id, task_id, task_key, actor_kind, actor_name, action, detail, created_at FROM audit_events
WHERE project_id = sqlc.arg(project_id)
  AND id > sqlc.arg(after)::bigint
  AND (sqlc.narg(before)::bigint IS NULL OR id < sqlc.narg(before))
  AND (sqlc.narg(task_id)::uuid IS NULL OR task_id = sqlc.narg(task_id))
  AND (sqlc.narg(actor_kind)::audit_actor IS NULL OR actor_kind = sqlc.narg(actor_kind))
  AND (sqlc.narg(actor_user)::uuid IS NULL OR actor_user = sqlc.narg(actor_user))
  AND (sqlc.narg(area)::text IS NULL OR action LIKE sqlc.narg(area) || '.%')
ORDER BY id DESC
LIMIT sqlc.arg(lim);
