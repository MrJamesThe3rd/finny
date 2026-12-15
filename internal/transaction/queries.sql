-- The fixed-shape statements. The list and its summary build their WHERE and
-- ORDER BY per request, and the bulk statements take an id array, so those
-- stay hand-written in store/dynamic.go: see the comment there.
--
-- amount is an INTEGER column, which sqlc maps to int32. It is read as bigint
-- and written from a bigint parameter, so a value out of range is refused by
-- Postgres instead of wrapping silently in a Go conversion.

-- name: GetTransaction :one
SELECT t.id, t.amount::bigint AS amount, t.type, t.status, t.description, t.raw_description, t.date,
       t.document_id, d.filename AS doc_filename, d.mime_type AS doc_mime_type,
       t.created_at, t.updated_at, t.deleted_at
FROM transactions t
LEFT JOIN documents d ON t.document_id = d.id
WHERE t.id = sqlc.arg(id) AND t.org_id = sqlc.arg(org_id) AND t.deleted_at IS NULL;

-- name: FindInDateRange :many
-- The import's duplicate check reads every row in the batch's date range.
SELECT t.id, t.amount::bigint AS amount, t.type, t.status, t.description, t.raw_description, t.date,
       t.document_id, d.filename AS doc_filename, d.mime_type AS doc_mime_type,
       t.created_at, t.updated_at, t.deleted_at
FROM transactions t
LEFT JOIN documents d ON t.document_id = d.id
WHERE t.deleted_at IS NULL AND t.org_id = sqlc.arg(org_id)
  AND t.date >= sqlc.arg(min_date) AND t.date <= sqlc.arg(max_date)
ORDER BY t.date ASC;

-- name: CreateTransaction :one
INSERT INTO transactions (amount, type, status, description, raw_description, date, document_id, org_id, created_at, updated_at)
VALUES (sqlc.arg(amount)::bigint, sqlc.arg(type), sqlc.arg(status), sqlc.arg(description),
        sqlc.arg(raw_description)::text, sqlc.arg(date), sqlc.narg(document_id), sqlc.arg(org_id), NOW(), NOW())
RETURNING id, created_at, updated_at;

-- name: LockTransaction :one
-- Every mutation needs the prior value for audit_log.old_value, and without
-- the row lock two concurrent writers both record a predecessor that was
-- already gone.
SELECT amount::bigint AS amount, type, status, description, date, document_id
FROM transactions
WHERE id = sqlc.arg(id) AND org_id = sqlc.arg(org_id) AND deleted_at IS NULL
FOR UPDATE;

-- name: UpdateTransaction :exec
UPDATE transactions
SET amount = sqlc.arg(amount)::bigint, type = sqlc.arg(type), status = sqlc.arg(status),
    description = sqlc.arg(description), updated_at = NOW()
WHERE id = sqlc.arg(id) AND org_id = sqlc.arg(org_id) AND deleted_at IS NULL;

-- name: UpdateStatus :exec
UPDATE transactions
SET status = sqlc.arg(status), updated_at = NOW()
WHERE id = sqlc.arg(id) AND org_id = sqlc.arg(org_id) AND deleted_at IS NULL;

-- name: SoftDeleteTransaction :exec
UPDATE transactions SET deleted_at = NOW() WHERE id = sqlc.arg(id) AND org_id = sqlc.arg(org_id);

-- name: AttachDocument :exec
UPDATE transactions
SET document_id = sqlc.arg(document_id)::uuid, status = 'complete', updated_at = NOW()
WHERE id = sqlc.arg(id) AND org_id = sqlc.arg(org_id) AND deleted_at IS NULL;

-- name: DetachDocument :exec
UPDATE transactions
SET document_id = NULL, status = 'pending_invoice', updated_at = NOW()
WHERE id = sqlc.arg(id) AND org_id = sqlc.arg(org_id) AND deleted_at IS NULL;

-- name: ImportLock :exec
SELECT pg_advisory_xact_lock(sqlc.arg(key)::bigint);
