-- +goose Up
-- The add-ons bought with a cluster: a JSON array of catalogue codes (the catalogue is
-- subscription-api's). Granted to the subscription when the order is PAID.
ALTER TABLE orders ADD COLUMN features JSONB NOT NULL DEFAULT '[]'::jsonb;

-- +goose Down
ALTER TABLE orders DROP COLUMN IF EXISTS features;
