-- +goose Up
-- ---------------------------------------------------------------------------
-- Hotel marketplace (B2B + B2C).
--
--   hotel account (role = hotel, e-mail OTP sign-up, one hotel per account)
--     → builds the listing (photos, room types, trade licence, map, support team)
--     → submits it → CholoBangladesh admin verifies → LIVE (only then tourists see it)
--
--   tourist picks dates + room → booking (pending_payment, rooms held 30 min)
--     → pays CholoBangladesh via aamarPay (verified server-to-server)
--     → confirmed → hotel checks the guest in / out → completed → review (editable 48 h)
--     → admin pays the hotel its share (total − commission) as a payout.
--
-- Money rows (bookings, payments, payouts) carry an HMAC-SHA256 `integrity_hash`
-- over their money-critical fields (key derived from DATA_ENCRYPTION_KEY), so a row
-- changed directly in the database is detected and blocked from payout.
-- ---------------------------------------------------------------------------
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_check;
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_check1;
ALTER TABLE users ADD CONSTRAINT users_role_check CHECK (role IN ('user', 'guide', 'admin', 'moderator', 'hotel'));

CREATE TABLE hotels (
    id                    UUID PRIMARY KEY,
    owner_id              UUID          NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    slug                  VARCHAR(140)  NOT NULL,
    name                  VARCHAR(150)  NOT NULL,
    headline              VARCHAR(200),
    description           TEXT          NOT NULL DEFAULT '',
    property_type         VARCHAR(20)   NOT NULL DEFAULT 'hotel'
        CHECK (property_type IN ('hotel', 'resort', 'guest_house', 'cottage', 'eco_resort', 'apartment', 'hostel')),
    star_rating           SMALLINT      NOT NULL DEFAULT 0 CHECK (star_rating BETWEEN 0 AND 5), -- hotel class (0 = unrated)
    division_id           INTEGER REFERENCES divisions (id) ON DELETE RESTRICT,
    district_id           INTEGER REFERENCES districts (id) ON DELETE RESTRICT,
    upazila_id            INTEGER REFERENCES upazilas (id) ON DELETE SET NULL,
    address               VARCHAR(300),
    latitude              NUMERIC(9, 6),
    longitude             NUMERIC(9, 6),
    google_map_url        VARCHAR(1000),
    check_in_time         VARCHAR(5)    NOT NULL DEFAULT '14:00',
    check_out_time        VARCHAR(5)    NOT NULL DEFAULT '12:00',
    amenities             TEXT[]        NOT NULL DEFAULT '{}',
    policies              TEXT,
    cancellation_policy   VARCHAR(1000),
    trade_license_number  VARCHAR(60),
    trade_license_public_id VARCHAR(255), -- private (authenticated) Cloudinary file; admins get a signed URL
    support_phone         VARCHAR(20),
    support_email         VARCHAR(150),
    support_whatsapp      VARCHAR(20),
    support_contacts      JSONB         NOT NULL DEFAULT '[]', -- [{name, role, phone, email, whatsapp}]
    cover_image_url       TEXT,
    status                VARCHAR(16)   NOT NULL DEFAULT 'draft'
        CHECK (status IN ('draft', 'pending', 'approved', 'rejected', 'suspended')),
    status_reason         VARCHAR(500),
    submitted_at          TIMESTAMPTZ,
    reviewed_by           UUID REFERENCES users (id) ON DELETE SET NULL,
    reviewed_at           TIMESTAMPTZ,
    is_featured           BOOLEAN       NOT NULL DEFAULT FALSE,
    commission_percent    NUMERIC(5, 2) NOT NULL DEFAULT 10 CHECK (commission_percent BETWEEN 0 AND 50),
    min_price             INTEGER,      -- cheapest active room per night (denormalised for listing/filters)
    max_price             INTEGER,
    rating_avg            NUMERIC(3, 2) NOT NULL DEFAULT 0,
    rating_count          INTEGER       NOT NULL DEFAULT 0,
    booking_count         INTEGER       NOT NULL DEFAULT 0,
    payout_method         VARCHAR(10) CHECK (payout_method IN ('bank', 'bkash', 'nagad', 'rocket')),
    payout_account_name   VARCHAR(120),
    payout_account_enc    TEXT,          -- AES-256-GCM encrypted account number
    payout_account_last4  VARCHAR(4),
    payout_bank_name      VARCHAR(120),
    payout_branch         VARCHAR(120),
    payout_routing        VARCHAR(20),
    created_at            TIMESTAMPTZ   NOT NULL DEFAULT now(),
    updated_at            TIMESTAMPTZ   NOT NULL DEFAULT now(),
    deleted_at            TIMESTAMPTZ
);
CREATE UNIQUE INDEX hotels_slug_uq ON hotels (slug) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX hotels_owner_uq ON hotels (owner_id) WHERE deleted_at IS NULL;
CREATE INDEX hotels_listing_idx ON hotels (status, is_featured DESC, rating_avg DESC) WHERE deleted_at IS NULL;
CREATE INDEX hotels_district_idx ON hotels (district_id) WHERE deleted_at IS NULL;
CREATE INDEX hotels_division_idx ON hotels (division_id) WHERE deleted_at IS NULL;
CREATE INDEX hotels_price_idx ON hotels (min_price) WHERE deleted_at IS NULL AND status = 'approved';

