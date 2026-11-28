-- +goose Up
-- ---------------------------------------------------------------------------
-- Guide cover photo: the wide banner on guide cards and the public guide profile.
-- Uploaded by the guide (Cloudinary, public), cropped to 2:1 on the client.
-- NULL → the frontend shows a default cover (picked from the guide's id).
-- ---------------------------------------------------------------------------
ALTER TABLE guide_profiles
    ADD COLUMN IF NOT EXISTS cover_url       VARCHAR(500),
    ADD COLUMN IF NOT EXISTS cover_public_id VARCHAR(255);

-- an earlier draft of this migration also added cover_preset; drop it if present
ALTER TABLE guide_profiles DROP COLUMN IF EXISTS cover_preset;

-- +goose Down
ALTER TABLE guide_profiles
    DROP COLUMN IF EXISTS cover_public_id,
    DROP COLUMN IF EXISTS cover_url;
