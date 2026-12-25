-- Release notes (OSF-139, board.md ADR-B11): one row per successful
-- production deployment of a repo, with the tasks it was the first to ship.
CREATE TABLE releases (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id     UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    github_repo_id BIGINT NOT NULL,
    deployment_id  BIGINT NOT NULL,
    repo           TEXT NOT NULL,
    sha            TEXT NOT NULL,
    previous_sha   TEXT, -- the commit live before it: the rollback target; NULL = none known
    deployed_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    url            TEXT NOT NULL DEFAULT '',
    UNIQUE (project_id, github_repo_id, deployment_id)
);
CREATE INDEX releases_project ON releases(project_id, deployed_at DESC);

-- The primary key keeps a task in one release only, the first that had it.
CREATE TABLE release_tasks (
    task_id    UUID PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    release_id UUID NOT NULL REFERENCES releases(id) ON DELETE CASCADE,
    prs        INT[] NOT NULL -- the task's PRs in the release's repo that it contained
);
CREATE INDEX release_tasks_release ON release_tasks(release_id);

-- Links are written in the transaction that inserts the release, so one
-- trigger covers both.
CREATE TRIGGER board_notify AFTER INSERT OR UPDATE OR DELETE ON releases
    FOR EACH ROW EXECUTE FUNCTION board_notify();

-- GitHub login of whoever merged the PR; NULL for PRs merged before this.
ALTER TABLE task_pull_requests ADD COLUMN merged_by TEXT;
