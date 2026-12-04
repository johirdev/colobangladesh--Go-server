-- +goose Up
-- ---------------------------------------------------------------------------
-- Group chats: travellers with travellers (kind 'user'), guides with guides (kind 'guide').
-- 1–200 members. Roles: owner (one, can delete the group), admin (manage name / photo / members /
-- pins), member (chat). Unread counts come from each member's last_read_at — no per-message,
-- per-member read rows, so a 200-member group stays cheap.
-- ---------------------------------------------------------------------------
CREATE TABLE chat_groups (
    id                UUID PRIMARY KEY,
    kind              VARCHAR(10)  NOT NULL CHECK (kind IN ('user', 'guide')),
    name              VARCHAR(80)  NOT NULL,
    photo_url         TEXT,
    photo_public_id   VARCHAR(255),
    created_by        UUID         REFERENCES users (id) ON DELETE SET NULL,
    -- kept in step inside the same transaction as member changes (row-locked), so the 200 cap holds
    member_count      INT          NOT NULL DEFAULT 0 CHECK (member_count BETWEEN 0 AND 200),
    last_message_at   TIMESTAMPTZ,
    last_message_body VARCHAR(200),
    last_message_kind VARCHAR(10),
    last_sender_id    UUID,
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT now(),
    deleted_at        TIMESTAMPTZ
);

CREATE TABLE chat_group_members (
    group_id     UUID        NOT NULL REFERENCES chat_groups (id) ON DELETE CASCADE,
    user_id      UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role         VARCHAR(10) NOT NULL DEFAULT 'member' CHECK (role IN ('owner', 'admin', 'member')),
    added_by     UUID        REFERENCES users (id) ON DELETE SET NULL,
    joined_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_read_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    muted        BOOLEAN     NOT NULL DEFAULT false,
    PRIMARY KEY (group_id, user_id)
);
-- "my groups": user → groups
CREATE INDEX chat_group_members_user_idx ON chat_group_members (user_id, group_id);
-- exactly one owner per group
CREATE UNIQUE INDEX chat_group_members_one_owner ON chat_group_members (group_id) WHERE role = 'owner';

CREATE TABLE chat_group_messages (
    id         UUID PRIMARY KEY,                          -- UUIDv7: time ordered
    group_id   UUID          NOT NULL REFERENCES chat_groups (id) ON DELETE CASCADE,
    sender_id  UUID          REFERENCES users (id) ON DELETE SET NULL, -- NULL for system lines
    kind       VARCHAR(10)   NOT NULL DEFAULT 'text' CHECK (kind IN ('text', 'system')),
    body       VARCHAR(2000) NOT NULL DEFAULT '',
    client_id  UUID,                                      -- idempotency key from the browser
    edited_at  TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ,                               -- unsent: body cleared, bubble stays
    pinned_at  TIMESTAMPTZ,
    pinned_by  UUID REFERENCES users (id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ   NOT NULL DEFAULT now()
);
-- history pages and unread counts (group_id, created_at > last_read_at)
CREATE INDEX chat_group_messages_group_idx ON chat_group_messages (group_id, created_at DESC);
CREATE INDEX chat_group_messages_pinned_idx ON chat_group_messages (group_id, pinned_at DESC) WHERE pinned_at IS NOT NULL;
CREATE UNIQUE INDEX chat_group_messages_client_uq ON chat_group_messages (group_id, sender_id, client_id) WHERE client_id IS NOT NULL;

-- +goose Down
DROP TABLE IF EXISTS chat_group_messages;
DROP TABLE IF EXISTS chat_group_members;
DROP TABLE IF EXISTS chat_groups;
