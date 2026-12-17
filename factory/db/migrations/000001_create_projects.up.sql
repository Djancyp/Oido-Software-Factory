-- Shared DB with auth-gateway (ADR-F02): FKs into its users and
-- installation_repos tables, so user deletion and repo/installation
-- revocation cascade here.
CREATE TABLE projects (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (owner_id, name)
);

-- A repo may be allocated to several projects.
CREATE TABLE project_repos (
    project_id      UUID   NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    github_repo_id  BIGINT NOT NULL,
    installation_id BIGINT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, github_repo_id),
    FOREIGN KEY (installation_id, github_repo_id)
        REFERENCES installation_repos(installation_id, repo_id) ON DELETE CASCADE
);
CREATE INDEX project_repos_installation_repo_idx ON project_repos(installation_id, github_repo_id);
