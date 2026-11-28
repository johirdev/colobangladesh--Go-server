-- +goose Up
-- ---------------------------------------------------------------------------
-- Direct messages: "delete conversation" (one or many at once) — for MY side only.
--   user_cleared_at / guide_cleared_at  everything up to this moment is hidden for that side
--   (inbox, thread, unread badge). The other person keeps the full history (and reports still
--   have the evidence). A new message after it brings the conversation back, showing only what
--   came after the delete.
-- ---------------------------------------------------------------------------
ALTER TABLE conversations ADD COLUMN user_cleared_at TIMESTAMPTZ;
ALTER TABLE conversations ADD COLUMN guide_cleared_at TIMESTAMPTZ;

-- +goose Down
ALTER TABLE conversations DROP COLUMN IF EXISTS guide_cleared_at;
ALTER TABLE conversations DROP COLUMN IF EXISTS user_cleared_at;
