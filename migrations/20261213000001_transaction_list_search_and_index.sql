-- +goose Up
-- The transaction list filters by organization and orders by date on every
-- load; this matches both. The older idx_transactions_date and
-- idx_transactions_org_id each serve only half of that query.
CREATE INDEX idx_transactions_org_id_date ON transactions (org_id, date DESC);

-- Search ignores accents: bank exports drop them where descriptions typed by
-- hand keep them. unaccent is a trusted extension, so a database owner can
-- create it without superuser.
CREATE EXTENSION IF NOT EXISTS unaccent;

-- +goose Down
DROP EXTENSION IF EXISTS unaccent;
DROP INDEX IF EXISTS idx_transactions_org_id_date;
