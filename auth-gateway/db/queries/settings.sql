-- name: CreateUserSettings :exec
INSERT INTO user_settings (user_id) VALUES ($1)
ON CONFLICT (user_id) DO NOTHING;

-- name: GetUserSettings :one
SELECT * FROM user_settings WHERE user_id = $1;

-- Partial update: NULL args keep the current value.
-- name: UpdateUserSettings :one
UPDATE user_settings
SET theme = COALESCE(sqlc.narg(theme), theme),
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
RETURNING *;
