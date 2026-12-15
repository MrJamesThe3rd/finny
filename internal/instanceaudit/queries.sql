-- name: Record :exec
INSERT INTO instance_audit_log (actor_user_id, action, subject_type, subject_id, detail)
VALUES ($1, $2, $3, $4, $5);

-- name: ListForSubject :many
SELECT * FROM instance_audit_log
WHERE subject_type = $1 AND subject_id = $2
ORDER BY at DESC, id;
