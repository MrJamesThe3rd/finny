-- name: Record :exec
INSERT INTO instance_audit_log (actor_user_id, action, subject_type, subject_id, detail)
VALUES ($1, $2, $3, $4, $5);

-- name: ListForSubject :many
-- detail may be NULL, which json.RawMessage cannot scan: JSON null instead.
SELECT id, actor_user_id, action, subject_type, subject_id,
       COALESCE(detail, 'null'::jsonb)::jsonb AS detail, at
FROM instance_audit_log
WHERE subject_type = $1 AND subject_id = $2
ORDER BY at DESC, id;

-- name: List :many
-- Newest first. A filter left null matches every row. actor_username is null
-- once the actor's account is deleted: the log keeps their id, not the user.
-- A NULL detail reads as JSON null, which json.RawMessage can scan.
SELECT l.id, l.actor_user_id, u.username AS actor_username, l.action,
       l.subject_type, l.subject_id, COALESCE(l.detail, 'null'::jsonb)::jsonb AS detail, l.at
FROM instance_audit_log l
LEFT JOIN users u ON u.id = l.actor_user_id
WHERE (sqlc.narg(subject_type)::text IS NULL OR l.subject_type = sqlc.narg(subject_type))
  AND (sqlc.narg(subject_id)::uuid IS NULL OR l.subject_id = sqlc.narg(subject_id))
  AND (sqlc.narg(actor_user_id)::uuid IS NULL OR l.actor_user_id = sqlc.narg(actor_user_id))
ORDER BY l.at DESC, l.id
LIMIT sqlc.arg(row_limit) OFFSET sqlc.arg(row_offset);

-- name: Count :one
SELECT COUNT(*) FROM instance_audit_log l
WHERE (sqlc.narg(subject_type)::text IS NULL OR l.subject_type = sqlc.narg(subject_type))
  AND (sqlc.narg(subject_id)::uuid IS NULL OR l.subject_id = sqlc.narg(subject_id))
  AND (sqlc.narg(actor_user_id)::uuid IS NULL OR l.actor_user_id = sqlc.narg(actor_user_id));
