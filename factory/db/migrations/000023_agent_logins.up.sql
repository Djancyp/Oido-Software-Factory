-- Browser-approved agent login (OSF-3): a device-authorization flow.
-- `osf login` starts a request and polls with the device code; a signed-in
-- member approves it in the browser by its user code and picks a project.
-- The token is minted when the approved request is polled, so no raw token
-- is ever stored: only the device code's sha256, and the token's own hash in
-- agent_tokens. Rows live 10 minutes; the reaper deletes expired ones.
CREATE TABLE agent_logins (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    device_hash  BYTEA NOT NULL UNIQUE,
    user_code    TEXT  NOT NULL UNIQUE CHECK (user_code ~ '^[A-HJ-NP-Z2-9]{8}$'),
    client       JSONB NOT NULL DEFAULT '{}',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at   TIMESTAMPTZ NOT NULL DEFAULT now() + interval '10 minutes',
    polled_at    TIMESTAMPTZ,
    -- set on approval: who, for which project, under which token name
    approved_by  UUID REFERENCES users(id) ON DELETE CASCADE,
    project_id   UUID REFERENCES projects(id) ON DELETE CASCADE,
    token_name   TEXT CHECK (length(token_name) BETWEEN 1 AND 50),
    denied_at    TIMESTAMPTZ,
    CHECK ((approved_by IS NULL) = (project_id IS NULL) AND (project_id IS NULL) = (token_name IS NULL)),
    CHECK (approved_by IS NULL OR denied_at IS NULL)
);
CREATE INDEX agent_logins_expires_idx ON agent_logins(expires_at);
