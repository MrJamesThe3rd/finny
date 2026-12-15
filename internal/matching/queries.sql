-- name: FindMatch :one
-- The longest pattern found in the description wins; the newest breaks a tie.
SELECT preferred_description
FROM description_mappings
WHERE org_id = sqlc.arg(org_id) AND sqlc.arg(raw_description)::text ILIKE '%' || raw_pattern || '%'
ORDER BY LENGTH(raw_pattern) DESC, created_at DESC
LIMIT 1;

-- name: UpsertMapping :exec
INSERT INTO description_mappings (raw_pattern, preferred_description, org_id, created_at)
VALUES (sqlc.arg(raw_pattern), sqlc.arg(preferred_description), sqlc.arg(org_id), NOW())
ON CONFLICT (org_id, raw_pattern) DO UPDATE SET preferred_description = EXCLUDED.preferred_description;
