-- GitHub issue sync (docs/architecture/github-issues.md). Worker queries run
-- without a user: callers lock the project row first (LockProjectByID), the
-- same lock the board API takes, so both sides serialise per project.

-- name: LockProjectByID :one
SELECT id FROM projects WHERE id = $1 FOR UPDATE;

-- Marks the tx's writes as mirrored from GitHub: the outbox trigger skips them.
-- name: MarkSyncWrites :exec
SELECT set_config('factory.github_sync', 'on', true);

-- The one project syncing this repo (ADR-I04), if any.
-- name: SyncedRepo :one
SELECT pr.project_id, pr.installation_id, pr.github_repo_id, pr.issues_synced_at, ir.full_name
FROM project_repos pr
JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
WHERE pr.github_repo_id = $1 AND pr.issues_sync;

-- name: ReposDueForReconcile :many
SELECT pr.project_id, pr.installation_id, pr.github_repo_id, pr.issues_synced_at, ir.full_name
FROM project_repos pr
JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
WHERE pr.issues_sync AND (pr.issues_synced_at IS NULL OR pr.issues_synced_at < now() - interval '6 hours');

-- name: MarkReconciled :exec
UPDATE project_repos SET issues_synced_at = $3, issues_sync_error = NULL
WHERE project_id = $1 AND github_repo_id = $2 AND issues_sync;

-- name: MarkSyncError :exec
UPDATE project_repos SET issues_sync_error = $3 WHERE project_id = $1 AND github_repo_id = $2;

-- Full reconcile soon (label renamed/deleted on GitHub, or "Resync").
-- name: RequestReconcile :exec
UPDATE project_repos SET issues_synced_at = NULL WHERE github_repo_id = $1 AND issues_sync;

-- ---- links

-- name: GetLinkByIssue :one
SELECT * FROM task_github WHERE github_repo_id = $1 AND issue_number = $2;

-- name: GetLinkByTask :one
SELECT * FROM task_github WHERE task_id = $1;

