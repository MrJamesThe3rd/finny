-- name: CreateUser :exec
INSERT INTO users (id, email, username, name, password_hash, is_admin, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(email), sqlc.arg(username)::text, sqlc.arg(name),
        sqlc.arg(password_hash)::text, sqlc.arg(is_admin), sqlc.arg(created_at), sqlc.arg(updated_at));

-- name: GetUserByID :one
SELECT id, email, COALESCE(username, '')::text AS username, COALESCE(name, '')::text AS name,
       COALESCE(password_hash, '')::text AS password_hash,
       is_admin, created_at, updated_at, last_login_at
FROM users WHERE id = $1;

-- name: GetUserByLogin :one
-- Email or username, either case.
SELECT id, email, COALESCE(username, '')::text AS username, COALESCE(name, '')::text AS name,
       COALESCE(password_hash, '')::text AS password_hash,
       is_admin, created_at, updated_at, last_login_at
FROM users WHERE lower(email) = lower(sqlc.arg(login)) OR lower(username) = lower(sqlc.arg(login));

-- name: ListUsers :many
-- No password hashes in a list.
SELECT id, email, COALESCE(username, '')::text AS username, COALESCE(name, '')::text AS name,
       is_admin, created_at, updated_at, last_login_at
FROM users ORDER BY created_at ASC;

-- name: LockUserEmail :one
-- Locks the row: inserting a membership takes a share lock on it for the FK
-- check, so a concurrent AddMember waits instead of slipping past the check.
SELECT email FROM users WHERE id = $1 FOR UPDATE;

-- name: HasMemberships :one
SELECT EXISTS(SELECT 1 FROM memberships WHERE user_id = $1);

-- name: DeleteUser :exec
DELETE FROM users WHERE id = $1;

-- name: UpdateLastLogin :exec
UPDATE users SET last_login_at = NOW() WHERE id = $1;

-- name: CreateRefreshToken :exec
INSERT INTO refresh_tokens (id, user_id, token_hash, expires_at, created_at)
VALUES ($1, $2, $3, $4, $5);

-- name: GetRefreshToken :one
SELECT id, user_id, token_hash, expires_at, revoked_at, created_at
FROM refresh_tokens WHERE token_hash = $1;

-- name: RevokeRefreshToken :execrows
UPDATE refresh_tokens SET revoked_at = NOW()
WHERE token_hash = $1 AND revoked_at IS NULL;

-- name: RevokeAllRefreshTokens :exec
UPDATE refresh_tokens SET revoked_at = NOW()
WHERE user_id = $1 AND revoked_at IS NULL;
