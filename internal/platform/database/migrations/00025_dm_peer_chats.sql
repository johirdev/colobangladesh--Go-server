-- +goose Up
-- ---------------------------------------------------------------------------
-- Direct messages become peer chats:
--   * kind 'user'  — traveller ↔ traveller
--   * kind 'guide' — guide ↔ guide
-- A traveller and a guide talk ONLY in the booking chat (booking_messages), which opens once the
-- booking is paid. The old traveller ↔ guide direct conversations are kept as kind 'legacy':
-- hidden from the inbox and closed for writing (history stays in the database for support / audit).
--
-- Peer rows store the pair in canonical order (user_id < guide_id — the column names are historical:
-- for peer chats they are simply "side A" and "side B"). Together with conversations_pair_uq this
-- makes "start a chat" race-free under concurrency: two people opening the same chat at the same
-- moment hit ON CONFLICT DO NOTHING and both get the single row.
-- ---------------------------------------------------------------------------
ALTER TABLE conversations ADD COLUMN kind VARCHAR(10) NOT NULL DEFAULT 'legacy';
ALTER TABLE conversations ADD CONSTRAINT conversations_kind_chk CHECK (kind IN ('legacy', 'user', 'guide'));
ALTER TABLE conversations ADD CONSTRAINT conversations_peer_order_chk CHECK (kind = 'legacy' OR user_id < guide_id);
ALTER TABLE conversations ALTER COLUMN kind DROP DEFAULT;

-- inbox listing (participant + newest first) without scanning legacy rows
CREATE INDEX conversations_a_live_idx ON conversations (user_id, last_message_at DESC NULLS LAST) WHERE kind <> 'legacy';
CREATE INDEX conversations_b_live_idx ON conversations (guide_id, last_message_at DESC NULLS LAST) WHERE kind <> 'legacy';

-- +goose Down
DROP INDEX IF EXISTS conversations_b_live_idx;
DROP INDEX IF EXISTS conversations_a_live_idx;
DELETE FROM conversations WHERE kind <> 'legacy';
ALTER TABLE conversations DROP CONSTRAINT IF EXISTS conversations_peer_order_chk;
ALTER TABLE conversations DROP CONSTRAINT IF EXISTS conversations_kind_chk;
ALTER TABLE conversations DROP COLUMN IF EXISTS kind;
