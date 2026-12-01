-- +goose Up
-- ---------------------------------------------------------------------------
-- Admins can step into a tourist ↔ guide booking chat (support / mediation).
-- Their messages are kind 'admin' (always with a sender) and are shown with an admin badge.
-- ---------------------------------------------------------------------------
ALTER TABLE booking_messages DROP CONSTRAINT IF EXISTS booking_messages_kind_chk;
ALTER TABLE booking_messages ADD CONSTRAINT booking_messages_kind_chk CHECK (
    (kind IN ('user', 'admin') AND sender_id IS NOT NULL) OR (kind = 'system' AND sender_id IS NULL));

-- +goose Down
DELETE FROM booking_messages WHERE kind = 'admin';
ALTER TABLE booking_messages DROP CONSTRAINT IF EXISTS booking_messages_kind_chk;
ALTER TABLE booking_messages ADD CONSTRAINT booking_messages_kind_chk
    CHECK ((kind = 'user' AND sender_id IS NOT NULL) OR (kind = 'system' AND sender_id IS NULL));
