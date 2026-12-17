-- Repos each installation granted. Owned by the gateway (filled from
-- GitHub installation sync + installation_repositories webhook); factory
-- reads it to validate repo allocations.
CREATE TABLE installation_repos (
    installation_id BIGINT NOT NULL REFERENCES github_installations(id) ON DELETE CASCADE,
    repo_id         BIGINT NOT NULL,          -- GitHub numeric repo id
    full_name       TEXT   NOT NULL,          -- owner/name, refreshed on sync
    private         BOOLEAN NOT NULL,
    PRIMARY KEY (installation_id, repo_id)
);
CREATE INDEX installation_repos_repo_id_idx ON installation_repos(repo_id);
