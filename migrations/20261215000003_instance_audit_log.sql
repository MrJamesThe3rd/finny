-- +goose Up
-- What the instance admin did: actions that reach past any one organization,
-- such as creating users or restoring an organization. Append-only, like
-- audit_log. actor_user_id has no foreign key, so deleting a user keeps the
-- record of what they did.
CREATE TABLE instance_audit_log (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    actor_user_id UUID NOT NULL,
    action        TEXT NOT NULL,
    subject_type  TEXT NOT NULL,
    subject_id    UUID NOT NULL,
    detail        JSONB,
    at            TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_instance_audit_log_at ON instance_audit_log (at DESC);
CREATE INDEX idx_instance_audit_log_subject ON instance_audit_log (subject_type, subject_id);

-- +goose Down
DROP TABLE instance_audit_log;
