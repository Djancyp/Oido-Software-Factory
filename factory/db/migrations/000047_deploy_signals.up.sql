-- Deploy signals (OSF-128, board.md ADR-B10): a successful GitHub deployment
-- to an environment moves the tasks it ships into the column mapped to it.
--
-- deploy_env: "a successful deployment to this environment moves matched
-- tasks here" (staging, production). One column per environment per
-- project, compared case-insensitively; never on a not-started column.
ALTER TABLE board_statuses ADD COLUMN deploy_env TEXT,
    ADD CONSTRAINT board_statuses_deploy_env_len CHECK (deploy_env IS NULL OR length(deploy_env) BETWEEN 1 AND 100),
    ADD CONSTRAINT board_statuses_deploy_env_cat CHECK (deploy_env IS NULL OR category <> 'todo');
CREATE UNIQUE INDEX board_statuses_deploy_env_one ON board_statuses(project_id, lower(deploy_env)) WHERE deploy_env IS NOT NULL;

-- The merge commit of a merged PR: a task ships with a deployment whose SHA
-- has it as an ancestor (or is it).
ALTER TABLE task_pull_requests ADD COLUMN merge_sha TEXT;

-- One row per deployment state seen, per project that has the repo. The
-- unique key makes a replayed delivery (GitHub redelivery, retry queue) a
-- no-op: the insert finds the row and the handler stops.
CREATE TABLE deployments (
    id             BIGSERIAL PRIMARY KEY,
    project_id     UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    github_repo_id BIGINT NOT NULL,
    deployment_id  BIGINT NOT NULL,
    repo           TEXT NOT NULL,
    environment    TEXT NOT NULL,
    sha            TEXT NOT NULL,
    state          TEXT NOT NULL, -- created | pending | in_progress | queued | success | failure | error | inactive
    url            TEXT NOT NULL DEFAULT '',
    delivery_id    TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (project_id, github_repo_id, deployment_id, state)
);
CREATE INDEX deployments_project ON deployments(project_id, created_at DESC);
