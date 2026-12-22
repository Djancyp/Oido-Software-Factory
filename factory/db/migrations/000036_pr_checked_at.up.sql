-- When the syncer last re-read this PR from GitHub (agent-queue.md step 5):
-- webhooks can be missed, so open PRs are polled too.
ALTER TABLE task_pull_requests ADD COLUMN checked_at TIMESTAMPTZ;
CREATE INDEX task_pull_requests_open_checked_idx ON task_pull_requests (checked_at NULLS FIRST) WHERE state = 'open';
