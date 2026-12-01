-- +goose Up
-- Commission rate changes are staff actions too (who changed the platform fee, from → to, why).
ALTER TABLE admin_actions DROP CONSTRAINT IF EXISTS admin_actions_target_type_check;
ALTER TABLE admin_actions ADD CONSTRAINT admin_actions_target_type_check CHECK (target_type IN ('booking', 'hotel_booking', 'coupon', 'commission'));

-- +goose Down
DELETE FROM admin_actions WHERE target_type = 'commission';
ALTER TABLE admin_actions DROP CONSTRAINT IF EXISTS admin_actions_target_type_check;
ALTER TABLE admin_actions ADD CONSTRAINT admin_actions_target_type_check CHECK (target_type IN ('booking', 'hotel_booking', 'coupon'));
