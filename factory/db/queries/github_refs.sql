-- Issue-body dependencies and PR links (agent-queue.md step 5).

-- name: GithubBlockers :many
SELECT blocker_id FROM task_dependencies WHERE task_id = $1 AND source = 'github';

-- name: DeleteDependency :exec
DELETE FROM task_dependencies WHERE task_id = $1 AND blocker_id = $2;

-- Projects that have the repo allocated (issue sync or not): a PR naming
-- OSF-42 links to task 42 of the project keyed OSF.
-- name: ProjectsWithRepo :many
SELECT p.id, p.key FROM project_repos pr JOIN projects p ON p.id = pr.project_id
WHERE pr.github_repo_id = $1;

-- name: TaskForPR :one
SELECT t.id, s.category FROM tasks t JOIN board_statuses s ON s.id = t.status_id
WHERE t.project_id = $1 AND t.number = $2;

-- Where a merged PR moves its task (OSF-127, board.md ADR-B09). close_on =
-- 'merge', or no on_merge column: the first done column. Otherwise the
-- on_merge column, unless the task already sits in it or in a later active
-- column (On staging, QA passed). No row: nothing to move.
-- name: MergeTarget :one
WITH cur AS (
    SELECT t.project_id, ts.position, ts.category
    FROM tasks t JOIN board_statuses ts ON ts.id = t.status_id
    WHERE t.id = sqlc.arg(task_id)
)
SELECT s.id, s.category
FROM cur
JOIN projects p ON p.id = cur.project_id
JOIN board_statuses s ON s.project_id = cur.project_id
WHERE cur.category <> 'done'
  AND CASE WHEN p.close_on <> 'merge' AND EXISTS (SELECT 1 FROM board_statuses o WHERE o.project_id = p.id AND o.on_merge)
      THEN s.on_merge AND NOT (cur.category = 'active' AND cur.position >= s.position)
      ELSE s.category = 'done' END
ORDER BY s.position
LIMIT 1;

-- Upsert unless the stored row is newer (out-of-order delivery).
-- name: TaskPRState :one
SELECT state FROM task_pull_requests WHERE task_id = $1 AND github_repo_id = $2 AND number = $3;

-- name: UpsertTaskPR :execrows
INSERT INTO task_pull_requests (task_id, project_id, github_repo_id, number, title, url, state, updated_at, merge_sha, merged_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (task_id, github_repo_id, number) DO UPDATE
SET title = EXCLUDED.title, url = EXCLUDED.url, state = EXCLUDED.state, updated_at = EXCLUDED.updated_at,
    merge_sha = COALESCE(EXCLUDED.merge_sha, task_pull_requests.merge_sha),
    merged_by = COALESCE(EXCLUDED.merged_by, task_pull_requests.merged_by)
WHERE task_pull_requests.updated_at <= EXCLUDED.updated_at;

-- One row per open PR not re-read from GitHub for 15 minutes (never-checked
-- first, then oldest): a PR can name several tasks, in several projects.
-- name: OpenPRsDueForReconcile :many
SELECT tp.github_repo_id, tp.number, max(pr.installation_id)::bigint AS installation_id
FROM task_pull_requests tp
JOIN project_repos pr ON pr.project_id = tp.project_id AND pr.github_repo_id = tp.github_repo_id
WHERE tp.state = 'open'
GROUP BY tp.github_repo_id, tp.number
HAVING bool_or(tp.checked_at IS NULL OR tp.checked_at < now() - interval '15 minutes')
ORDER BY min(tp.checked_at) NULLS FIRST
LIMIT $1;

-- Every row of the PR.
-- name: MarkPRChecked :exec
UPDATE task_pull_requests SET checked_at = $3 WHERE github_repo_id = $1 AND number = $2;

-- First time this delivery feeds this task? 0 rows = already applied: skip.
-- name: MarkDelivery :execrows
INSERT INTO processed_deliveries (delivery_id, task_id) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: PruneDeliveries :execrows
DELETE FROM processed_deliveries WHERE processed_at < now() - interval '7 days';

-- Checks on the PR's newest head SHA. checks: worst of all (failure >
-- pending > success); static_checks / dynamic_checks: the same over that
-- category, the project's check_categories override applied; '' = no runs.
-- *_url: the worst run of the category, for the link.
-- name: ListProjectPRs :many
SELECT tp.task_id, tp.number, tp.title, tp.url, tp.state, COALESCE(tp.review_state, '')::text AS review_state,
       COALESCE((ARRAY['success', 'pending', 'failure'])[max(ck.rank)], '')::text AS checks,
       COALESCE((ARRAY['success', 'pending', 'failure'])[max(ck.rank) FILTER (WHERE ck.category = 'static')], '')::text AS static_checks,
       COALESCE((array_agg(ck.url ORDER BY ck.rank DESC) FILTER (WHERE ck.category = 'static'))[1], '')::text AS static_url,
       COALESCE((ARRAY['success', 'pending', 'failure'])[max(ck.rank) FILTER (WHERE ck.category = 'dynamic')], '')::text AS dynamic_checks,
       COALESCE((array_agg(ck.url ORDER BY ck.rank DESC) FILTER (WHERE ck.category = 'dynamic'))[1], '')::text AS dynamic_url,
       -- only while it can still matter: the PR is open and auto-merge is on
       (CASE WHEN tp.state = 'open' AND p.auto_merge_enabled THEN COALESCE(tp.auto_merge_blocker, '') ELSE '' END)::text AS auto_merge_blocker
