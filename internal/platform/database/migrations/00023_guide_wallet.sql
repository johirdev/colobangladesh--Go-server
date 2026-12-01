-- +goose Up
-- ---------------------------------------------------------------------------
-- Guide wallet & payouts (Fiverr-style escrow).
--
--   traveller pays ──▶ booking settled (commission frozen, 00021)
--        └─▶ guide_earnings  'pending'   (escrow — the tour has not happened yet)
--               └─ tour ends / completed ─▶ master admin reviews ─▶ 'released' ─▶ +wallet_ledger (available)
--                                                               └▶ 'reversed' (refund / dispute, no credit)
--   guide requests a withdrawal ─▶ −wallet_ledger (held) ─▶ master admin pays manually + transaction id ─▶ 'paid'
--                                                        └▶ 'rejected' / guide 'cancelled' ─▶ +wallet_ledger (back)
--
-- SECURITY
--   * wallet_ledger is APPEND-ONLY (trigger) and HASH-CHAINED: every row's HMAC includes the previous row's,
--     so editing, deleting or inserting a row anywhere breaks the chain (checked by the API, shown to admins).
--   * guide_wallets holds the cached balance + chain head, updated only inside the same locked transaction.
--   * payout account numbers are AES-256-GCM encrypted; only the last 4 digits are readable; an HMAC of the
--     number detects the same account on several guides; revealing a number is audited.
--   * withdrawals snapshot the (encrypted) account at request time; a transaction id can be recorded only once.
-- ---------------------------------------------------------------------------

CREATE TABLE guide_payout_accounts (
    guide_id        UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    method          VARCHAR(10) NOT NULL CHECK (method IN ('bkash', 'nagad', 'rocket', 'upay', 'bank')),
    account_name    VARCHAR(100) NOT NULL,
    account_enc     TEXT NOT NULL,
    account_last4   VARCHAR(4) NOT NULL,
    account_hash    CHAR(64) NOT NULL,
    bank_name       VARCHAR(100),
    branch          VARCHAR(100),
    routing_number  VARCHAR(20),
    cooldown_until  TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX guide_payout_accounts_hash_idx ON guide_payout_accounts (account_hash);

CREATE TABLE guide_earnings (
    id                 UUID PRIMARY KEY,
    booking_id         UUID NOT NULL UNIQUE REFERENCES bookings(id),
    guide_id           UUID NOT NULL REFERENCES users(id),
    booking_code       VARCHAR(20) NOT NULL,
    gross              INT NOT NULL CHECK (gross >= 0),
    commission         INT NOT NULL,
    commission_percent NUMERIC(5, 2) NOT NULL,
    amount             INT NOT NULL CHECK (amount >= 0),
    tour_end           DATE NOT NULL,
    status             VARCHAR(10) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'released', 'reversed')),
    decided_by         UUID REFERENCES users(id),
    decided_at         TIMESTAMPTZ,
    decision_note      VARCHAR(500),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    signature          CHAR(64) NOT NULL
);
CREATE INDEX guide_earnings_guide_idx ON guide_earnings (guide_id, status);
CREATE INDEX guide_earnings_queue_idx ON guide_earnings (status, tour_end);

