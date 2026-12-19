DROP TRIGGER github_outbox ON board_statuses;
DROP TRIGGER github_outbox ON tags;
DROP TRIGGER github_outbox ON task_tags;
DROP TRIGGER github_outbox ON tasks;
DROP FUNCTION github_outbox_trigger();
DROP FUNCTION github_enqueue(UUID);
DROP TABLE github_outbox;
DROP TABLE task_github;
DROP INDEX project_repos_issues_sync_one;
ALTER TABLE project_repos DROP COLUMN issues_sync_error, DROP COLUMN issues_synced_at, DROP COLUMN issues_sync;
-- names over 30 chars (from GitHub labels) are cut, so the old check holds again
UPDATE tags SET name = left(name, 30) WHERE length(name) > 30;
ALTER TABLE tags DROP CONSTRAINT tags_name_check,
    ADD CONSTRAINT tags_name_check CHECK (length(name) BETWEEN 1 AND 30);
