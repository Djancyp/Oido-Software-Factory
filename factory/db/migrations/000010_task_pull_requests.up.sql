-- Pull requests that name a task key (OSF-42) in their title or branch
-- (docs/architecture/agent-queue.md step 5). One task can have several PRs,
-- one PR can name several tasks.
CREATE TABLE task_pull_requests (
    task_id         UUID   NOT NULL,
    project_id      UUID   NOT NULL,
    github_repo_id  BIGINT NOT NULL,
    number          INT    NOT NULL,
    title           TEXT   NOT NULL,
    url             TEXT   NOT NULL,
    state           TEXT   NOT NULL CHECK (state IN ('open', 'closed', 'merged')),
    updated_at      TIMESTAMPTZ NOT NULL,  -- PR's own; older events are dropped
    PRIMARY KEY (task_id, github_repo_id, number),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, github_repo_id) REFERENCES project_repos(project_id, github_repo_id) ON DELETE CASCADE
);
CREATE INDEX task_pull_requests_project_idx ON task_pull_requests(project_id);