-- name: UpsertLink :exec
INSERT INTO task_github (task_id, project_id, github_repo_id, issue_number, issue_node_id, snapshot, remote_updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (task_id) DO UPDATE
SET issue_number = EXCLUDED.issue_number, issue_node_id = EXCLUDED.issue_node_id,
    snapshot = EXCLUDED.snapshot, remote_updated_at = EXCLUDED.remote_updated_at, push_error = NULL;

-- name: DeleteLink :exec
DELETE FROM task_github WHERE task_id = $1;

-- name: DeleteRepoLinks :exec
DELETE FROM task_github WHERE project_id = $1 AND github_repo_id = $2;

-- For API responses: repo name, number, push error per linked task.
-- name: ListTaskLinks :many
SELECT l.task_id, l.issue_number, l.push_error, ir.full_name
FROM task_github l
JOIN project_repos pr ON pr.project_id = l.project_id AND pr.github_repo_id = l.github_repo_id
JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
WHERE l.project_id = $1;

-- name: GetTaskLinkInfo :one
SELECT l.task_id, l.issue_number, l.push_error, ir.full_name
FROM task_github l
JOIN project_repos pr ON pr.project_id = l.project_id AND pr.github_repo_id = l.github_repo_id
JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
WHERE l.task_id = $1;

-- ---- task state as sync sees it

-- name: TaskSyncState :one
SELECT t.id, t.project_id, t.title, t.description, t.status_id, s.category
FROM tasks t JOIN board_statuses s ON s.id = t.status_id
WHERE t.id = $1;

-- name: TaskTags :many
SELECT g.name, g.color FROM task_tags tt JOIN tags g ON g.id = tt.tag_id
WHERE tt.task_id = $1 ORDER BY g.name;

-- First 'done' status, or the first open one (todo before active), by position.
-- name: FirstStatusFor :one
SELECT id FROM board_statuses
WHERE project_id = sqlc.arg(project_id)
  AND (category = 'done') = sqlc.arg(closed)::bool
ORDER BY category = 'todo' DESC, position
LIMIT 1;

-- name: SetTaskText :exec
UPDATE tasks SET title = $2, description = $3, updated_at = now() WHERE id = $1;

-- name: NextTaskNumberByID :one
UPDATE projects SET next_task_number = next_task_number + 1 WHERE id = $1
RETURNING next_task_number - 1 AS number;

-- name: DeleteTaskByID :exec
DELETE FROM tasks WHERE id = $1;

-- Tag by name, created with the label's colour if missing.
-- name: EnsureTag :exec
INSERT INTO tags (project_id, name, color) VALUES ($1, $2, $3)
ON CONFLICT (project_id, name) DO NOTHING;

-- Task's tags become exactly these names (tags must exist).
-- name: ReplaceTaskTags :exec
WITH gone AS (
    DELETE FROM task_tags tt USING tags g
    WHERE tt.task_id = sqlc.arg(task_id) AND g.id = tt.tag_id AND NOT (g.name = ANY(sqlc.arg(names)::text[]))
)
INSERT INTO task_tags (project_id, task_id, tag_id)
SELECT g.project_id, sqlc.arg(task_id), g.id FROM tags g
WHERE g.project_id = sqlc.arg(project_id) AND g.name = ANY(sqlc.arg(names)::text[])
ON CONFLICT DO NOTHING;

-- ---- outbox

-- Leases one due push for 2 min (SKIP LOCKED: several workers are safe).
-- A board edit meanwhile resets next_attempt, so nothing is lost.
-- name: LeasePush :one
UPDATE github_outbox SET next_attempt = now() + interval '2 minutes', attempts = attempts + 1
WHERE task_id = (
    SELECT task_id FROM github_outbox WHERE next_attempt <= now()
    ORDER BY next_attempt LIMIT 1 FOR UPDATE SKIP LOCKED
)
RETURNING task_id, attempts;

-- name: EnqueuePush :exec
SELECT github_enqueue($1);

-- name: DeletePush :exec
DELETE FROM github_outbox WHERE task_id = $1;

-- name: PushFailed :exec
WITH o AS (
    UPDATE github_outbox SET next_attempt = now() + make_interval(secs => sqlc.arg(retry_secs)::float8)
    WHERE github_outbox.task_id = sqlc.arg(task_id)
)
UPDATE task_github SET push_error = sqlc.arg(error)::text WHERE task_github.task_id = sqlc.arg(task_id);

-- ---- API (owner-scoped)

-- name: SetIssuesSync :one
UPDATE project_repos pr
SET issues_sync = sqlc.arg(enabled)::bool, issues_synced_at = NULL, issues_sync_error = NULL
FROM projects p
WHERE pr.project_id = p.id AND p.id = sqlc.arg(project_id) AND p.owner_id = sqlc.arg(owner_id)
  AND pr.github_repo_id = sqlc.arg(repo_id)
RETURNING pr.installation_id;

-- name: RequestReconcileOwned :execrows
UPDATE project_repos pr SET issues_synced_at = NULL
FROM projects p
WHERE pr.project_id = p.id AND p.id = $1 AND p.id IN (SELECT project_id FROM project_members WHERE user_id = $2) AND pr.github_repo_id = $3 AND pr.issues_sync;

-- name: TaskLinked :one
SELECT EXISTS (SELECT 1 FROM task_github WHERE task_id = $1);

-- Tombstone for a linked task about to be deleted; no-op when unlinked.
-- name: IgnoreTaskIssue :execrows
INSERT INTO github_ignored_issues (project_id, github_repo_id, issue_number)
SELECT l.project_id, l.github_repo_id, l.issue_number FROM task_github l WHERE l.task_id = $1 AND l.project_id = $2
ON CONFLICT DO NOTHING;

-- name: IssueIgnored :one
SELECT EXISTS (SELECT 1 FROM github_ignored_issues WHERE github_repo_id = $1 AND issue_number = $2);

-- name: UnignoreIssue :exec
DELETE FROM github_ignored_issues WHERE github_repo_id = $1 AND issue_number = $2;
