-- name: GetUserIDByIdentity :one
SELECT user_id FROM identities
WHERE provider = $1 AND provider_user_id = $2;

-- name: CreateUser :one
INSERT INTO users (email, name, avatar_url)
VALUES ($1, $2, $3)
RETURNING *;

-- name: UpdateUserProfile :one
UPDATE users
SET email = $2, name = $3, avatar_url = $4, updated_at = now()
WHERE id = $1
RETURNING *;

-- name: CreateIdentity :exec
INSERT INTO identities (provider, provider_user_id, user_id, login)
VALUES ($1, $2, $3, $4);

-- name: UpdateIdentityLogin :exec
UPDATE identities SET login = $3
WHERE provider = $1 AND provider_user_id = $2;

-- name: GetMe :one
SELECT u.*, i.login AS github_login
FROM users u
JOIN identities i ON i.user_id = u.id AND i.provider = 'github'
WHERE u.id = $1;
