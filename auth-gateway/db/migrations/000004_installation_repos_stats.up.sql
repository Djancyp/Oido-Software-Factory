-- Display stats, refreshed on each installation sync (login, setup, webhook).
ALTER TABLE installation_repos
    ADD COLUMN description      TEXT,
    ADD COLUMN stargazers_count INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN forks_count      INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN language         TEXT,                          -- primary
    ADD COLUMN languages        JSONB   NOT NULL DEFAULT '{}'; -- {"Go": bytes, ...}
