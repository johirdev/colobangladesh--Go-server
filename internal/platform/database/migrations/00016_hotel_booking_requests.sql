-- +goose Up
-- ---------------------------------------------------------------------------
-- Hotel bookings become REQUESTS that the hotel confirms before the guest pays:
--
--   requested (rooms held while the hotel decides, 24 h) ──hotel accepts──▶ pending_payment (24 h to pay)
--        │                                                  └──hotel declines──▶ rejected
--        └──no answer──▶ expired           pending_payment ──paid──▶ confirmed ──▶ checked_in ──▶ completed ──▶ review
--
-- The guest's phone number is optional (foreign travellers often have no local number).
-- ---------------------------------------------------------------------------
ALTER TABLE hotel_bookings DROP CONSTRAINT IF EXISTS hotel_bookings_status_check;
ALTER TABLE hotel_bookings ADD CONSTRAINT hotel_bookings_status_check CHECK (status IN
    ('requested', 'pending_payment', 'confirmed', 'checked_in', 'completed', 'cancelled', 'rejected', 'expired', 'no_show'));
ALTER TABLE hotel_bookings ALTER COLUMN status SET DEFAULT 'requested';
ALTER TABLE hotel_bookings ALTER COLUMN guest_phone DROP NOT NULL;
ALTER TABLE hotel_bookings ADD COLUMN accepted_at TIMESTAMPTZ; -- when the hotel confirmed the request
UPDATE hotel_bookings SET accepted_at = COALESCE(paid_at, created_at) WHERE status NOT IN ('cancelled', 'expired');

DROP INDEX IF EXISTS hotel_bookings_inventory_idx;
CREATE INDEX hotel_bookings_inventory_idx ON hotel_bookings (room_type_id, check_in, check_out)
    WHERE status IN ('requested', 'pending_payment', 'confirmed', 'checked_in');
CREATE INDEX hotel_bookings_requests_idx ON hotel_bookings (hotel_id, hold_expires_at) WHERE status = 'requested';

-- +goose Down
DROP INDEX IF EXISTS hotel_bookings_requests_idx;
UPDATE hotel_bookings SET status = 'cancelled' WHERE status IN ('requested', 'rejected');
UPDATE hotel_bookings SET guest_phone = '' WHERE guest_phone IS NULL;
ALTER TABLE hotel_bookings ALTER COLUMN guest_phone SET NOT NULL;
ALTER TABLE hotel_bookings DROP COLUMN IF EXISTS accepted_at;
ALTER TABLE hotel_bookings ALTER COLUMN status SET DEFAULT 'pending_payment';
ALTER TABLE hotel_bookings DROP CONSTRAINT IF EXISTS hotel_bookings_status_check;
ALTER TABLE hotel_bookings ADD CONSTRAINT hotel_bookings_status_check CHECK (status IN
    ('pending_payment', 'confirmed', 'checked_in', 'completed', 'cancelled', 'expired', 'no_show'));
