-- Post-merge regressions (OSF-135, pipeline.md stage 5): a red base branch or a
-- failed deploy files one ticket naming the culprit merge(s). One row per
-- (repo, kind, sha): sha = the first red commit (main) or the deployed one.
CREATE TABLE regressions (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id     UUID   NOT NULL,
    github_repo_id BIGINT NOT NULL,
    kind           TEXT   NOT NULL CHECK (kind IN ('main', 'deploy')),
    sha            TEXT   NOT NULL,
    ticket_id      UUID   NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (project_id, github_repo_id, kind, sha),
    FOREIGN KEY (project_id, ticket_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, github_repo_id) REFERENCES project_repos(project_id, github_repo_id) ON DELETE CASCADE
);

-- The merged tasks blamed for it (the "regressed" chip while the ticket is open).
CREATE TABLE regression_culprits (
    regression_id UUID NOT NULL REFERENCES regressions(id) ON DELETE CASCADE,
    task_id       UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    PRIMARY KEY (regression_id, task_id)
);
