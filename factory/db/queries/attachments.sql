-- Task attachments (docs/architecture/files.md ADR-F2).

-- name: ListTaskAttachments :many
SELECT path, created_at FROM task_attachments WHERE task_id = $1 ORDER BY path;

-- name: AttachFile :execrows
INSERT INTO task_attachments (project_id, task_id, path) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING;

-- name: DetachFile :execrows
DELETE FROM task_attachments WHERE project_id = $1 AND task_id = $2 AND path = $3;

-- Rows at path or under it (path || '/…'). starts_with, not LIKE: paths may
-- hold % and _.
-- name: CountAttachedUnder :one
SELECT count(*) FROM task_attachments
WHERE project_id = $1 AND (path = sqlc.arg(path)::text OR starts_with(path, sqlc.arg(path)::text || '/'));

-- name: DetachUnder :execrows
DELETE FROM task_attachments
WHERE project_id = $1 AND (path = sqlc.arg(path)::text OR starts_with(path, sqlc.arg(path)::text || '/'));

-- Move: rows at "from" or under it follow to "to". The caller first runs
-- DetachUnder on "to": the target is empty in storage, so rows there point at
-- files that are gone, and would collide.
-- name: MoveAttachments :execrows
UPDATE task_attachments SET path = sqlc.arg(to_path)::text || substr(path, length(sqlc.arg(from_path)::text) + 1)
WHERE project_id = $1 AND (path = sqlc.arg(from_path)::text OR starts_with(path, sqlc.arg(from_path)::text || '/'));

-- The attachment, if the token's live claim is on its task (ADR-F4).
-- name: ClaimedAttachment :one
SELECT a.project_id FROM task_attachments a
JOIN task_claims c ON c.task_id = a.task_id
WHERE a.task_id = sqlc.arg(task_id) AND a.path = sqlc.arg(path) AND c.token_id = sqlc.arg(token_id) AND c.lease_until >= now()
  AND (sqlc.narg(claim_id)::bigint IS NULL OR c.claim_id = sqlc.narg(claim_id));

-- name: DetachPath :execrows
DELETE FROM task_attachments WHERE project_id = $1 AND path = $2;
