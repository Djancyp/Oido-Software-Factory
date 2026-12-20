-- Quality stage (docs/architecture/pipeline.md step 6): CI results and
-- reviews on PRs that name a task, fed back to the coding queue.

-- Latest check suite per app (GitHub Actions, other CI apps) per PR.
-- conclusion NULL = still running. Keyed by PR, not task: one PR can name
-- several tasks (task_pull_requests).
CREATE TABLE pr_checks (
    github_repo_id  BIGINT NOT NULL,
    pr_number       INT    NOT NULL,
    app             TEXT   NOT NULL,
    head_sha        TEXT   NOT NULL,
    conclusion      TEXT,
    updated_at      TIMESTAMPTZ NOT NULL,  -- the suite's own; older events dropped
    PRIMARY KEY (github_repo_id, pr_number, app)
);

ALTER TABLE task_pull_requests ADD COLUMN review_state TEXT
    CHECK (review_state IN ('approved', 'changes_requested', 'commented'));

-- feedback: CI failed or changes were requested; detail = {source, summary, url}.
ALTER TABLE agent_events DROP CONSTRAINT agent_events_kind_check;
ALTER TABLE agent_events ADD CONSTRAINT agent_events_kind_check
    CHECK (kind IN ('claim', 'complete', 'release', 'expire', 'file', 'feedback'));
