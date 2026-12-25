-- Agent work queue (docs/architecture/agent-queue.md). Facts only; the gate
-- and rank live in internal/queue (one place, table-tested). Callers do the
-- owner check (session) or token check (agents) first.

-- Every open task in a column with an agent role, with what the gate needs.
-- unblocks: open tasks that (transitively) wait on this one. issue_repo: the
-- GitHub issue's full_name, '' for a board task (claim's ?repos= filter).
-- open_suggestions counts only blocking ones (disposition: not_ticket, duplicate,
-- actionable=false); tag, priority, status and dependency suggestions are advisory.
-- fixes_main: tagged fixes-main, so the main-green gate lets it through.
-- name: QueueFacts :many
WITH RECURSIVE down AS (
    SELECT d.blocker_id AS root, d.task_id FROM task_dependencies d WHERE d.project_id = $1
    UNION
    SELECT down.root, d.task_id FROM down JOIN task_dependencies d ON d.blocker_id = down.task_id
)
SELECT t.id, t.number, t.title, t.priority, t.due_at, t.actionable, s.agent_role::agent_role AS role,
       t.blast_radius, t.touches, (t.approval_required AND t.approved_at IS NULL)::bool AS awaiting_approval,
       s.position AS status_position, t.position,
       (SELECT count(*) FROM task_dependencies d
          JOIN tasks b ON b.id = d.blocker_id
          JOIN board_statuses bs ON bs.id = b.status_id
        WHERE d.task_id = t.id AND bs.category <> 'done')::int AS open_blockers,
       COALESCE((SELECT count(*) FROM jsonb_array_elements(r.suggested) e WHERE e->>'state' = 'open'
          AND (e->>'kind' IN ('not_ticket', 'duplicate') OR (e->>'kind' = 'actionable' AND e->>'value' = 'false'))), 0)::int AS open_suggestions,
       (SELECT count(DISTINCT down.task_id) FROM down JOIN tasks x ON x.id = down.task_id
        WHERE down.root = t.id AND x.completed_at IS NULL AND x.archived_at IS NULL)::int AS unblocks,
       COALESCE((SELECT ir.full_name FROM task_github l
        JOIN project_repos pr ON pr.project_id = l.project_id AND pr.github_repo_id = l.github_repo_id
        JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
        WHERE l.task_id = t.id), '')::text AS issue_repo,
       EXISTS (SELECT 1 FROM task_tags tt JOIN tags g ON g.id = tt.tag_id
               WHERE tt.task_id = t.id AND lower(g.name) = 'fixes-main')::bool AS fixes_main
FROM tasks t
JOIN board_statuses s ON s.id = t.status_id
LEFT JOIN LATERAL (SELECT suggested FROM triage_runs WHERE task_id = t.id ORDER BY created_at DESC LIMIT 1) r ON true
WHERE t.project_id = $1 AND s.agent_role IS NOT NULL AND t.archived_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM task_claims c WHERE c.task_id = t.id);

-- ---------- tokens (owner, session) ----------

-- A member mints a token for themselves.
-- name: CreateAgentToken :one
INSERT INTO agent_tokens (project_id, user_id, name, hash, tasks_write)
SELECT m.project_id, m.user_id, sqlc.arg(name), sqlc.arg(hash), sqlc.arg(tasks_write) FROM project_members m
WHERE m.project_id = sqlc.arg(project_id) AND m.user_id = sqlc.arg(user_id)
RETURNING id, name, created_at, tasks_write;

-- Every member sees every token (whose agent holds what); mine = caller's.
-- name: ListAgentTokens :many
SELECT k.id, k.name, k.created_at, k.last_used_at, k.revoked_at, k.user_id,
       u.name AS user_name, (k.user_id = sqlc.arg(user_id)) AS mine, k.tasks_write
FROM agent_tokens k
JOIN users u ON u.id = k.user_id
WHERE k.project_id = sqlc.arg(project_id)
  AND k.project_id IN (SELECT pm.project_id FROM project_members pm WHERE pm.user_id = sqlc.arg(user_id))
ORDER BY k.revoked_at IS NOT NULL, k.created_at DESC;

-- Its holder or the project owner may revoke.
-- name: RevokeAgentToken :execrows
UPDATE agent_tokens k SET revoked_at = COALESCE(k.revoked_at, now())
FROM projects p
WHERE k.project_id = p.id AND k.id = sqlc.arg(id) AND p.id = sqlc.arg(project_id)
  AND (k.user_id = sqlc.arg(user_id) OR p.owner_id = sqlc.arg(user_id));

