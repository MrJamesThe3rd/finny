-- +goose Up
-- An invite to join one organization with one role, bound to one email. The
-- link carries a random token; only its SHA-256 hash is stored, so a copy of
-- this table cannot be used to join anything.
--
-- An invite is pending until it is accepted or cancelled, and usable while
-- pending and unexpired. Rows are kept, like memberships, as the record of
-- who was let in and by whom. invited_by has no foreign key, like audit
-- actors, so the record outlives the inviter's account.
CREATE TABLE invites (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    org_id      UUID NOT NULL REFERENCES organizations(id) ON DELETE RESTRICT,
    email       TEXT NOT NULL,
    role        TEXT NOT NULL CHECK (role IN ('owner', 'manager', 'accountant', 'viewer')),
    token_hash  TEXT NOT NULL UNIQUE,
    invited_by  UUID NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at  TIMESTAMPTZ NOT NULL,
    accepted_at TIMESTAMPTZ,
    accepted_by UUID,
    cancelled_at TIMESTAMPTZ,
    CHECK (accepted_at IS NULL OR cancelled_at IS NULL)
);

-- One pending invite per organization and email. Inviting again cancels the
-- old one first.
CREATE UNIQUE INDEX invites_one_pending_per_email
    ON invites (org_id, lower(email))
    WHERE accepted_at IS NULL AND cancelled_at IS NULL;

-- +goose Down
DROP TABLE invites;
