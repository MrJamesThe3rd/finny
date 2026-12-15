-- name: ListForUser :many
SELECT o.id, o.name, COALESCE(o.nif, '')::text AS nif, o.created_at, m.role
FROM organizations o
JOIN memberships m ON m.org_id = o.id
WHERE m.user_id = $1 AND m.revoked_at IS NULL AND o.deleted_at IS NULL
ORDER BY o.created_at ASC;

-- name: ListMembers :many
SELECT u.id, u.email, u.name, COALESCE(u.username, '')::text AS username, m.role, m.created_at
FROM memberships m
JOIN users u ON u.id = m.user_id
WHERE m.org_id = $1 AND m.revoked_at IS NULL
ORDER BY m.created_at ASC;

-- name: GetMembership :one
SELECT m.id, m.user_id, m.org_id, m.role, m.created_at, m.revoked_at
FROM memberships m
JOIN organizations o ON o.id = m.org_id
WHERE m.user_id = sqlc.arg(user_id) AND m.org_id = sqlc.arg(org_id) AND m.revoked_at IS NULL
  AND o.deleted_at IS NULL;

-- name: CreateOrganization :one
INSERT INTO organizations (name, nif)
VALUES (sqlc.arg(name), NULLIF(sqlc.arg(nif)::text, ''))
RETURNING id, created_at;

-- name: CreateMembership :exec
INSERT INTO memberships (user_id, org_id, role) VALUES ($1, $2, $3);

-- name: LockOrganization :one
SELECT id, name, COALESCE(nif, '')::text AS nif, created_at FROM organizations
WHERE id = $1 AND deleted_at IS NULL
FOR UPDATE;

-- name: UpdateOrganization :exec
UPDATE organizations SET name = sqlc.arg(name), nif = NULLIF(sqlc.arg(nif)::text, '')
WHERE id = sqlc.arg(id);

-- name: SoftDeleteOrganization :execrows
UPDATE organizations SET deleted_at = NOW()
WHERE id = $1 AND deleted_at IS NULL;

-- name: LockOrganizationAnyState :one
-- Deleted or not: restoring needs to see the deleted ones.
SELECT name, deleted_at FROM organizations WHERE id = $1 FOR UPDATE;

-- name: RestoreOrganization :exec
UPDATE organizations SET deleted_at = NULL WHERE id = $1;

-- name: ListDeleted :many
SELECT id, name, COALESCE(nif, '')::text AS nif, created_at, deleted_at
FROM organizations
WHERE deleted_at IS NOT NULL
ORDER BY deleted_at DESC;

-- name: AddMember :one
-- Re-granting a revoked membership reactivates the existing row: the table is
-- append-only per (user, org), so a second row cannot exist. An active row is
-- left alone and returns nothing. Overwriting its role here would bypass the
-- last-owner check that role changes must pass.
INSERT INTO memberships (user_id, org_id, role)
VALUES ($1, $2, $3)
ON CONFLICT (user_id, org_id) DO UPDATE
    SET role = EXCLUDED.role, revoked_at = NULL
    WHERE memberships.revoked_at IS NOT NULL
RETURNING id, created_at;

-- name: RevokeMembership :exec
UPDATE memberships SET revoked_at = NOW()
WHERE org_id = $1 AND user_id = $2 AND revoked_at IS NULL;

-- name: ChangeRole :exec
UPDATE memberships SET role = sqlc.arg(role)
WHERE org_id = sqlc.arg(org_id) AND user_id = sqlc.arg(user_id) AND revoked_at IS NULL;

-- name: LockActiveMembers :many
-- Every active membership of the organization, locked: what makes the
-- last-owner check safe against two concurrent revokes.
SELECT user_id, role FROM memberships
WHERE org_id = $1 AND revoked_at IS NULL
ORDER BY created_at ASC
FOR UPDATE;
