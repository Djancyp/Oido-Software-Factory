-- Agent tokens and claims (docs/architecture/agent-queue.md, ADR-Q04/Q05).

-- Project-scoped bearer tokens: 'osf_' + 32 random bytes, shown once; only
-- sha256 is stored. Revoked rows stay for the audit trail.
CREATE TABLE agent_tokens (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id    UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name          TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 50),
    hash          BYTEA NOT NULL UNIQUE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at  TIMESTAMPTZ,
    revoked_at    TIMESTAMPTZ,
    UNIQUE (project_id, id)
);

-- One holder per task. status_id: the column the claim moved the task to;
-- from_status: where it goes back on release or expiry.
CREATE TABLE task_claims (
    task_id      UUID PRIMARY KEY,
    project_id   UUID NOT NULL,
    token_id     UUID NOT NULL,
    status_id    UUID NOT NULL,
    from_status  UUID NOT NULL,
    lease_until  TIMESTAMPTZ NOT NULL,
    claimed_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (project_id, task_id)  REFERENCES tasks(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, token_id) REFERENCES agent_tokens(project_id, id) ON DELETE CASCADE
);
CREATE INDEX task_claims_lease_idx ON task_claims(lease_until);
CREATE INDEX task_claims_token_idx ON task_claims(token_id);

-- A task moved out of the claimed column by anyone else (a person, triage,
-- a closed GitHub issue) drops the claim: the agent's next call gets 410.
-- A trigger, so every write path is covered.
CREATE FUNCTION task_claims_drop() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM task_claims WHERE task_id = NEW.id AND status_id <> NEW.status_id;
    RETURN NULL;
END $$;
CREATE TRIGGER task_claims_drop AFTER UPDATE OF status_id ON tasks
    FOR EACH ROW EXECUTE FUNCTION task_claims_drop();

-- Audit: claim, heartbeat (not logged: too chatty), complete, release, expire, lost.
CREATE TABLE agent_events (
    id          BIGSERIAL PRIMARY KEY,
    project_id  UUID NOT NULL,
    task_id     UUID NOT NULL,
    token_id    UUID,
    kind        TEXT NOT NULL CHECK (kind IN ('claim', 'complete', 'release', 'expire')),
    detail      JSONB NOT NULL DEFAULT '{}',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (project_id, task_id)  REFERENCES tasks(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, token_id) REFERENCES agent_tokens(project_id, id) ON DELETE SET NULL (token_id)
);
CREATE INDEX agent_events_task_idx ON agent_events(task_id, created_at DESC);