-- Tourist spots a hotel is close to (the spot details page lists these hotels).
CREATE TABLE hotel_spots (
    hotel_id    UUID          NOT NULL REFERENCES hotels (id) ON DELETE CASCADE,
    spot_id     UUID          NOT NULL REFERENCES tourist_spots (id) ON DELETE CASCADE,
    distance_km NUMERIC(6, 1),
    position    SMALLINT      NOT NULL DEFAULT 0,
    PRIMARY KEY (hotel_id, spot_id)
);
CREATE INDEX hotel_spots_spot_idx ON hotel_spots (spot_id);

CREATE TABLE hotel_images (
    id         UUID PRIMARY KEY,
    hotel_id   UUID         NOT NULL REFERENCES hotels (id) ON DELETE CASCADE,
    url        TEXT         NOT NULL,
    public_id  VARCHAR(255),
    caption    VARCHAR(200),
    position   SMALLINT     NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ  NOT NULL DEFAULT now()
);
CREATE INDEX hotel_images_hotel_idx ON hotel_images (hotel_id, position);

-- Room types (category / class). total_rooms is the inventory of identical rooms.
CREATE TABLE hotel_room_types (
    id                 UUID PRIMARY KEY,
    hotel_id           UUID          NOT NULL REFERENCES hotels (id) ON DELETE CASCADE,
    name               VARCHAR(120)  NOT NULL,
    category           VARCHAR(20)   NOT NULL DEFAULT 'standard'
        CHECK (category IN ('standard', 'deluxe', 'super_deluxe', 'premium', 'suite', 'family', 'dormitory', 'cottage', 'villa')),
    guest_type         VARCHAR(12)   NOT NULL DEFAULT 'any'
        CHECK (guest_type IN ('any', 'family', 'couple', 'bachelor', 'female_only', 'group')),
    bed_type           VARCHAR(20)   NOT NULL DEFAULT 'double'
        CHECK (bed_type IN ('single', 'double', 'twin', 'queen', 'king', 'bunk', 'mixed')),
    view               VARCHAR(60),
    description        VARCHAR(2000) NOT NULL DEFAULT '',
    max_adults         SMALLINT      NOT NULL DEFAULT 2 CHECK (max_adults BETWEEN 1 AND 20),
    max_children       SMALLINT      NOT NULL DEFAULT 0 CHECK (max_children BETWEEN 0 AND 10),
    size_sqft          INTEGER CHECK (size_sqft IS NULL OR size_sqft BETWEEN 50 AND 20000),
    price_per_night    INTEGER       NOT NULL CHECK (price_per_night BETWEEN 100 AND 1000000),
    weekend_price      INTEGER CHECK (weekend_price IS NULL OR weekend_price BETWEEN 100 AND 1000000), -- Thu/Fri nights
    total_rooms        SMALLINT      NOT NULL DEFAULT 1 CHECK (total_rooms BETWEEN 1 AND 500),
    breakfast_included BOOLEAN       NOT NULL DEFAULT FALSE,
    refundable         BOOLEAN       NOT NULL DEFAULT TRUE,
    services           TEXT[]        NOT NULL DEFAULT '{}', -- room amenities / services
    is_active          BOOLEAN       NOT NULL DEFAULT TRUE,
    position           SMALLINT      NOT NULL DEFAULT 0,
    created_at         TIMESTAMPTZ   NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ   NOT NULL DEFAULT now(),
    deleted_at         TIMESTAMPTZ
);
CREATE INDEX hotel_room_types_hotel_idx ON hotel_room_types (hotel_id, position) WHERE deleted_at IS NULL;

