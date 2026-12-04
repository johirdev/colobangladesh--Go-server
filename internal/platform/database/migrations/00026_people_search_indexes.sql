-- +goose NO TRANSACTION
-- ---------------------------------------------------------------------------
-- People search (GET /conversations/people) at scale (millions of accounts).
-- The query is classified first (phone | email | username | name) and each kind uses its own index:
--   phone    → users_phone_uq    (already exists, unique)          exact
--   email    → users_email_uq    (already exists, unique, citext)  exact
--   username → users_username_search_idx (below)                   exact + prefix, walked in index order
--   name     → user_profiles_full_name_trgm (below, guides only)   ILIKE '%…%' via trigram GIN
--
-- users.username is citext; "username::text LIKE 'jo%'" cannot use the citext index. A C-collated
-- expression index supports both the prefix LIKE and ORDER BY, so LIMIT 10 stops after 10 rows
-- instead of sorting every match. Partial on the live-account predicate the query repeats.
--
-- CONCURRENTLY: no write lock on large tables while building (needs NO TRANSACTION above).
-- pg_trgm is a standard contrib extension; on a managed database, enable it once if the role
-- running migrations may not create extensions.
-- ---------------------------------------------------------------------------

-- +goose Up
CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE INDEX CONCURRENTLY IF NOT EXISTS users_username_search_idx
    ON users (role, (username::text COLLATE "C"))
    WHERE status = 'active' AND deleted_at IS NULL AND username IS NOT NULL;

CREATE INDEX CONCURRENTLY IF NOT EXISTS user_profiles_full_name_trgm
    ON user_profiles USING gin (full_name gin_trgm_ops);

-- +goose Down
DROP INDEX CONCURRENTLY IF EXISTS user_profiles_full_name_trgm;
DROP INDEX CONCURRENTLY IF EXISTS users_username_search_idx;