-- Removing a member revokes their tokens (claims then expire, below).
-- name: RevokeMemberTokens :many
UPDATE agent_tokens SET revoked_at = now()
WHERE project_id = $1 AND user_id = $2 AND revoked_at IS NULL
RETURNING id;

-- A revoked token's claims expire now, so the reaper hands their tasks back.
-- name: ExpireTokenClaims :exec
UPDATE task_claims SET lease_until = now() WHERE token_id = $1;

-- ---------- agent side (token) ----------

-- name: AgentTokenByHash :one
UPDATE agent_tokens SET last_used_at = now()
WHERE hash = $1 AND revoked_at IS NULL
  AND EXISTS (SELECT 1 FROM project_members m WHERE m.project_id = agent_tokens.project_id AND m.user_id = agent_tokens.user_id)
RETURNING id, project_id, name, tasks_write;

-- Another token's live claim on the task: an agent's PATCH /agent/tasks/{key}
-- must not change work someone else holds (409). The caller's own claim and
-- expired ones don't count.
-- name: OtherTokenHoldsTask :one
SELECT EXISTS (SELECT 1 FROM task_claims c WHERE c.task_id = sqlc.arg(task_id)
  AND c.token_id <> sqlc.arg(token_id) AND c.lease_until > now())::bool AS held;

-- First 'active' column: where a claimed task goes.
-- Paths in flight: claimed for code, or in an active column (In progress,
-- Review) until its PR merges (the syncer moves it to done) or every PR it
-- has is closed unmerged. Busy until merged, not just while claimed: a PR
-- still open must not race a sibling ticket into the same files
-- (pipeline.md step 5).
-- name: BusyTouches :many
SELECT DISTINCT unnest(t.touches)::text AS path FROM tasks t
WHERE t.project_id = $1 AND (
  EXISTS (SELECT 1 FROM task_claims c WHERE c.task_id = t.id AND c.role = 'code')
  OR (t.archived_at IS NULL
      AND EXISTS (SELECT 1 FROM board_statuses s WHERE s.id = t.status_id AND s.category = 'active')
      AND NOT (EXISTS (SELECT 1 FROM task_pull_requests p WHERE p.task_id = t.id)
               AND NOT EXISTS (SELECT 1 FROM task_pull_requests p WHERE p.task_id = t.id AND p.state = 'open'))));

-- name: FirstActiveStatus :one
SELECT id FROM board_statuses WHERE project_id = $1 AND category = 'active' ORDER BY position LIMIT 1;

-- Next 'active' column after the given one: where a completed task goes
-- (In progress → Review). No row = it stays where it is.
-- name: NextActiveStatus :one
SELECT n.id FROM board_statuses n
JOIN board_statuses c ON c.id = sqlc.arg(status_id) AND c.project_id = n.project_id
WHERE n.category = 'active' AND n.position > c.position
ORDER BY n.position LIMIT 1;

-- First column feeding coding agents: where a refined task goes.
-- name: FirstRoleStatus :one
SELECT id FROM board_statuses WHERE project_id = $1 AND agent_role = $2 ORDER BY position LIMIT 1;

-- First todo column no agent takes from: where a refiner hands a task back.
-- name: FirstPlainTodoStatus :one
SELECT id FROM board_statuses WHERE project_id = $1 AND category = 'todo' AND agent_role IS NULL ORDER BY position LIMIT 1;

-- name: CreateClaim :one
INSERT INTO task_claims (task_id, project_id, token_id, status_id, from_status, role, client, lease_until)
VALUES ($1, $2, $3, $4, $5, $6, $7, now() + make_interval(secs => sqlc.arg(lease_secs)::float8))
RETURNING lease_until, claim_id;

-- The holder's claim on a task, if it still holds it.
-- claim_id (NULL = legacy caller that sends none) must be the current claim's.
-- name: GetClaim :one
SELECT * FROM task_claims WHERE task_id = sqlc.arg(task_id) AND token_id = sqlc.arg(token_id)
  AND (sqlc.narg(claim_id)::bigint IS NULL OR claim_id = sqlc.narg(claim_id));

-- The token's claims whose lease still runs: what osf run must not clean up.
-- name: LiveClaimsOfToken :many
SELECT c.task_id, (p.key || '-' || t.number)::text AS key, c.lease_until
FROM task_claims c JOIN tasks t ON t.id = c.task_id JOIN projects p ON p.id = c.project_id
WHERE c.token_id = $1 AND c.lease_until > now()
ORDER BY c.lease_until;

