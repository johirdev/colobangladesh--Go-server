-- +goose Up
-- ---------------------------------------------------------------------------
-- Platform commission (Fiverr-style): CholoBangladesh keeps a % of every paid booking.
--
--   commission_rates — APPEND-ONLY history of the platform rate per kind (guide / hotel). The newest row of a
--                      kind is the current rate. Each row is HMAC-signed by the API; rows whose signature does
--                      not verify are ignored (and alerted), and a trigger forbids UPDATE / DELETE, so the
--                      history of who changed the rate, when and why cannot be rewritten.
--   bookings         — guide bookings freeze the rate when the payment is CONFIRMED:
--                      commission_amount + guide_amount = total_amount, signed in money_hash.
--   hotels           — commission_custom = this hotel has its own negotiated rate; otherwise it follows the
--                      platform hotel rate (hotel stays freeze their % when the request is made, as before).
-- ---------------------------------------------------------------------------
CREATE TABLE commission_rates (
    id          UUID PRIMARY KEY,
    kind        VARCHAR(10) NOT NULL CHECK (kind IN ('guide', 'hotel')),
    percent     NUMERIC(5, 2) NOT NULL CHECK (percent >= 0 AND percent <= 50),
    reason      VARCHAR(300) NOT NULL,
    created_by  UUID REFERENCES users(id),          -- NULL = platform default
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    signature   CHAR(64) NOT NULL
);
CREATE INDEX commission_rates_kind_idx ON commission_rates (kind, created_at DESC);

-- +goose StatementBegin
CREATE FUNCTION commission_rates_append_only() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'commission_rates is append-only: add a new rate instead of changing history';
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
CREATE TRIGGER commission_rates_no_update BEFORE UPDATE OR DELETE ON commission_rates
    FOR EACH ROW EXECUTE FUNCTION commission_rates_append_only();

ALTER TABLE bookings
    ADD COLUMN commission_percent NUMERIC(5, 2),
    ADD COLUMN commission_amount  INT,
    ADD COLUMN guide_amount       INT CHECK (guide_amount IS NULL OR guide_amount >= 0),
    ADD COLUMN commission_rate_id UUID REFERENCES commission_rates(id),
    ADD COLUMN settled_at         TIMESTAMPTZ,
    ADD COLUMN money_hash         CHAR(64),
    ADD CONSTRAINT bookings_split_chk CHECK (commission_amount IS NULL OR commission_amount + guide_amount = total_amount);
CREATE INDEX bookings_settled_idx ON bookings (settled_at) WHERE settled_at IS NOT NULL;

ALTER TABLE hotels ADD COLUMN commission_custom BOOLEAN NOT NULL DEFAULT false;
-- hotels whose admin already changed the rate keep it as their own negotiated rate
UPDATE hotels SET commission_custom = true WHERE commission_percent <> 10;

ALTER TABLE hotel_bookings ADD COLUMN commission_rate_id UUID REFERENCES commission_rates(id);

-- +goose Down
ALTER TABLE hotel_bookings DROP COLUMN IF EXISTS commission_rate_id;
ALTER TABLE hotels DROP COLUMN IF EXISTS commission_custom;
DROP INDEX IF EXISTS bookings_settled_idx;
ALTER TABLE bookings DROP CONSTRAINT IF EXISTS bookings_split_chk,
    DROP COLUMN IF EXISTS money_hash, DROP COLUMN IF EXISTS settled_at, DROP COLUMN IF EXISTS commission_rate_id,
    DROP COLUMN IF EXISTS guide_amount, DROP COLUMN IF EXISTS commission_amount, DROP COLUMN IF EXISTS commission_percent;
DROP TRIGGER IF EXISTS commission_rates_no_update ON commission_rates;
DROP FUNCTION IF EXISTS commission_rates_append_only();
DROP TABLE IF EXISTS commission_rates;
