-- Why auto-merge last held this PR (OSF-95): the blocker or GitHub's refusal;
-- NULL = merged or never judged. The board shows it while the PR is open.
ALTER TABLE task_pull_requests ADD COLUMN auto_merge_blocker TEXT;
