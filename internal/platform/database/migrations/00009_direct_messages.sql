-- +goose Up
-- ---------------------------------------------------------------------------
-- Direct messages: a traveller contacts a guide from the guide's profile ("Contact me"),
-- before any booking. One conversation per (traveller, guide) pair.
-- The guide can drop gig cards into the chat (kind = 'gig') so the traveller books from there.
-- (Booking chats after payment stay in booking_messages.)
-- ---------------------------------------------------------------------------
CREATE TABLE conversations (
    id                UUID PRIMARY KEY,
    user_id           UUID         NOT NULL REFERENCES users (id) ON DELETE CASCADE, -- traveller
    guide_id          UUID         NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    last_message_at   TIMESTAMPTZ,
    last_message_body VARCHAR(200),
    last_message_kind VARCHAR(10),
    last_sender_id    UUID,
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT now(),
    CONSTRAINT conversations_pair_uq UNIQUE (user_id, guide_id),
    CONSTRAINT conversations_not_self_chk CHECK (user_id <> guide_id)
);
CREATE INDEX conversations_user_idx ON conversations (user_id, last_message_at DESC NULLS LAST);
CREATE INDEX conversations_guide_idx ON conversations (guide_id, last_message_at DESC NULLS LAST);

CREATE TABLE conversation_messages (
    id              UUID PRIMARY KEY,
    conversation_id UUID          NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    sender_id       UUID          NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind            VARCHAR(10)   NOT NULL DEFAULT 'text' CHECK (kind IN ('text', 'gig')),
    body            VARCHAR(2000) NOT NULL DEFAULT '',
    gig_id          UUID REFERENCES guide_gigs (id) ON DELETE SET NULL,
    read_at         TIMESTAMPTZ,
    created_at      TIMESTAMPTZ   NOT NULL DEFAULT now()
);
CREATE INDEX conversation_messages_conv_idx ON conversation_messages (conversation_id, created_at DESC);
CREATE INDEX conversation_messages_unread_idx ON conversation_messages (conversation_id, sender_id) WHERE read_at IS NULL;

-- +goose Down
DROP TABLE IF EXISTS conversation_messages;
DROP TABLE IF EXISTS conversations;