CREATE TABLE hotel_room_images (
    id           UUID PRIMARY KEY,
    room_type_id UUID         NOT NULL REFERENCES hotel_room_types (id) ON DELETE CASCADE,
    url          TEXT         NOT NULL,
    public_id    VARCHAR(255),
    position     SMALLINT     NOT NULL DEFAULT 0,
    created_at   TIMESTAMPTZ  NOT NULL DEFAULT now()
);
CREATE INDEX hotel_room_images_room_idx ON hotel_room_images (room_type_id, position);

-- ---------------------------------------------------------------------------
-- Payouts: CholoBangladesh → hotel (settles a set of paid bookings).
-- ---------------------------------------------------------------------------
CREATE TABLE hotel_payouts (
    id              UUID PRIMARY KEY,
    code            VARCHAR(20)  NOT NULL,
    hotel_id        UUID         NOT NULL REFERENCES hotels (id) ON DELETE RESTRICT,
    amount          INTEGER      NOT NULL CHECK (amount > 0),
    gross_amount    INTEGER      NOT NULL,
    commission      INTEGER      NOT NULL,
    currency        CHAR(3)      NOT NULL DEFAULT 'BDT',
    booking_count   INTEGER      NOT NULL,
    method          VARCHAR(10)  NOT NULL CHECK (method IN ('bank', 'bkash', 'nagad', 'rocket', 'cash')),
    reference       VARCHAR(120) NOT NULL, -- bank / mobile-banking transaction reference
    note            VARCHAR(500),
    account_snapshot VARCHAR(200),         -- masked destination at payout time
    integrity_hash  CHAR(64)     NOT NULL,
    created_by      UUID         NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
    CONSTRAINT hotel_payouts_code_uq UNIQUE (code)
);
CREATE INDEX hotel_payouts_hotel_idx ON hotel_payouts (hotel_id, created_at DESC);

