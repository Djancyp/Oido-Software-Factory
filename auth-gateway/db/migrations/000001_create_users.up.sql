CREATE TABLE users (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email       TEXT,                 -- primary verified GitHub email; may be NULL
    name        TEXT NOT NULL,
    avatar_url  TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE identities (
    provider          TEXT NOT NULL CHECK (provider IN ('github')),
    provider_user_id  TEXT NOT NULL,   -- GitHub numeric id, never login/email
    user_id           UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    login             TEXT NOT NULL,   -- GitHub username, refreshed each login
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, provider_user_id)
);
CREATE INDEX identities_user_id_idx ON identities(user_id);

CREATE TABLE user_settings (
    user_id     UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    theme       TEXT NOT NULL DEFAULT 'system' CHECK (theme IN ('system','light','dark')),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- user-to-server token; proves which installations a user can access
CREATE TABLE github_user_tokens (
    user_id             UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    access_token_enc    BYTEA NOT NULL,         -- AES-256-GCM
    access_expires_at   TIMESTAMPTZ NOT NULL,
    refresh_token_enc   BYTEA NOT NULL,
    refresh_expires_at  TIMESTAMPTZ NOT NULL,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE github_installations (
    id            BIGINT PRIMARY KEY,          -- GitHub installation id
    account_login TEXT NOT NULL,
    account_type  TEXT NOT NULL CHECK (account_type IN ('User','Organization')),
    suspended_at  TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- which users may use which installation; filled only from GET /user/installations
CREATE TABLE user_installations (
    user_id         UUID   NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    installation_id BIGINT NOT NULL REFERENCES github_installations(id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, installation_id)
);
CREATE INDEX user_installations_installation_id_idx ON user_installations(installation_id);
