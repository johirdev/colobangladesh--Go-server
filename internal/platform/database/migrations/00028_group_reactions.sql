-- +goose Up
-- ---------------------------------------------------------------------------
-- Group messages: emoji reactions — one per person per message (Messenger style). Reacting again
-- replaces it; removing deletes the row. The allowed set is enforced by the service.
-- ---------------------------------------------------------------------------
CREATE TABLE chat_group_message_reactions (
    message_id UUID        NOT NULL REFERENCES chat_group_messages (id) ON DELETE CASCADE,
    user_id    UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    emoji      VARCHAR(16) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (message_id, user_id)
);

-- +goose Down
DROP TABLE IF EXISTS chat_group_message_reactions;
