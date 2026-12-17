CREATE TABLE github_user_tokens (
    user_id             UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    access_token_enc    BYTEA NOT NULL,         -- AES-256-GCM
    access_expires_at   TIMESTAMPTZ NOT NULL,
    refresh_token_enc   BYTEA NOT NULL,
    refresh_expires_at  TIMESTAMPTZ NOT NULL,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
