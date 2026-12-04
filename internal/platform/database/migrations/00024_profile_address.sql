-- +goose Up
-- Full address on the personal profile (e.g. "House 12, Road 5, Gulshan-2, Dhaka, Bangladesh").
-- Optional, plain text, one line, max 200 characters (validated in the API).
ALTER TABLE user_profiles ADD COLUMN IF NOT EXISTS address VARCHAR(200);

-- +goose Down
ALTER TABLE user_profiles DROP COLUMN IF EXISTS address;
