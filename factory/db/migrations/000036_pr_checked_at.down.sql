DROP INDEX IF EXISTS task_pull_requests_open_checked_idx;
ALTER TABLE task_pull_requests DROP COLUMN IF EXISTS checked_at;