FROM task_pull_requests tp
JOIN projects p ON p.id = tp.project_id
LEFT JOIN LATERAL (
    SELECT CASE WHEN c.conclusion IN ('failure', 'timed_out', 'action_required', 'startup_failure') THEN 3
                WHEN c.conclusion IS NULL THEN 2 ELSE 1 END AS rank,
           COALESCE(p.check_categories->>lower(c.name), c.category) AS category, c.url
    FROM pr_checks c
    WHERE c.github_repo_id = tp.github_repo_id AND c.pr_number = tp.number
      AND c.head_sha = (SELECT l.head_sha FROM pr_checks l WHERE l.github_repo_id = tp.github_repo_id AND l.pr_number = tp.number
                        ORDER BY l.updated_at DESC LIMIT 1)
) ck ON true
WHERE tp.project_id = $1
GROUP BY tp.task_id, tp.github_repo_id, tp.number, p.id
ORDER BY tp.task_id, tp.number;

-- ---------- quality feedback (pipeline.md step 6) ----------

-- Upsert unless the stored row is newer (out-of-order delivery).
-- name: UpsertPRCheck :execrows
INSERT INTO pr_checks (github_repo_id, pr_number, app, name, category, url, head_sha, conclusion, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
ON CONFLICT (github_repo_id, pr_number, app, name) DO UPDATE
SET category = EXCLUDED.category, url = EXCLUDED.url, head_sha = EXCLUDED.head_sha,
    conclusion = EXCLUDED.conclusion, updated_at = EXCLUDED.updated_at
WHERE pr_checks.updated_at <= EXCLUDED.updated_at;

-- A check suite's failure is fed back only when no run of that SHA is
-- known (the App isn't subscribed to check_run): the runs already were.
-- name: HasCheckRuns :one
SELECT EXISTS (SELECT 1 FROM pr_checks
               WHERE github_repo_id = $1 AND pr_number = $2 AND head_sha = $3 AND name <> '');

-- Another run of the same SHA and default category already failed: its
-- feedback sent the task back, a second one would only burn a round.
-- name: OtherCheckFailed :one
SELECT EXISTS (SELECT 1 FROM pr_checks
               WHERE github_repo_id = $1 AND pr_number = $2 AND head_sha = $3 AND category = $4 AND name <> ''
                 AND (app, name) <> (sqlc.arg(app)::text, sqlc.arg(name)::text)
                 AND conclusion IN ('failure', 'timed_out', 'action_required', 'startup_failure'));

-- Tasks a PR is linked to, with what feedback routing needs.
-- name: TasksForPR :many
-- check_category: the project's override for check run name $3, or ''.
SELECT tp.task_id, tp.project_id, tp.url, s.category,
       EXISTS (SELECT 1 FROM task_claims c WHERE c.task_id = tp.task_id) AS claimed,
       COALESCE(p.check_categories->>lower(sqlc.arg(check_name)::text), '')::text AS check_category
FROM task_pull_requests tp
JOIN tasks t ON t.id = tp.task_id
JOIN board_statuses s ON s.id = t.status_id
JOIN projects p ON p.id = tp.project_id
WHERE tp.github_repo_id = $1 AND tp.number = $2;

-- Latest auto-merge verdict for this project's link to the PR; NULL clears it.
-- name: SetAutoMergeBlocker :exec
UPDATE task_pull_requests SET auto_merge_blocker = sqlc.narg(blocker)
WHERE project_id = $1 AND github_repo_id = $2 AND number = $3;

-- name: SetPRReview :exec
UPDATE task_pull_requests SET review_state = $3 WHERE github_repo_id = $1 AND number = $2;

-- name: CountFeedback :one
SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'pr.feedback';


-- ---------- auto-merge (OSF-30, ADR-P05) ----------

-- Projects with auto-merge on that have the repo, with their criteria.
-- base_branch NULL → the PR must target the repo's default branch.
-- name: AutoMergeProjects :many
SELECT p.id, p.key, p.protected_paths, p.auto_merge_max_blast, p.auto_merge_require_approval, p.auto_merge_method,
       pr.installation_id, pr.base_branch
FROM project_repos pr JOIN projects p ON p.id = pr.project_id
WHERE pr.github_repo_id = $1 AND p.auto_merge_enabled;

-- Tasks of one project a PR is linked to: their predicted scope.
-- name: AutoMergeTasks :many
SELECT t.id, t.blast_radius, t.touches
FROM task_pull_requests tp JOIN tasks t ON t.id = tp.task_id
WHERE tp.project_id = $1 AND tp.github_repo_id = $2 AND tp.number = $3;