-- A note (NULL = none sent) replaces the claim's progress note. audit is
-- true when this note should also go to the audit trail: it changed and the
-- last audited one is a minute old, so a chatty agent can't flood the log.
-- A worktree report (NULL = none sent) replaces the claim's last one.
-- name: RenewClaim :one
WITH old AS (SELECT note, note_audited FROM task_claims WHERE task_id = sqlc.arg(task_id) FOR UPDATE)
UPDATE task_claims c SET lease_until = now() + make_interval(secs => sqlc.arg(lease_secs)::float8),
  note = COALESCE(sqlc.narg(note), c.note),
  note_at = CASE WHEN sqlc.narg(note) IS NULL THEN c.note_at ELSE now() END,
  note_audited = CASE WHEN sqlc.narg(note) IS NOT NULL AND sqlc.narg(note) IS DISTINCT FROM old.note
    AND (old.note_audited IS NULL OR old.note_audited < now() - interval '1 minute') THEN now() ELSE c.note_audited END,
  worktree = COALESCE(sqlc.narg(worktree)::jsonb, c.worktree)
FROM old
WHERE c.task_id = sqlc.arg(task_id) AND c.token_id = sqlc.arg(token_id) AND c.lease_until >= now()
  AND (sqlc.narg(claim_id)::bigint IS NULL OR c.claim_id = sqlc.narg(claim_id))
RETURNING c.lease_until, c.project_id, (c.note_audited IS NOT DISTINCT FROM now())::bool AS audit;

-- name: DeleteClaim :exec
DELETE FROM task_claims WHERE task_id = $1;

-- Expired claims, oldest first; the reaper locks each project in turn.
-- name: ExpiredClaims :many
SELECT * FROM task_claims WHERE lease_until < now() ORDER BY lease_until LIMIT 100;

-- Re-checked under the project lock: renewed meanwhile → no row.
-- name: ExpiredClaim :one
SELECT * FROM task_claims WHERE task_id = $1 AND lease_until < now() FOR UPDATE;

-- name: ClaimTask :one
SELECT t.id, t.number, t.title, t.description, t.priority, t.due_at, t.status_id,
       COALESCE((SELECT ir.full_name FROM task_github l
        JOIN project_repos pr ON pr.project_id = l.project_id AND pr.github_repo_id = l.github_repo_id
        JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
        WHERE l.task_id = t.id), '')::text AS issue_repo,
       COALESCE((SELECT l.issue_number FROM task_github l WHERE l.task_id = t.id), 0)::int AS issue_number
FROM tasks t WHERE t.id = $1;

-- name: ClaimBlockers :many
SELECT b.number, b.title FROM task_dependencies d JOIN tasks b ON b.id = d.blocker_id
WHERE d.task_id = $1 ORDER BY b.number;

-- The latest refinement handed back for a task ('' = never refined). Kept
-- in audit_events, not the description: a description edit on a linked task
-- would rewrite the GitHub issue.
-- name: LatestRefinement :one
-- Only while the task is refined: a requeued task (refined_at cleared) has
-- no spec until it is refined again.
SELECT COALESCE((SELECT e.detail->>'summary' FROM audit_events e JOIN tasks t ON t.id = e.task_id
  WHERE e.task_id = $1 AND e.action = 'agent.complete' AND e.detail->>'role' = 'refine' AND t.refined_at IS NOT NULL
  ORDER BY e.id DESC LIMIT 1), '')::text AS summary;

-- CI failures and review requests since the task was last claimed: what
-- the next coding agent must fix.
-- name: PendingFeedback :many
SELECT e.detail FROM audit_events e
WHERE e.task_id = $1 AND e.action = 'pr.feedback'
  AND e.id > COALESCE((SELECT max(id) FROM audit_events WHERE task_id = $1 AND action = 'agent.claim'), 0)
ORDER BY e.id;

-- name: ProjectRepoNames :many
SELECT ir.full_name FROM project_repos pr
JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
WHERE pr.project_id = $1 ORDER BY ir.full_name;

-- The project's repos with a configured PR base branch (claim's repo_bases).
-- name: ProjectRepoBases :many
SELECT ir.full_name, pr.base_branch FROM project_repos pr
JOIN installation_repos ir ON ir.installation_id = pr.installation_id AND ir.repo_id = pr.github_repo_id
WHERE pr.project_id = $1 AND pr.base_branch IS NOT NULL ORDER BY ir.full_name;

