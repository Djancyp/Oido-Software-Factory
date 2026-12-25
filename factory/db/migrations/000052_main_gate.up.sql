-- Main-green gate (OSF-134, pipeline.md ADR-P10): code claims pause while the
-- branch agents start from is red.
ALTER TABLE projects ADD COLUMN main_gate BOOLEAN NOT NULL DEFAULT true;

-- CI on the head of the branch a repo's agent PRs target (base_branch, else
-- the default branch), as last read from GitHub. No row = never read.
CREATE TABLE repo_main_status (
    project_id     UUID   NOT NULL,
    github_repo_id BIGINT NOT NULL,
    branch         TEXT   NOT NULL DEFAULT '',
    sha            TEXT   NOT NULL DEFAULT '', -- the commit state was decided on
    state          TEXT   NOT NULL DEFAULT ''  -- '' = no checks seen yet
        CHECK (state IN ('', 'pending', 'success', 'failure')),
    url            TEXT   NOT NULL DEFAULT '', -- the failing run
    since          TIMESTAMPTZ NOT NULL DEFAULT now(), -- when state last changed
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(), -- when GitHub was last read
    PRIMARY KEY (project_id, github_repo_id),
    FOREIGN KEY (project_id, github_repo_id)
        REFERENCES project_repos(project_id, github_repo_id) ON DELETE CASCADE
);

CREATE TRIGGER board_notify AFTER INSERT OR DELETE ON repo_main_status
    FOR EACH ROW EXECUTE FUNCTION board_notify();

-- The 15 min poll moves only updated_at: that alone must not make every open
-- board re-read itself (000034).
CREATE TRIGGER board_notify_update AFTER UPDATE ON repo_main_status
    FOR EACH ROW
    WHEN (to_jsonb(OLD) - 'updated_at' IS DISTINCT FROM to_jsonb(NEW) - 'updated_at')
    EXECUTE FUNCTION board_notify();
