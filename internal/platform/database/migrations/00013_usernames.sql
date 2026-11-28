-- +goose Up
-- ---------------------------------------------------------------------------
-- Usernames: every account gets a unique handle (@johir123, @rasel22) — shown on profiles and
-- used by the message search to find someone to chat with.
--   rules  3–20 chars, lowercase letters / digits / "_" / ".", starts with a letter
--   unique case-insensitively (CITEXT), also across deleted accounts (a handle is never reused,
--          so nobody can take over a former member's name)
-- Existing accounts get one from their name + 4 characters (they can change it in their profile).
-- ---------------------------------------------------------------------------
ALTER TABLE users ADD COLUMN username CITEXT;

UPDATE users u SET username = g.name
FROM (
    SELECT u2.id,
           (CASE WHEN s.slug ~ '^[a-z]' THEN s.slug ELSE 'u' || s.slug END) || substr(md5(u2.id::text), 1, 4) AS name
    FROM users u2
    LEFT JOIN user_profiles p ON p.user_id = u2.id
    CROSS JOIN LATERAL (
        SELECT left(COALESCE(NULLIF(regexp_replace(lower(COALESCE(p.full_name, '')), '[^a-z0-9]', '', 'g'), ''), 'user'), 14) AS slug
    ) s
) g
WHERE g.id = u.id AND u.username IS NULL;

CREATE UNIQUE INDEX users_username_uq ON users (username);
ALTER TABLE users ADD CONSTRAINT users_username_format_chk
    CHECK (username IS NULL OR username::text ~ '^[a-z][a-z0-9_.]{2,19}$');

-- +goose Down
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_username_format_chk;
DROP INDEX IF EXISTS users_username_uq;
ALTER TABLE users DROP COLUMN IF EXISTS username;