-- name: SetTaskNotActionable :exec
UPDATE tasks SET actionable = false, updated_at = now() WHERE id = $1;

-- ---------- owner views ----------

-- name: ListClaims :many
SELECT c.task_id, c.lease_until, c.role, k.name AS agent, u.name AS user_name,
       c.claimed_at, c.client, c.note, c.note_at, c.worktree FROM task_claims c
JOIN agent_tokens k ON k.id = c.token_id
JOIN users u ON u.id = k.user_id
WHERE c.project_id = $1;

-- Agent work and PR feedback on a task, newest first ("Agent activity").
-- name: ListTaskAgentEvents :many
SELECT split_part(e.action, '.', 2)::text AS kind, e.detail, e.created_at, e.actor_name::text AS agent FROM audit_events e
WHERE e.task_id = $1 AND (e.actor_kind = 'agent' OR e.action = 'pr.feedback') AND e.action <> 'task.comment' ORDER BY e.id DESC LIMIT 10;

-- name: ProjectKeyByID :one
SELECT key FROM projects WHERE id = $1;

-- ---------- follow-ups (POST /agent/tasks) ----------

-- Follow-ups filed in the last 24 h by the token and by the whole project,
-- with each window's oldest event (its expiry frees the next slot), against
-- the project's caps (agent-queue.md ADR-Q06).
-- name: FilingWindow :one
SELECT p.filing_per_token, p.filing_per_project,
       count(e.id) FILTER (WHERE e.actor_id = sqlc.arg(token_id)) AS token_filed,
       count(e.id) AS project_filed,
       (min(e.created_at) FILTER (WHERE e.actor_id = sqlc.arg(token_id)))::timestamptz AS token_oldest,
       min(e.created_at)::timestamptz AS project_oldest
FROM projects p
LEFT JOIN audit_events e ON e.project_id = p.id AND e.action = 'agent.file' AND e.created_at > now() - interval '24 hours'
WHERE p.id = sqlc.arg(project_id)
GROUP BY p.id;

-- Archives by one agent token in the last hour (agent-queue.md ADR-Q09), and
-- the oldest of them: its slot frees an hour after it. Counts the PATCH and
-- the POST …/archive alike, both record task.update {archived: true}.
-- name: ArchiveWindow :one
SELECT count(*) AS archived, min(created_at)::timestamptz AS oldest
FROM audit_events
WHERE actor_id = sqlc.arg(token_id) AND action = 'task.update'
  AND created_at > now() - interval '1 hour' AND (detail->>'archived')::bool IS TRUE;

-- name: ProjectTask :one
SELECT id FROM tasks WHERE id = $1 AND project_id = $2;

-- ---------- refinement (pipeline.md step 3, under the project lock) ----------

-- name: ProjectProtectedPaths :one
SELECT protected_paths FROM projects WHERE id = $1;

-- Re-refining resets the approval: the new scope needs its own OK.
-- name: SetRefinement :exec
UPDATE tasks SET blast_radius = $2, touches = $3, approval_required = $4,
    refined_at = now(), approved_at = NULL, approved_by = NULL, actionable = true, updated_at = now()
WHERE id = $1;

-- A refiner's priority fills a blank only (triage.md ADR-T05).
-- name: FillTaskPriority :exec
UPDATE tasks SET priority = $2, updated_at = now() WHERE id = $1 AND priority = 'none';

-- name: TaskIDByNumber :one
SELECT id FROM tasks WHERE project_id = $1 AND number = $2;

-- A claim by key (bulk refinement): why a task of this project isn't in
-- QueueFacts. No row = no such task here.
-- name: TaskClaimState :one
SELECT t.id, (t.archived_at IS NOT NULL)::bool AS archived,
       EXISTS (SELECT 1 FROM task_claims c WHERE c.task_id = t.id)::bool AS claimed
FROM tasks t WHERE t.project_id = $1 AND t.number = $2;

-- Blockers of a task not in a done column yet (the gate's open_blockers).
-- name: CountOpenBlockers :one
SELECT count(*)::int FROM task_dependencies d
JOIN tasks b ON b.id = d.blocker_id
JOIN board_statuses bs ON bs.id = b.status_id
WHERE d.task_id = $1 AND bs.category <> 'done';
