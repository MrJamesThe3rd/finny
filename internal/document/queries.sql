-- name: ListBackends :many
SELECT id, type, name, config, enabled, created_at
FROM document_backends
WHERE org_id = $1
ORDER BY created_at ASC;

-- name: ListEnabledBackends :many
SELECT id, type, name, config, enabled, created_at
FROM document_backends
WHERE org_id = $1 AND enabled
ORDER BY created_at ASC;

-- name: GetBackend :one
SELECT id, type, name, config, enabled, created_at
FROM document_backends
WHERE id = $1 AND org_id = $2;

-- name: CreateBackend :one
INSERT INTO document_backends (org_id, type, name, config, enabled)
VALUES ($1, $2, $3, $4, $5)
RETURNING id, created_at;

-- name: UpdateBackend :exec
-- config is replaced wholesale. Merging a partial patch is the service's job:
-- jsonb || only merges at the top level, happily concatenates a non-object
-- into an array, and cannot tell "set this key to null" from "leave it alone".
UPDATE document_backends
SET
    name    = COALESCE(sqlc.narg(name), name),
    config  = COALESCE(sqlc.narg(config), config),
    enabled = COALESCE(sqlc.narg(enabled), enabled)
WHERE id = sqlc.arg(id) AND org_id = sqlc.arg(org_id);

-- name: DeleteBackend :exec
DELETE FROM document_backends WHERE id = $1 AND org_id = $2;

-- name: LockBackend :one
-- The org check and the prior value for audit_log.old_value, in one read.
SELECT id, type, name, enabled
FROM document_backends
WHERE id = $1 AND org_id = $2
FOR UPDATE;

-- name: BackendHasDocuments :one
SELECT EXISTS(
    SELECT 1 FROM document_locations l
    JOIN document_backends b ON b.id = l.backend_id
    WHERE l.backend_id = sqlc.arg(backend_id) AND b.org_id = sqlc.arg(org_id)
);

-- name: CreateDocument :one
INSERT INTO documents (org_id, filename, mime_type)
VALUES ($1, $2, $3)
RETURNING id, created_at;

-- name: GetDocument :one
SELECT id, filename, mime_type, created_at
FROM documents
WHERE id = $1 AND org_id = $2;

-- name: LockDocument :one
SELECT filename, mime_type FROM documents
WHERE id = $1 AND org_id = $2
FOR UPDATE;

-- name: DeleteDocument :exec
DELETE FROM documents WHERE id = $1 AND org_id = $2;

-- name: AddLocation :one
-- document_locations carries no org_id of its own: a second copy of the owner
-- could drift from documents.org_id with nothing enforcing agreement. The
-- scope is reached through documents, so it cannot disagree.
INSERT INTO document_locations (document_id, backend_id, key)
SELECT sqlc.arg(document_id), sqlc.arg(backend_id), sqlc.arg(key)
WHERE EXISTS (SELECT 1 FROM documents d WHERE d.id = sqlc.arg(document_id) AND d.org_id = sqlc.arg(org_id))
RETURNING id;

-- name: ListLocations :many
SELECT l.id, l.document_id, l.backend_id, l.key
FROM document_locations l
WHERE l.document_id = sqlc.arg(document_id)
  AND EXISTS (SELECT 1 FROM documents d WHERE d.id = l.document_id AND d.org_id = sqlc.arg(org_id))
ORDER BY l.created_at ASC;
