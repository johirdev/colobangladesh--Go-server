-- +goose Up
-- ---------------------------------------------------------------------------
-- District discount coupons (funded by CholoBangladesh).
--
--   A coupon belongs to ONE district and works only for bookings in that district:
--     guide bookings → the tour's tourist spot is in the district   (bookings.spot_id → tourist_spots.district_id)
--     hotel stays    → the hotel is in the district                  (hotel_bookings.hotel_id → hotels.district_id)
--   It is valid only between starts_at and ends_at, within its usage limits.
--
--   SECURITY: the code itself is NEVER stored. Only HMAC-SHA256(server key, normalised code) is kept
--   (code_hash, unique) plus a masked hint ("COX•••25") for the admin list. A database leak does not
--   reveal usable codes; the code is shown to the admin once, when it is created.
--
--   The discount is written onto the booking by the server (never sent by the browser) and is re-checked
--   right before payment; hotels keep their full share — the platform's commission absorbs the discount.
-- ---------------------------------------------------------------------------
CREATE TABLE coupons (
    id              UUID PRIMARY KEY,
    code_hash       CHAR(64) NOT NULL UNIQUE,
    code_hint       VARCHAR(20) NOT NULL,
    title           VARCHAR(120) NOT NULL,
    description     VARCHAR(500),
    district_id     INT NOT NULL REFERENCES districts(id),
    applies_to      VARCHAR(10) NOT NULL CHECK (applies_to IN ('guide', 'hotel', 'both')),
    discount_type   VARCHAR(10) NOT NULL CHECK (discount_type IN ('percent', 'fixed')),
    discount_value  INT NOT NULL CHECK (discount_value > 0),
    max_discount    INT CHECK (max_discount IS NULL OR max_discount > 0),
    min_amount      INT NOT NULL DEFAULT 0 CHECK (min_amount >= 0),
    starts_at       TIMESTAMPTZ NOT NULL,
    ends_at         TIMESTAMPTZ NOT NULL,
    usage_limit     INT CHECK (usage_limit IS NULL OR usage_limit > 0),
    per_user_limit  INT NOT NULL DEFAULT 1 CHECK (per_user_limit > 0),
    status          VARCHAR(10) NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused')),
    created_by      UUID NOT NULL REFERENCES users(id),
    updated_by      UUID REFERENCES users(id),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at      TIMESTAMPTZ,
    CHECK (ends_at > starts_at),
    CHECK (discount_type <> 'percent' OR discount_value <= 90)
);
CREATE INDEX coupons_district_idx ON coupons (district_id) WHERE deleted_at IS NULL;
CREATE INDEX coupons_window_idx ON coupons (starts_at, ends_at) WHERE deleted_at IS NULL;

-- One row per (coupon applied to a booking). A booking has at most one APPLIED coupon.
-- Usage = applied rows whose booking is paid, or still open & unpaid (stale holds free themselves).
CREATE TABLE coupon_redemptions (
    id              UUID PRIMARY KEY,
    coupon_id       UUID NOT NULL REFERENCES coupons(id),
    user_id         UUID NOT NULL REFERENCES users(id),
    booking_kind    VARCHAR(10) NOT NULL CHECK (booking_kind IN ('guide', 'hotel')),
    booking_id      UUID NOT NULL,
    booking_code    VARCHAR(40) NOT NULL,
    base_amount     INT NOT NULL CHECK (base_amount > 0),
    discount        INT NOT NULL CHECK (discount > 0),
    status          VARCHAR(10) NOT NULL DEFAULT 'applied' CHECK (status IN ('applied', 'removed')),
    removed_reason  VARCHAR(120),
    client_ip       VARCHAR(64),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (discount < base_amount)
);
CREATE UNIQUE INDEX coupon_redemptions_one_active ON coupon_redemptions (booking_kind, booking_id) WHERE status = 'applied';
CREATE INDEX coupon_redemptions_coupon_idx ON coupon_redemptions (coupon_id, status);
CREATE INDEX coupon_redemptions_user_idx ON coupon_redemptions (coupon_id, user_id, status);

ALTER TABLE bookings
    ADD COLUMN original_amount INT CHECK (original_amount IS NULL OR original_amount >= 0),
    ADD COLUMN discount_amount INT NOT NULL DEFAULT 0 CHECK (discount_amount >= 0),
    ADD COLUMN coupon_id       UUID REFERENCES coupons(id),
    ADD COLUMN coupon_hint     VARCHAR(20),
    ADD CONSTRAINT bookings_discount_chk CHECK (discount_amount = 0 OR (original_amount IS NOT NULL AND total_amount = original_amount - discount_amount));

ALTER TABLE hotel_bookings
    ADD COLUMN original_amount INT CHECK (original_amount IS NULL OR original_amount > 0),
    ADD COLUMN discount_amount INT NOT NULL DEFAULT 0 CHECK (discount_amount >= 0),
    ADD COLUMN coupon_id       UUID REFERENCES coupons(id),
    ADD COLUMN coupon_hint     VARCHAR(20),
    ADD CONSTRAINT hotel_bookings_discount_chk CHECK (discount_amount = 0 OR (original_amount IS NOT NULL AND total_amount = original_amount - discount_amount));

-- coupons are staff actions too (created / edited / paused / code rotated)
ALTER TABLE admin_actions DROP CONSTRAINT IF EXISTS admin_actions_target_type_check;
ALTER TABLE admin_actions ADD CONSTRAINT admin_actions_target_type_check CHECK (target_type IN ('booking', 'hotel_booking', 'coupon'));

-- +goose Down
ALTER TABLE admin_actions DROP CONSTRAINT IF EXISTS admin_actions_target_type_check;
DELETE FROM admin_actions WHERE target_type = 'coupon';
ALTER TABLE admin_actions ADD CONSTRAINT admin_actions_target_type_check CHECK (target_type IN ('booking', 'hotel_booking'));
ALTER TABLE hotel_bookings DROP CONSTRAINT IF EXISTS hotel_bookings_discount_chk,
    DROP COLUMN IF EXISTS coupon_hint, DROP COLUMN IF EXISTS coupon_id, DROP COLUMN IF EXISTS discount_amount, DROP COLUMN IF EXISTS original_amount;
ALTER TABLE bookings DROP CONSTRAINT IF EXISTS bookings_discount_chk,
    DROP COLUMN IF EXISTS coupon_hint, DROP COLUMN IF EXISTS coupon_id, DROP COLUMN IF EXISTS discount_amount, DROP COLUMN IF EXISTS original_amount;
DROP TABLE IF EXISTS coupon_redemptions;
DROP TABLE IF EXISTS coupons;
