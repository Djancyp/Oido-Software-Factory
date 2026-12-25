-- Reads are scoped by membership, settings by owner_id: a project you're not
-- in is "not found"; one you're in but don't own answers 404 on owner writes.

-- name: ListProjects :many
SELECT * FROM projects WHERE id IN (SELECT project_id FROM project_members WHERE user_id = $1) ORDER BY created_at DESC;

-- Dashboard overview: one row per accessible project; archived tasks excluded,
-- open = category <> done, in progress = category active, repos = allocations.
-- name: ListProjectStats :many
-- Open = not archived, not in a done column. blocked: the queue gate's rule
-- (a blocker outside a done column); overdue: storefront isOverdue's.
SELECT p.id, p.name, p.key, p.created_at, p.updated_at,
       c.open_tasks, c.active_tasks, c.todo_tasks, c.done_tasks, c.blocked_tasks,
       c.not_actionable, c.awaiting_approval, c.overdue_tasks,
       (SELECT count(DISTINCT pr.github_repo_id) FROM project_repos pr WHERE pr.project_id = p.id)::int AS repos,
       (SELECT count(*) FROM task_claims k WHERE k.project_id = p.id AND k.lease_until > now())::int AS agents_working,
       COALESCE((SELECT e.created_at FROM audit_events e WHERE e.project_id = p.id ORDER BY e.id DESC LIMIT 1), p.updated_at)::timestamptz AS last_activity_at
FROM projects p
CROSS JOIN LATERAL (
    SELECT count(*) FILTER (WHERE s.category <> 'done')::int AS open_tasks,
           count(*) FILTER (WHERE s.category = 'active')::int AS active_tasks,
           count(*) FILTER (WHERE s.category = 'todo')::int AS todo_tasks,
           count(*) FILTER (WHERE s.category = 'done')::int AS done_tasks,
           count(*) FILTER (WHERE s.category <> 'done' AND EXISTS (
               SELECT 1 FROM task_dependencies d JOIN tasks b ON b.id = d.blocker_id
               JOIN board_statuses bs ON bs.id = b.status_id
               WHERE d.task_id = t.id AND bs.category <> 'done'))::int AS blocked_tasks,
           count(*) FILTER (WHERE s.category <> 'done' AND t.actionable = false)::int AS not_actionable,
           count(*) FILTER (WHERE s.category <> 'done' AND t.approval_required AND t.approved_at IS NULL)::int AS awaiting_approval,
           count(*) FILTER (WHERE s.category <> 'done' AND t.due_at < current_date)::int AS overdue_tasks
    FROM tasks t JOIN board_statuses s ON s.id = t.status_id
    WHERE t.project_id = p.id AND t.archived_at IS NULL
) c
WHERE p.id IN (SELECT project_id FROM project_members WHERE user_id = $1)
ORDER BY p.created_at DESC;

-- Seeds the default board workflow in the same statement (atomic, no tx).
-- Release lifecycle (OSF-127, board.md ADR-B09): a merged PR lands in Merged;
-- the issue closes only once the task reaches Released (close_on = deploy).
-- name: CreateProject :one
WITH p AS (
    INSERT INTO projects (owner_id, name, key, close_on) VALUES ($1, $2, $3, 'deploy') RETURNING *
), s AS (
    INSERT INTO board_statuses (project_id, name, color, category, position, agent_role, triage_hint, on_merge, qa)
    SELECT p.id, d.name, d.color, d.category::status_category, d.position, d.agent_role::agent_role, d.triage_hint, d.on_merge, d.name = 'QA passed'
    FROM p CROSS JOIN (VALUES
        ('To do',            '#87909e', 'todo',   'a1', NULL,     NULL,                                  false),
        ('Refine',           '#a855f7', 'todo',   'a2', 'refine', 'Work items that are not refined yet', false),
        ('Ready for agents', '#06b6d4', 'todo',   'a3', 'code',   NULL,                                  false),
        ('In progress',      '#5b8def', 'active', 'a4', NULL,     NULL,                                  false),
        ('Review',           '#f59e0b', 'active', 'a5', NULL,     NULL,                                  false),
        ('Merged',           '#8b5cf6', 'active', 'a6', NULL,     NULL,                                  true),
        ('On staging',       '#0ea5e9', 'active', 'a7', NULL,     NULL,                                  false),
        ('QA passed',        '#14b8a6', 'active', 'a8', NULL,     NULL,                                  false),
        ('Released',         '#22c55e', 'done',   'a9', NULL,     NULL,                                  false)
    ) AS d(name, color, category, position, agent_role, triage_hint, on_merge)
)
SELECT * FROM p;

-- name: GetProject :one
SELECT * FROM projects WHERE id = $1 AND id IN (SELECT project_id FROM project_members WHERE user_id = $2);

-- Owner-only settings probe (triage key, members).
-- name: OwnedProject :one
SELECT id FROM projects WHERE id = $1 AND owner_id = $2;

-- name: RenameProject :one
UPDATE projects SET name = $3, updated_at = now()
WHERE id = $1 AND owner_id = $2
RETURNING *;

-- name: SetCloseOn :one
UPDATE projects SET close_on = $3, updated_at = now()
WHERE id = $1 AND owner_id = $2
RETURNING *;

