-- Stuck-ticket watchdog (agent-queue.md ADR-Q10). Facts only; which flags
-- they add up to is decided in internal/api/watchdog.go (table-tested).

-- name: ListWatchdogs :many
SELECT id, watchdog FROM projects ORDER BY id;

-- Every open task, with what the flags need. post_merge: in the on_merge
-- column or an active one after it; without one, from the first active column
-- that maps a deploy environment (storefront unreleasedStatusIds). first_active:
-- the column claims move tasks to. feedback_rounds: since the last merge.
-- pr_healthy: it has open PRs and none of them has a failing or running check
-- on its newest push, or changes requested.
-- name: WatchFacts :many
SELECT t.id, (s.category = 'active')::bool AS active,
       COALESCE(s.category = 'active' AND s.position >= COALESCE(
           (SELECT m.position FROM board_statuses m WHERE m.project_id = t.project_id AND m.on_merge),
           (SELECT min(m.position) FROM board_statuses m WHERE m.project_id = t.project_id AND m.category = 'active' AND m.deploy_env IS NOT NULL)
       ), false)::bool AS post_merge,
       COALESCE(s.position = (SELECT min(m.position) FROM board_statuses m WHERE m.project_id = t.project_id AND m.category = 'active'), false)::bool AS first_active,
       COALESCE(e.since, t.created_at)::timestamptz AS column_since,
       COALESCE(c.role::text, '')::text AS claim_role, c.claimed_at, c.lease_until,
       EXISTS (SELECT 1 FROM task_pull_requests o WHERE o.task_id = t.id AND o.state = 'open')::bool AS open_pr,
       EXISTS (SELECT 1 FROM task_pull_requests o WHERE o.task_id = t.id AND o.state <> 'closed')::bool AS has_pr,
       (SELECT count(*) FROM audit_events f WHERE f.task_id = t.id AND f.action = 'pr.feedback'
          AND f.id > COALESCE((SELECT max(g.id) FROM audit_events g WHERE g.task_id = t.id AND g.action = 'pr.merged'), 0))::int AS feedback_rounds,
       (EXISTS (SELECT 1 FROM task_pull_requests o WHERE o.task_id = t.id AND o.state = 'open')
        AND NOT EXISTS (
          SELECT 1 FROM task_pull_requests o WHERE o.task_id = t.id AND o.state = 'open'
            AND (o.review_state = 'changes_requested' OR EXISTS (
              SELECT 1 FROM pr_checks k WHERE k.github_repo_id = o.github_repo_id AND k.pr_number = o.number
                AND (k.conclusion IS NULL OR k.conclusion IN ('failure', 'timed_out', 'action_required', 'startup_failure'))
                AND k.head_sha = (SELECT l.head_sha FROM pr_checks l WHERE l.github_repo_id = o.github_repo_id AND l.pr_number = o.number
                                  ORDER BY l.updated_at DESC LIMIT 1)))))::bool AS pr_healthy
FROM tasks t
JOIN board_statuses s ON s.id = t.status_id
LEFT JOIN task_column_since e ON e.task_id = t.id
LEFT JOIN task_claims c ON c.task_id = t.id
WHERE t.project_id = $1 AND t.archived_at IS NULL AND s.category <> 'done'
ORDER BY t.number;

-- status_id: the board loads that column's later pages when the "Needs
-- attention" filter is on.
-- name: ListTaskFlags :many
SELECT f.task_id, f.kind, f.since, t.status_id FROM task_flags f
JOIN tasks t ON t.id = f.task_id
WHERE f.project_id = $1
ORDER BY f.since, f.kind;

-- 0 rows: flagged already, so not notified again.
-- name: SetTaskFlag :execrows
INSERT INTO task_flags (task_id, project_id, kind, since) VALUES ($1, $2, $3, $4)
ON CONFLICT (task_id, kind) DO NOTHING;

-- name: ClearTaskFlag :execrows
DELETE FROM task_flags WHERE task_id = $1 AND kind = $2;

-- Who hears about a stuck ticket: assignees, watchers and the claim's
-- developer; the project owner when that is nobody.
-- name: FlagRecipients :many
WITH people AS (
    SELECT a.user_id FROM task_assignees a WHERE a.task_id = sqlc.arg(task_id)
    UNION
    SELECT w.user_id FROM task_watchers w WHERE w.task_id = sqlc.arg(task_id)
    UNION
    SELECT k.user_id FROM task_claims c JOIN agent_tokens k ON k.id = c.token_id
    JOIN project_members m ON m.project_id = k.project_id AND m.user_id = k.user_id
    WHERE c.task_id = sqlc.arg(task_id)
)
SELECT p.user_id FROM people p
UNION ALL
SELECT o.owner_id FROM projects o WHERE o.id = sqlc.arg(project_id) AND NOT EXISTS (SELECT 1 FROM people);
