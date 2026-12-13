-- +goose Up
-- Four organization roles. What each may do is in internal/authz/policy.csv;
-- the database only keeps the role names valid. Existing memberships keep
-- their role: owners can do what they could before, and accountants too,
-- plus read the member list and the audit log.
ALTER TABLE memberships DROP CONSTRAINT memberships_role_check;
ALTER TABLE memberships ADD CONSTRAINT memberships_role_check
    CHECK (role IN ('owner', 'manager', 'accountant', 'viewer'));

-- +goose Down
-- Fails while any membership holds a new role, rather than silently changing
-- what someone may do.
ALTER TABLE memberships DROP CONSTRAINT memberships_role_check;
ALTER TABLE memberships ADD CONSTRAINT memberships_role_check
    CHECK (role IN ('owner', 'accountant'));
