-- Issues whose task was deleted on the board: never re-imported (ADR-I07).
-- Issue deleted/transferred on GitHub removes the row; unallocating the repo cascades it away.
CREATE TABLE github_ignored_issues (
    project_id     UUID   NOT NULL,
    github_repo_id BIGINT NOT NULL,
    issue_number   INT    NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (github_repo_id, issue_number),
    FOREIGN KEY (project_id, github_repo_id) REFERENCES project_repos(project_id, github_repo_id) ON DELETE CASCADE
);