CREATE TABLE guide_wallets (
    guide_id    UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    balance     INT NOT NULL DEFAULT 0 CHECK (balance >= 0),
    head_sig    CHAR(64) NOT NULL DEFAULT repeat('0', 64),
    entries     INT NOT NULL DEFAULT 0,
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE wallet_ledger (
    id             UUID PRIMARY KEY,
    guide_id       UUID NOT NULL REFERENCES users(id),
    seq            INT NOT NULL,
    kind           VARCHAR(30) NOT NULL CHECK (kind IN ('earning_released', 'withdrawal_hold', 'withdrawal_returned', 'adjustment')),
    amount         INT NOT NULL CHECK (amount <> 0),
    balance_after  INT NOT NULL CHECK (balance_after >= 0),
    ref_type       VARCHAR(20) NOT NULL,
    ref_id         UUID NOT NULL,
    actor_id       UUID REFERENCES users(id),
    note           VARCHAR(500),
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    prev_sig       CHAR(64) NOT NULL,
    signature      CHAR(64) NOT NULL,
    UNIQUE (guide_id, seq)
);
CREATE INDEX wallet_ledger_guide_idx ON wallet_ledger (guide_id, seq);

-- +goose StatementBegin
CREATE FUNCTION wallet_ledger_append_only() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'wallet_ledger is append-only: post a correcting entry instead';
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER wallet_ledger_no_update BEFORE UPDATE OR DELETE ON wallet_ledger
    FOR EACH ROW EXECUTE FUNCTION wallet_ledger_append_only();

CREATE TABLE guide_withdrawals (
    id              UUID PRIMARY KEY,
    code            VARCHAR(20) NOT NULL UNIQUE,
    guide_id        UUID NOT NULL REFERENCES users(id),
    amount          INT NOT NULL CHECK (amount > 0),
    status          VARCHAR(10) NOT NULL DEFAULT 'requested' CHECK (status IN ('requested', 'paid', 'rejected', 'cancelled')),
    method          VARCHAR(10) NOT NULL,
    account_name    VARCHAR(100) NOT NULL,
    account_enc     TEXT NOT NULL,
    account_last4   VARCHAR(4) NOT NULL,
    bank_name       VARCHAR(100),
    branch          VARCHAR(100),
    routing_number  VARCHAR(20),
    transaction_id  VARCHAR(64),
    admin_note      VARCHAR(500),
    reject_reason   VARCHAR(300),
    reviewed_by     UUID REFERENCES users(id),
    reviewed_at     TIMESTAMPTZ,
    requested_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    request_ip      VARCHAR(64),
    signature       CHAR(64) NOT NULL,
    CHECK (status <> 'paid' OR transaction_id IS NOT NULL)
);
CREATE INDEX guide_withdrawals_guide_idx ON guide_withdrawals (guide_id, requested_at DESC);
CREATE INDEX guide_withdrawals_status_idx ON guide_withdrawals (status, requested_at);
-- at most one open request per guide
CREATE UNIQUE INDEX guide_withdrawals_one_open ON guide_withdrawals (guide_id) WHERE status = 'requested';
-- a payment reference can be recorded only once per method
CREATE UNIQUE INDEX guide_withdrawals_trx_uq ON guide_withdrawals (method, transaction_id) WHERE transaction_id IS NOT NULL;

-- staff permissions: master admins review earnings and pay guides (the CEO can change this)
INSERT INTO staff_role_permissions (staff_role, permission) VALUES
  ('master_admin', 'payouts.view'), ('master_admin', 'payouts.review'), ('master_admin', 'payouts.pay')
ON CONFLICT DO NOTHING;

ALTER TABLE admin_actions DROP CONSTRAINT IF EXISTS admin_actions_target_type_check;
ALTER TABLE admin_actions ADD CONSTRAINT admin_actions_target_type_check
    CHECK (target_type IN ('booking', 'hotel_booking', 'coupon', 'commission', 'earning', 'withdrawal'));

-- +goose Down
ALTER TABLE admin_actions DROP CONSTRAINT IF EXISTS admin_actions_target_type_check;
DELETE FROM admin_actions WHERE target_type IN ('earning', 'withdrawal');
ALTER TABLE admin_actions ADD CONSTRAINT admin_actions_target_type_check CHECK (target_type IN ('booking', 'hotel_booking', 'coupon', 'commission'));
DELETE FROM staff_role_permissions WHERE permission IN ('payouts.view', 'payouts.review', 'payouts.pay');
DROP TABLE IF EXISTS guide_withdrawals;
DROP TRIGGER IF EXISTS wallet_ledger_no_update ON wallet_ledger;
DROP FUNCTION IF EXISTS wallet_ledger_append_only();
DROP TABLE IF EXISTS wallet_ledger;
DROP TABLE IF EXISTS guide_wallets;
DROP TABLE IF EXISTS guide_earnings;
DROP TABLE IF EXISTS guide_payout_accounts;
