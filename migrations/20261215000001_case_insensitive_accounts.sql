-- +goose Up
-- Login accepts an email or a username, compared without case. Usernames may
-- not contain '@', so a login names one field or the other and matches at
-- most one account.
--
-- Stop, naming the rows, rather than guess which of two accounts to change.
-- +goose StatementBegin
DO $$
DECLARE
    problems TEXT;
BEGIN
    SELECT string_agg(problem, E'\n') INTO problems FROM (
        SELECT 'email used by ' || count(*) || ' accounts ignoring case: ' || lower(email) AS problem
        FROM users GROUP BY lower(email) HAVING count(*) > 1
        UNION ALL
        SELECT 'username used by ' || count(*) || ' accounts ignoring case: ' || lower(username)
        FROM users WHERE username IS NOT NULL GROUP BY lower(username) HAVING count(*) > 1
        UNION ALL
        SELECT 'username contains @: ' || username || ' (user ' || id || ')'
        FROM users WHERE username LIKE '%@%'
    ) found;

    IF problems IS NOT NULL THEN
        RAISE EXCEPTION E'Fix these accounts, then run the migration again:\n%', problems;
    END IF;
END
$$;
-- +goose StatementEnd

ALTER TABLE users DROP CONSTRAINT users_email_key;
ALTER TABLE users DROP CONSTRAINT users_username_key;
CREATE UNIQUE INDEX users_email_lower_key ON users (lower(email));
CREATE UNIQUE INDEX users_username_lower_key ON users (lower(username));
ALTER TABLE users ADD CONSTRAINT users_username_no_at CHECK (username NOT LIKE '%@%');

-- +goose Down
ALTER TABLE users DROP CONSTRAINT users_username_no_at;
DROP INDEX users_username_lower_key;
DROP INDEX users_email_lower_key;
ALTER TABLE users ADD CONSTRAINT users_username_key UNIQUE (username);
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE (email);