-- ---------------------------------------------------------------------------
-- Bookings
-- ---------------------------------------------------------------------------
CREATE TABLE hotel_bookings (
    id                 UUID PRIMARY KEY,
    code               VARCHAR(20)   NOT NULL,
    hotel_id           UUID          NOT NULL REFERENCES hotels (id) ON DELETE RESTRICT,
    room_type_id       UUID          NOT NULL REFERENCES hotel_room_types (id) ON DELETE RESTRICT,
    owner_id           UUID          NOT NULL REFERENCES users (id) ON DELETE RESTRICT, -- hotel account
    user_id            UUID          NOT NULL REFERENCES users (id) ON DELETE RESTRICT, -- tourist
    check_in           DATE          NOT NULL,
    check_out          DATE          NOT NULL,
    nights             SMALLINT      NOT NULL CHECK (nights BETWEEN 1 AND 30),
    rooms              SMALLINT      NOT NULL CHECK (rooms BETWEEN 1 AND 20),
    adults             SMALLINT      NOT NULL CHECK (adults BETWEEN 1 AND 100),
    children           SMALLINT      NOT NULL DEFAULT 0 CHECK (children BETWEEN 0 AND 50),
    guest_name         VARCHAR(100)  NOT NULL,
    guest_phone        VARCHAR(20)   NOT NULL,
    guest_email        VARCHAR(150),
    special_request    VARCHAR(1000),
    room_name          VARCHAR(120)  NOT NULL, -- snapshot
    nightly_breakdown  JSONB         NOT NULL DEFAULT '[]', -- [{date, price}]
    subtotal           INTEGER       NOT NULL CHECK (subtotal > 0),
    total_amount       INTEGER       NOT NULL CHECK (total_amount > 0),
    currency           CHAR(3)       NOT NULL DEFAULT 'BDT',
    commission_percent NUMERIC(5, 2) NOT NULL,
    commission_amount  INTEGER       NOT NULL,
    hotel_amount       INTEGER       NOT NULL, -- what the hotel receives
    status             VARCHAR(16)   NOT NULL DEFAULT 'pending_payment'
        CHECK (status IN ('pending_payment', 'confirmed', 'checked_in', 'completed', 'cancelled', 'expired', 'no_show')),
    payment_status     VARCHAR(10)   NOT NULL DEFAULT 'unpaid' CHECK (payment_status IN ('unpaid', 'paid', 'refunded')),
    payout_id          UUID REFERENCES hotel_payouts (id) ON DELETE SET NULL,
    hold_expires_at    TIMESTAMPTZ,
    paid_at            TIMESTAMPTZ,
    confirmed_at       TIMESTAMPTZ,
    checked_in_at      TIMESTAMPTZ,
    completed_at       TIMESTAMPTZ,
    cancelled_at       TIMESTAMPTZ,
    cancelled_by       UUID REFERENCES users (id) ON DELETE SET NULL,
    status_reason      VARCHAR(500),
    integrity_hash     CHAR(64)      NOT NULL,
    created_at         TIMESTAMPTZ   NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ   NOT NULL DEFAULT now(),
    CONSTRAINT hotel_bookings_code_uq UNIQUE (code),
    CONSTRAINT hotel_bookings_dates_chk CHECK (check_out > check_in),
    CONSTRAINT hotel_bookings_money_chk CHECK (commission_amount + hotel_amount = total_amount)
);
CREATE INDEX hotel_bookings_inventory_idx ON hotel_bookings (room_type_id, check_in, check_out)
    WHERE status IN ('pending_payment', 'confirmed', 'checked_in');
CREATE INDEX hotel_bookings_hotel_idx ON hotel_bookings (hotel_id, created_at DESC);
CREATE INDEX hotel_bookings_user_idx ON hotel_bookings (user_id, created_at DESC);
CREATE INDEX hotel_bookings_payout_idx ON hotel_bookings (hotel_id, payout_id) WHERE payment_status = 'paid';

-- ---------------------------------------------------------------------------
-- Online payments (aamarPay). Separate from guide-booking gateway_payments.
-- ---------------------------------------------------------------------------
CREATE TABLE hotel_payments (
    id                UUID PRIMARY KEY,
    gateway           VARCHAR(20)  NOT NULL DEFAULT 'aamarpay',
    mode              VARCHAR(10)  NOT NULL CHECK (mode IN ('sandbox', 'live')),
    tran_id           VARCHAR(40)  NOT NULL,
    booking_id        UUID         NOT NULL REFERENCES hotel_bookings (id) ON DELETE RESTRICT,
    hotel_id          UUID         NOT NULL REFERENCES hotels (id) ON DELETE RESTRICT,
    payer_id          UUID         NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    amount            INTEGER      NOT NULL CHECK (amount > 0),
    currency          CHAR(3)      NOT NULL DEFAULT 'BDT',
    status            VARCHAR(16)  NOT NULL DEFAULT 'initiated'
        CHECK (status IN ('initiated', 'success', 'failed', 'cancelled', 'duplicate', 'refunded')),
    pg_txn_id         VARCHAR(100),
    bank_txn          VARCHAR(100),
    payment_type      VARCHAR(50),
    card_number       VARCHAR(40),
    paid_amount       NUMERIC(12, 2),
    store_amount      NUMERIC(12, 2),
    processing_charge NUMERIC(12, 2),
    failure_reason    VARCHAR(500),
    gateway_response  JSONB,
    client_ip         VARCHAR(64),
    integrity_hash    CHAR(64)     NOT NULL,
    verified_at       TIMESTAMPTZ,
    created_at        TIMESTAMPTZ  NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ  NOT NULL DEFAULT now(),
    CONSTRAINT hotel_payments_tran_uq UNIQUE (tran_id)
);
CREATE UNIQUE INDEX hotel_payments_one_success_uq ON hotel_payments (booking_id) WHERE status = 'success';
CREATE UNIQUE INDEX hotel_payments_pg_txn_uq ON hotel_payments (pg_txn_id) WHERE pg_txn_id IS NOT NULL;
CREATE INDEX hotel_payments_booking_idx ON hotel_payments (booking_id, created_at DESC);
CREATE INDEX hotel_payments_status_idx ON hotel_payments (status, created_at DESC);
CREATE INDEX hotel_payments_hotel_idx ON hotel_payments (hotel_id, created_at DESC);

