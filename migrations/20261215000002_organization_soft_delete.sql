-- +goose Up
-- Deleting an organization hides it; nothing is purged. Portuguese law
-- (CIVA art. 52) has books kept for 10 years. Only the instance admin can
-- restore one.
ALTER TABLE organizations ADD COLUMN deleted_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE organizations DROP COLUMN deleted_at;
