-- +goose Up
-- ---------------------------------------------------------------------------
-- Direct messages: edit + reactions.
--   edited_at  set when the sender edits a text message (allowed for 15 minutes after sending).
--   conversation_message_reactions  one emoji per person per message (Messenger style):
--              reacting again replaces it, removing deletes the row.
-- ---------------------------------------------------------------------------
ALTER TABLE conversation_messages ADD COLUMN edited_at TIMESTAMPTZ;

CREATE TABLE conversation_message_reactions (
    message_id UUID        NOT NULL REFERENCES conversation_messages (id) ON DELETE CASCADE,
    user_id    UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    emoji      VARCHAR(16) NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (message_id, user_id)
);

-- +goose Down
DROP TABLE IF EXISTS conversation_message_reactions;
ALTER TABLE conversation_messages DROP COLUMN IF EXISTS edited_at;