-- name: SetProtectedPaths :one
UPDATE projects SET protected_paths = $3, updated_at = now()
WHERE id = $1 AND owner_id = $2
RETURNING *;

-- name: SetCheckCategories :one
UPDATE projects SET check_categories = $3, updated_at = now()
WHERE id = $1 AND owner_id = $2
RETURNING *;

-- name: SetAutoMerge :one
UPDATE projects SET auto_merge_enabled = $3, auto_merge_max_blast = $4, auto_merge_require_approval = $5,
    auto_merge_method = $6, updated_at = now()
WHERE id = $1 AND owner_id = $2
RETURNING *;

-- name: SetAutoApprove :one
UPDATE projects SET auto_approve = $3, updated_at = now()
WHERE id = $1 AND owner_id = $2
RETURNING *;

-- name: SetMainGate :one
UPDATE projects SET main_gate = $3, updated_at = now()
WHERE id = $1 AND owner_id = $2
RETURNING *;

-- name: SetFilingCaps :one
UPDATE projects SET filing_per_token = $3, filing_per_project = $4, updated_at = now()
WHERE id = $1 AND owner_id = $2
RETURNING *;

-- name: SetWatchdog :one
UPDATE projects SET watchdog = $3, updated_at = now()
WHERE id = $1 AND owner_id = $2
RETURNING *;

-- name: DeleteProject :execrows
DELETE FROM projects WHERE id = $1 AND owner_id = $2;

-- name: ListProjectRepos :many
SELECT ir.repo_id, ir.full_name, ir.private, ir.installation_id,
       ir.description, ir.stargazers_count, ir.forks_count, ir.language, ir.languages,
       pr.issues_sync, pr.issues_synced_at, pr.issues_sync_error, pr.base_branch
FROM project_repos pr
JOIN projects p ON p.id = pr.project_id
JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
WHERE pr.project_id = $1 AND p.id IN (SELECT project_id FROM project_members WHERE user_id = $2)
ORDER BY ir.full_name;

-- Allocates only if the project is the user's AND the repo is granted to an
-- unsuspended installation the user can use. 0 rows → not allowed / not found.
-- name: AllocateRepo :execrows
INSERT INTO project_repos (project_id, installation_id, github_repo_id)
SELECT p.id, ir.installation_id, ir.repo_id
FROM projects p
JOIN installation_repos ir ON ir.repo_id = sqlc.arg(repo_id)
JOIN user_installations ui ON ui.installation_id = ir.installation_id AND ui.user_id = p.owner_id
JOIN github_installations gi ON gi.id = ir.installation_id AND gi.suspended_at IS NULL
WHERE p.id = sqlc.arg(project_id) AND p.owner_id = sqlc.arg(owner_id)
LIMIT 1
ON CONFLICT (project_id, github_repo_id) DO UPDATE SET installation_id = EXCLUDED.installation_id;

-- name: UnallocateRepo :execrows
DELETE FROM project_repos pr
USING projects p
WHERE pr.project_id = p.id AND p.id = $1 AND p.owner_id = $2 AND pr.github_repo_id = $3;

-- NULL base_branch → PRs target the repo's default branch. 0 rows → not the
-- owner, or the repo isn't allocated to the project.
-- name: SetProjectRepoBaseBranch :execrows
UPDATE project_repos pr SET base_branch = sqlc.narg(base_branch)
FROM projects p
WHERE pr.project_id = p.id AND p.id = sqlc.arg(project_id) AND p.owner_id = sqlc.arg(owner_id)
  AND pr.github_repo_id = sqlc.arg(repo_id);

-- ---------- members (docs/architecture/pipeline.md) ----------

-- name: ListMembers :many
SELECT u.id, u.name, u.avatar_url, COALESCE(i.login, '')::text AS login, m.added_at,
       (u.id = p.owner_id) AS owner
FROM project_members m
JOIN projects p ON p.id = m.project_id
JOIN users u ON u.id = m.user_id
LEFT JOIN identities i ON i.user_id = u.id AND i.provider = 'github'
WHERE m.project_id = sqlc.arg(project_id)
  AND m.project_id IN (SELECT pm.project_id FROM project_members pm WHERE pm.user_id = sqlc.arg(user_id))
ORDER BY owner DESC, m.added_at;

-- Owner only. Only users who have signed in once (they have an identity) can
-- be added; 0 rows → no such user or not your project. Idempotent.
-- name: AddMember :one
INSERT INTO project_members (project_id, user_id)
SELECT p.id, i.user_id FROM projects p
JOIN identities i ON i.provider = 'github' AND lower(i.login) = lower(sqlc.arg(login))
WHERE p.id = sqlc.arg(project_id) AND p.owner_id = sqlc.arg(owner_id)
ON CONFLICT (project_id, user_id) DO UPDATE SET added_at = project_members.added_at
RETURNING project_members.user_id;

-- The owner removes anyone but themselves; a member removes themselves.
-- name: RemoveMember :execrows
DELETE FROM project_members m USING projects p
WHERE m.project_id = p.id AND p.id = sqlc.arg(project_id) AND m.user_id = sqlc.arg(member_id)
  AND m.user_id <> p.owner_id
  AND (p.owner_id = sqlc.arg(user_id) OR m.user_id = sqlc.arg(user_id));
