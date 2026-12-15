-- name: IsActiveMember :one
SELECT EXISTS (
    SELECT 1 FROM memberships m
    JOIN users u ON u.id = m.user_id
    WHERE m.org_id = $1 AND lower(u.email) = lower(sqlc.arg(email)) AND m.revoked_at IS NULL
);

-- name: CancelPendingForEmail :execrows
UPDATE invites SET cancelled_at = NOW()
WHERE org_id = $1 AND lower(email) = lower(sqlc.arg(email))
  AND accepted_at IS NULL AND cancelled_at IS NULL;

-- name: CreateInvite :one
INSERT INTO invites (org_id, email, role, token_hash, invited_by, expires_at)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: ListUsable :many
SELECT * FROM invites
WHERE org_id = $1 AND accepted_at IS NULL AND cancelled_at IS NULL AND expires_at > NOW()
ORDER BY created_at DESC;

-- name: LockPendingForOrg :one
SELECT * FROM invites
WHERE id = $1 AND org_id = $2 AND accepted_at IS NULL AND cancelled_at IS NULL
FOR UPDATE;

-- name: Cancel :exec
UPDATE invites SET cancelled_at = NOW() WHERE id = $1;

-- name: GetUsableByTokenHash :one
SELECT i.*, o.name AS org_name,
       EXISTS (SELECT 1 FROM users u WHERE lower(u.email) = lower(i.email)) AS account_exists
FROM invites i
JOIN organizations o ON o.id = i.org_id
WHERE i.token_hash = $1
  AND i.accepted_at IS NULL AND i.cancelled_at IS NULL AND i.expires_at > NOW()
  AND o.deleted_at IS NULL;

-- name: LockUsableByTokenHash :one
SELECT i.* FROM invites i
JOIN organizations o ON o.id = i.org_id
WHERE i.token_hash = $1
  AND i.accepted_at IS NULL AND i.cancelled_at IS NULL AND i.expires_at > NOW()
  AND o.deleted_at IS NULL
FOR UPDATE OF i;

-- name: MarkAccepted :exec
UPDATE invites SET accepted_at = NOW(), accepted_by = $2 WHERE id = $1;

-- name: InsertUser :exec
INSERT INTO users (id, email, username, name, password_hash, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, NOW(), NOW());

-- Re-joining after being removed reactivates the one row a user and an
-- organization may have. An active member gets no row back.
-- name: GrantMembership :one
INSERT INTO memberships (user_id, org_id, role)
VALUES ($1, $2, $3)
ON CONFLICT (user_id, org_id) DO UPDATE
    SET role = EXCLUDED.role, revoked_at = NULL
    WHERE memberships.revoked_at IS NOT NULL
RETURNING id;
