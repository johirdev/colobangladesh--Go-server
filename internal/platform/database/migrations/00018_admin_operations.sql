-- +goose Up
-- ---------------------------------------------------------------------------
-- Admin operations ("ops"):
--   * admin_actions  — who did what: tour completed / cancelled, hotel confirmed by phone, hotel issue,
--                      hotel cancelled, chat message. Drives "handled by" on bookings and monthly team stats.
--   * admin_targets  — each admin's monthly goals (tours to complete, hotel stays to confirm).
--   * hotel_bookings — the phone confirmation a CholoBangladesh admin made with the hotel's front desk.
-- ---------------------------------------------------------------------------
CREATE TABLE admin_actions (
    id           UUID PRIMARY KEY,
    admin_id     UUID NOT NULL REFERENCES users(id),
    action       VARCHAR(40) NOT NULL,
    target_type  VARCHAR(20) NOT NULL CHECK (target_type IN ('booking', 'hotel_booking')),
    target_id    UUID NOT NULL,
    target_code  VARCHAR(40),
    related_id   UUID,
    note         VARCHAR(1000),
    meta         JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX admin_actions_admin_idx   ON admin_actions (admin_id, created_at DESC);
CREATE INDEX admin_actions_target_idx  ON admin_actions (target_id);
CREATE INDEX admin_actions_related_idx ON admin_actions (related_id) WHERE related_id IS NOT NULL;
CREATE INDEX admin_actions_month_idx   ON admin_actions (created_at, action);

CREATE TABLE admin_targets (
    admin_id             UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    monthly_tours        INT NOT NULL DEFAULT 0 CHECK (monthly_tours BETWEEN 0 AND 10000),
    monthly_hotel_checks INT NOT NULL DEFAULT 0 CHECK (monthly_hotel_checks BETWEEN 0 AND 10000),
    updated_by           UUID REFERENCES users(id),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE hotel_bookings
    ADD COLUMN admin_verified_at  TIMESTAMPTZ,
    ADD COLUMN admin_verified_by  UUID REFERENCES users(id),
    ADD COLUMN admin_verify_note  VARCHAR(500),
    ADD COLUMN hotel_contact_name VARCHAR(100);

-- +goose Down
ALTER TABLE hotel_bookings
    DROP COLUMN IF EXISTS hotel_contact_name,
    DROP COLUMN IF EXISTS admin_verify_note,
    DROP COLUMN IF EXISTS admin_verified_by,
    DROP COLUMN IF EXISTS admin_verified_at;
DROP TABLE IF EXISTS admin_targets;
DROP TABLE IF EXISTS admin_actions;
