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

-- Same filters, oldest first (?order=asc): sqlc can't take the direction as a
-- parameter, and a CASE in ORDER BY would lose the (project_id, id) index scan.
-- name: ListActivityAsc :many
SELECT id, task_id, task_key, actor_kind, actor_name, action, detail, created_at FROM audit_events
WHERE project_id = sqlc.arg(project_id)
  AND id > sqlc.arg(after)::bigint
  AND (sqlc.narg(before)::bigint IS NULL OR id < sqlc.narg(before))
  AND (sqlc.narg(task_id)::uuid IS NULL OR task_id = sqlc.narg(task_id))
  AND (sqlc.narg(actor_kind)::audit_actor IS NULL OR actor_kind = sqlc.narg(actor_kind))
  AND (sqlc.narg(actor_user)::uuid IS NULL OR actor_user = sqlc.narg(actor_user))
  AND (sqlc.narg(area)::text IS NULL OR action LIKE sqlc.narg(area) || '.%')
ORDER BY id ASC
LIMIT sqlc.arg(lim);

-- ---------- flow metrics (audit.md step 5), all bounded to the window ----------
-- Time-bounded on created_at, so only the window's monthly partitions are read.

-- Tasks finished per UTC day (completed_at: entering a done column).
-- name: FlowThroughput :many
SELECT (completed_at AT TIME ZONE 'UTC')::date AS day, count(*)::int AS done
FROM tasks WHERE project_id = $1 AND completed_at >= sqlc.arg(since)::timestamptz
GROUP BY 1 ORDER BY 1;

-- Agent work durations: each claim paired with the event that ended it
-- (complete, release or expire), per role. Seconds.
-- name: FlowClaims :many
WITH ev AS (
  SELECT task_id, action, detail->>'role' AS role, created_at,
         lead(action) OVER w AS next_action, lead(created_at) OVER w AS next_at
  FROM audit_events
  WHERE project_id = $1 AND created_at >= sqlc.arg(since)::timestamptz
    AND action IN ('agent.claim', 'agent.complete', 'agent.release', 'agent.expire')
  WINDOW w AS (PARTITION BY task_id ORDER BY id)
)
SELECT COALESCE(role, 'code')::text AS role, next_action::text AS outcome,
       extract(epoch FROM next_at - created_at)::float8 AS secs
FROM ev WHERE action = 'agent.claim' AND next_action IS NOT NULL;

-- Review wait: a coding agent's hand-back to the PR's merge, per task.
-- name: FlowReviewWaits :many
SELECT extract(epoch FROM m.created_at - c.created_at)::float8 AS secs
FROM audit_events m
JOIN LATERAL (SELECT created_at FROM audit_events c
  WHERE c.task_id = m.task_id AND c.action = 'agent.complete' AND coalesce(c.detail->>'role', 'code') = 'code'
    AND c.created_at <= m.created_at ORDER BY c.id DESC LIMIT 1) c ON true
WHERE m.project_id = $1 AND m.action = 'pr.merged' AND m.created_at >= sqlc.arg(since)::timestamptz;

-- CI/review feedback rounds per task that got any, in the window.
-- name: FlowFeedback :many
SELECT task_id, count(*)::int AS rounds FROM audit_events
WHERE project_id = $1 AND action = 'pr.feedback' AND created_at >= sqlc.arg(since)::timestamptz
GROUP BY task_id;

-- Coding hand-backs with the files they changed, against the refiner's
-- prediction on the task (still there unless it was re-refined or deleted).
-- name: FlowPredictions :many
SELECT COALESCE(ARRAY(SELECT jsonb_array_elements_text(e.detail->'touched')), '{}')::text[] AS touched,
       t.touches AS predicted
FROM audit_events e JOIN tasks t ON t.id = e.task_id
WHERE e.project_id = $1 AND e.action = 'agent.complete' AND coalesce(e.detail->>'role', 'code') = 'code'
  AND e.created_at >= sqlc.arg(since)::timestamptz
  AND jsonb_array_length(COALESCE(e.detail->'touched', '[]')) > 0 AND cardinality(t.touches) > 0;

-- What osf run's agent runs used, per UTC day: the usage entries of the
-- window's hand-backs (agent-runner.md, Usage). cost_entries: how many
-- carried a $ amount (0: show no $, never $0). tokens: all four counts.
-- name: FlowUsage :many
SELECT (e.created_at AT TIME ZONE 'UTC')::date AS day,
       COALESCE(sum((u->>'cost_usd')::numeric) FILTER (WHERE u->>'kind' = 'cost'), 0)::float8 AS cost_usd,
       count(*) FILTER (WHERE u->>'kind' = 'cost')::int AS cost_entries,
       COALESCE(sum(COALESCE((u->>'input_tokens')::bigint, 0) + COALESCE((u->>'output_tokens')::bigint, 0)
         + COALESCE((u->>'cache_read_tokens')::bigint, 0) + COALESCE((u->>'cache_write_tokens')::bigint, 0)), 0)::bigint AS tokens,
       count(*) FILTER (WHERE u->>'kind' = 'not_metered')::int AS not_metered
FROM audit_events e
CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(e.detail->'usage') = 'array' THEN e.detail->'usage' ELSE '[]' END) u
WHERE e.project_id = $1 AND e.action IN ('agent.complete', 'agent.release') AND e.created_at >= sqlc.arg(since)::timestamptz
GROUP BY 1 ORDER BY 1;

-- Flow metrics (GET /projects/{id}/metrics): the pipeline events of every task
-- that has one in the window, oldest first per task. Earlier events of those
-- tasks come along: a stage that ended in the window may have started before
-- it. released: a production deployment, or a move into a done column.
-- name: MetricsEvents :many
SELECT e.task_id, e.actor_id, e.action,
       COALESCE(e.detail->>'role', 'code')::text AS role,
       COALESCE(e.detail->>'reason', '')::text AS reason,
       COALESCE((e.action = 'deploy.shipped' AND lower(e.detail->>'environment') IN ('production', 'prod'))
         OR (e.action IN ('deploy.shipped', 'task.move') AND EXISTS (SELECT 1 FROM board_statuses s
           WHERE s.project_id = e.project_id AND s.category = 'done' AND s.name = e.detail->>'to')), false)::bool AS released,
       COALESCE(e.detail->'run', 'null')::jsonb AS run,
       e.created_at
FROM audit_events e
WHERE e.project_id = $1
  AND e.action IN ('agent.claim', 'agent.complete', 'agent.release', 'agent.expire', 'pr.feedback', 'pr.merged', 'deploy.shipped', 'task.move')
  AND e.task_id IN (SELECT w.task_id FROM audit_events w
    WHERE w.project_id = $1 AND w.created_at >= sqlc.arg(since)::timestamptz
      AND w.action IN ('agent.claim', 'agent.complete', 'agent.release', 'agent.expire', 'pr.feedback', 'pr.merged', 'deploy.shipped', 'task.move'))
ORDER BY e.task_id, e.id;

-- Names for the per-token metrics, revoked tokens included.
-- name: MetricsTokens :many
SELECT id, name FROM agent_tokens WHERE project_id = $1 ORDER BY name, id;

-- name: DropOldAuditPartitions :many
SELECT audit_drop_partitions(sqlc.arg(keep_months)::int)::text AS dropped;
