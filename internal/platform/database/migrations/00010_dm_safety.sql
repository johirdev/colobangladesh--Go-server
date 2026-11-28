-- +goose Up
-- ---------------------------------------------------------------------------
-- Direct messages: safety + reliable delivery.
--   client_id  idempotency key from the browser: a retried / re-queued send never duplicates.
--   masked     contact details (phone, e-mail, messenger links) were hidden because the pair
--              has no accepted booking yet.
--   blocked_*  either side can block the conversation; nobody can write until the blocker unblocks.
--   conversation_reports  abuse / scam reports, reviewed by admins.
-- ---------------------------------------------------------------------------
ALTER TABLE conversation_messages ADD COLUMN client_id UUID;
ALTER TABLE conversation_messages ADD COLUMN masked BOOLEAN NOT NULL DEFAULT FALSE;
CREATE UNIQUE INDEX conversation_messages_client_uq ON conversation_messages (conversation_id, sender_id, client_id)
    WHERE client_id IS NOT NULL;

ALTER TABLE conversations ADD COLUMN blocked_by UUID REFERENCES users (id) ON DELETE SET NULL;
ALTER TABLE conversations ADD COLUMN blocked_at TIMESTAMPTZ;

CREATE TABLE conversation_reports (
    id              UUID PRIMARY KEY,
    conversation_id UUID         NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    reporter_id     UUID         NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    reason          VARCHAR(30)  NOT NULL CHECK (reason IN ('spam', 'scam', 'abuse', 'off_platform_payment', 'other')),
    note            VARCHAR(500),
    status          VARCHAR(16)  NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'reviewed', 'dismissed')),
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
    CONSTRAINT conversation_reports_once_uq UNIQUE (conversation_id, reporter_id)
);
CREATE INDEX conversation_reports_status_idx ON conversation_reports (status, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS conversation_reports;
ALTER TABLE conversations DROP COLUMN IF EXISTS blocked_at;
ALTER TABLE conversations DROP COLUMN IF EXISTS blocked_by;
DROP INDEX IF EXISTS conversation_messages_client_uq;
ALTER TABLE conversation_messages DROP COLUMN IF EXISTS masked;
ALTER TABLE conversation_messages DROP COLUMN IF EXISTS client_id;