CREATE TABLE hotel_payment_events (
    id         BIGSERIAL PRIMARY KEY,
    payment_id UUID        NOT NULL REFERENCES hotel_payments (id) ON DELETE CASCADE,
    event      VARCHAR(40) NOT NULL,
    payload    JSONB,
    ip_address VARCHAR(64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX hotel_payment_events_payment_idx ON hotel_payment_events (payment_id, id);

-- ---------------------------------------------------------------------------
-- Reviews: one per stay, rating 1.0–5.0 in 0.5 steps, editable for 48 hours.
-- ---------------------------------------------------------------------------
CREATE TABLE hotel_reviews (
    id             UUID PRIMARY KEY,
    booking_id     UUID          NOT NULL REFERENCES hotel_bookings (id) ON DELETE CASCADE,
    hotel_id       UUID          NOT NULL REFERENCES hotels (id) ON DELETE CASCADE,
    user_id        UUID          NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    rating         NUMERIC(2, 1) NOT NULL CHECK (rating >= 1 AND rating <= 5 AND (rating * 2) = floor(rating * 2)),
    title          VARCHAR(120),
    comment        VARCHAR(3000) NOT NULL,
    hotel_reply    VARCHAR(2000),
    replied_at     TIMESTAMPTZ,
    is_visible     BOOLEAN       NOT NULL DEFAULT TRUE,
    editable_until TIMESTAMPTZ   NOT NULL,
    created_at     TIMESTAMPTZ   NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ   NOT NULL DEFAULT now(),
    CONSTRAINT hotel_reviews_booking_uq UNIQUE (booking_id)
);
CREATE INDEX hotel_reviews_hotel_idx ON hotel_reviews (hotel_id, created_at DESC) WHERE is_visible;

CREATE TABLE hotel_review_images (
    id         UUID PRIMARY KEY,
    review_id  UUID        NOT NULL REFERENCES hotel_reviews (id) ON DELETE CASCADE,
    url        TEXT        NOT NULL,
    public_id  VARCHAR(255),
    position   SMALLINT    NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX hotel_review_images_review_idx ON hotel_review_images (review_id, position);

-- +goose Down
DROP TABLE IF EXISTS hotel_review_images;
DROP TABLE IF EXISTS hotel_reviews;
DROP TABLE IF EXISTS hotel_payment_events;
DROP TABLE IF EXISTS hotel_payments;
DROP TABLE IF EXISTS hotel_bookings;
DROP TABLE IF EXISTS hotel_payouts;
DROP TABLE IF EXISTS hotel_room_images;
DROP TABLE IF EXISTS hotel_room_types;
DROP TABLE IF EXISTS hotel_images;
DROP TABLE IF EXISTS hotel_spots;
DROP TABLE IF EXISTS hotels;
UPDATE users SET role = 'user' WHERE role = 'hotel';
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check CHECK (role IN ('user', 'guide', 'admin', 'moderator'));
